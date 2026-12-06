package upstream

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	panIndexURL = "https://pan-yz.cldisk.com/pcuserpan/index"
	panListURL  = "https://pan-yz.cldisk.com/opt/listres"
)

var (
	panEncstrPattern  = regexp.MustCompile(`const\s+encstr\s*=\s*"([0-9a-fA-F]+)"`)
	panRootdirPattern = regexp.MustCompile(`const\s+rootdir\s*=\s*"(\d+)"`)
	panPuidPattern    = regexp.MustCompile(`const\s+currentPuid\s*=\s*"(\d+)"`)
	digitsOnlyPattern = regexp.MustCompile(`^\d+$`)
)

type PanItem struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Size      string `json:"size,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
}

func parsePanIndex(b []byte) (encstr, rootdir, puid string, err error) {
	s := string(b)
	m1 := panEncstrPattern.FindStringSubmatch(s)
	m2 := panRootdirPattern.FindStringSubmatch(s)
	m3 := panPuidPattern.FindStringSubmatch(s)
	if m1 == nil || m2 == nil || m3 == nil {
		return "", "", "", fault("UPSTREAM_SCHEMA", "pan index signature fields missing")
	}
	return m1[1], m2[1], m3[1], nil
}

func formatHumanBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	if n >= 1024*1024 {
		return fmt.Sprintf("%.1fMB", float64(n)/(1024*1024))
	}
	return fmt.Sprintf("%dKB", n/1024)
}

func parsePanList(b []byte) ([]PanItem, int, error) {
	var payload struct {
		TotalCount int `json:"totalCount"`
		List       []struct {
			ID       any    `json:"id"`
			Name     string `json:"name"`
			IsFile   any    `json:"isfile"`
			FileSize int64  `json:"filesize"`
		} `json:"list"`
	}
	if err := json.Unmarshal(b, &payload); err != nil {
		return nil, 0, fault("UPSTREAM_SCHEMA", "pan list response not JSON")
	}
	items := make([]PanItem, 0, len(payload.List))
	for _, it := range payload.List {
		isFile := false
		switch v := it.IsFile.(type) {
		case bool:
			isFile = v
		case float64:
			isFile = v != 0
		}
		name := strings.TrimSpace(it.Name)
		if name == "" {
			name = "未命名"
		}
		item := PanItem{
			ID:   strings.TrimSpace(id(it.ID)),
			Kind: "folder",
			Name: name,
		}
		if isFile {
			item.Kind = "file"
			item.SizeBytes = it.FileSize
			item.Size = formatHumanBytes(it.FileSize)
		}
		items = append(items, item)
	}
	total := payload.TotalCount
	if total == 0 && len(items) > 0 {
		total = len(items)
	}
	return items, total, nil
}

func (c *Client) panGET(ctx context.Context, rawurl, referer string) ([]byte, error) {
	for attempt := 0; attempt < 2; attempt++ {
		u, err := url.Parse(rawurl)
		if err != nil || u.Scheme != "https" || u.Hostname() != "pan-yz.cldisk.com" {
			return nil, fault("INVALID_URL", "pan URL not permitted")
		}
		if err := c.endpointDeferred(u); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(c.requestContext(ctx), http.MethodGet, rawurl, nil)
		if err != nil {
			return nil, fault("INVALID_URL", "invalid pan request")
		}
		req.Header.Set("User-Agent", c.userAgent())
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fault("UPSTREAM_UNAVAILABLE", "pan transport failed")
		}
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRawResponseBytes+1))
		resp.Body.Close()
		if readErr != nil {
			return nil, fault("UPSTREAM_UNAVAILABLE", "pan read failed")
		}
		if int64(len(b)) > maxRawResponseBytes {
			return nil, fault("RESPONSE_TOO_LARGE", "pan response exceeds limit")
		}
		if upstreamRateLimited(b) || resp.StatusCode == http.StatusTooManyRequests {
			return nil, c.deferEndpoint(u, resp.Header.Get("Retry-After"))
		}
		if loginRequired(b, resp) {
			if attempt == 0 {
				if err := c.login(ctx); err != nil {
					return nil, err
				}
				continue
			}
			return nil, fault("AUTH_REQUIRED", "pan session rejected")
		}
		if err := c.save(resp); err != nil {
			return nil, fault("STATE_WRITE_FAILED", "cannot persist session")
		}
		if resp.StatusCode != http.StatusOK {
			return nil, httpStatusFault(resp.StatusCode, "pan")
		}
		return b, nil
	}
	return nil, fault("AUTH_REQUIRED", "pan session rejected")
}

func (c *Client) listPanFiles(ctx context.Context, a map[string]any) (any, error) {
	folderID := strings.TrimSpace(str(a, "folder_id"))
	if folderID != "" && !digitsOnlyPattern.MatchString(folderID) {
		return nil, fault("INVALID_ARGUMENT", "folder_id must contain digits only")
	}
	indexBytes, err := c.panGET(ctx, panIndexURL, "")
	if err != nil {
		return nil, err
	}
	encstr, rootdir, puid, err := parsePanIndex(indexBytes)
	if err != nil {
		return nil, err
	}
	parent := folderID
	if parent == "" {
		parent = rootdir
	}
	q := url.Values{
		"puid":       {puid},
		"shareid":    {"0"},
		"parentId":   {parent},
		"page":       {"1"},
		"size":       {"100"},
		"enc":        {encstr},
		"filterType": {""},
		"orderField": {""},
		"orderType":  {""},
	}
	listBytes, err := c.panGET(ctx, panListURL+"?"+q.Encode(), panIndexURL)
	if err != nil {
		return nil, err
	}
	items, total, err := parsePanList(listBytes)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"folder_id":     parent,
		"root_dir":      rootdir,
		"items":         items,
		"total_in_feed": total,
		"has_more":      total > len(items),
		"complete":      false,
		"coverage":      "personal_pan_folder_first_page",
		"fetched_at":    time.Now().UTC(),
	}, nil
}
