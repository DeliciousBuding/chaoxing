package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const ananasStatusBaseURL = "https://mooc1.chaoxing.com/ananas/status/"

var strictObjectIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{16,64}$`)

func (c *Client) DownloadObject(ctx context.Context, objectID, filename string) (DownloadMaterialResult, error) {
	if err := c.lock(ctx); err != nil {
		return DownloadMaterialResult{}, err
	}
	defer c.queries.Release()
	return c.downloadObjectLocked(ctx, objectID, filename, maxMaterialBytes)
}

func (c *Client) downloadObjectLocked(ctx context.Context, objectID, customFilename string, maxBytes int64) (DownloadMaterialResult, error) {
	objectID = strings.TrimSpace(objectID)
	if !strictObjectIDPattern.MatchString(objectID) {
		return DownloadMaterialResult{}, fault("INVALID_ARGUMENT", "object_id must be 16..64 hex characters")
	}
	if maxBytes <= 0 || maxBytes > maxMaterialBytes {
		maxBytes = maxMaterialBytes
	}
	statusURL := ananasStatusBaseURL + objectID

	var meta struct {
		Status   string `json:"status"`
		Filename string `json:"filename"`
		Download string `json:"download"`
		HTTP     string `json:"http"`
		HTTPHD   string `json:"httphd"`
	}
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(c.requestContext(ctx), http.MethodGet, statusURL, nil)
		if err != nil {
			return DownloadMaterialResult{}, fault("INVALID_URL", "invalid ananas status URL")
		}
		req.Header.Set("User-Agent", c.userAgent())
		req.Header.Set("Referer", "https://mooc1.chaoxing.com/")
		resp, err := c.http.Do(req)
		if err != nil {
			return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "attachment metadata fetch failed")
		}
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024+1))
		resp.Body.Close()
		if readErr != nil {
			return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "attachment metadata read failed")
		}
		if loginRequired(b, resp) {
			if attempt == 0 {
				if err := c.login(ctx); err != nil {
					return DownloadMaterialResult{}, err
				}
				continue
			}
			return DownloadMaterialResult{}, fault("AUTH_REQUIRED", "attachment session rejected")
		}
		if resp.StatusCode != http.StatusOK {
			return DownloadMaterialResult{}, httpStatusFault(resp.StatusCode, "attachment_status")
		}
		if json.Unmarshal(b, &meta) != nil {
			return DownloadMaterialResult{}, fault("UPSTREAM_SCHEMA", "attachment status response not JSON")
		}
		break
	}

	rawDownload := strings.TrimSpace(firstNonBlank(meta.Download, meta.HTTP, meta.HTTPHD))
	if rawDownload == "" {
		return DownloadMaterialResult{}, fault("NOT_FOUND", "attachment download URL unavailable")
	}
	if strings.HasPrefix(rawDownload, "http://") {
		rawDownload = "https://" + strings.TrimPrefix(rawDownload, "http://")
	}
	parsed, err := url.Parse(rawDownload)
	if err != nil || !allowedDownloadCDN(parsed) {
		return DownloadMaterialResult{}, fault("INVALID_URL", "attachment CDN target not permitted")
	}

	cdnClient := *c.http
	cdnClient.Timeout = 90 * time.Second
	cdnClient.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 4 || !allowedDownloadCDN(r.URL) {
			return errors.New("blocked CDN redirect")
		}
		return nil
	}

	for attempt := 0; attempt < 2; attempt++ {
		cdnReq, err := http.NewRequestWithContext(c.requestContext(ctx), http.MethodGet, parsed.String(), nil)
		if err != nil {
			return DownloadMaterialResult{}, fault("INVALID_URL", "invalid attachment CDN request")
		}
		cdnReq.Header.Set("User-Agent", c.userAgent())
		cdnReq.Header.Set("Referer", "https://pan-yz.chaoxing.com/")
		resp, err := cdnClient.Do(cdnReq)
		if err != nil {
			return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "attachment download failed")
		}
		if resp.StatusCode == http.StatusAccepted && attempt == 0 {
			resp.Body.Close()
			select {
			case <-ctx.Done():
				return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "attachment download cancelled")
			case <-time.After(1500 * time.Millisecond):
			}
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		cd := resp.Header.Get("Content-Disposition")
		resp.Body.Close()
		if readErr != nil {
			return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "attachment stream read failed")
		}
		if int64(len(data)) > maxBytes {
			return DownloadMaterialResult{}, fault("RESPONSE_TOO_LARGE", "attachment exceeds size limit")
		}
		if resp.StatusCode != http.StatusOK {
			if isAntispiderResponse("", data[:min(len(data), 2048)]) {
				return DownloadMaterialResult{}, fault("CAPTCHA_REQUIRED", "attachment blocked by antispider verification")
			}
			return DownloadMaterialResult{}, httpStatusFault(resp.StatusCode, "attachment_cdn")
		}
		fname := firstNonBlank(strings.TrimSpace(customFilename), strings.TrimSpace(meta.Filename), parseContentDispositionFilename(cd), objectID+".bin")
		fname = sanitizeDownloadFilename(fname)
		return DownloadMaterialResult{
			DataID:    objectID,
			Filename:  fname,
			SizeBytes: int64(len(data)),
			Content:   data,
			FetchedAt: time.Now().UTC(),
		}, nil
	}
	return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "attachment download failed after retry")
}

func (c *Client) readAttachment(ctx context.Context, a map[string]any) (any, error) {
	maxChars := number(a, "max_chars", defaultReadMaxChars)
	if maxChars < 500 || maxChars > 64000 {
		return nil, fault("INVALID_ARGUMENT", "max_chars must be 500..64000")
	}
	res, err := c.downloadObjectLocked(ctx, str(a, "object_id"), str(a, "filename"), maxReadableMaterialBytes)
	if err != nil {
		return nil, err
	}
	content, format, readable, truncated := extractMaterialText(res.Filename, res.Content, maxChars)
	out := map[string]any{
		"object_id":  res.DataID,
		"filename":   res.Filename,
		"format":     format,
		"size_bytes": res.SizeBytes,
		"readable":   readable,
		"truncated":  truncated,
		"content":    content,
		"complete":   readable && !truncated,
		"coverage":   "single_attachment_text_extract",
		"fetched_at": res.FetchedAt,
	}
	if !readable {
		out["warnings"] = []string{"binary or unsupported format; download the raw file through the Web UI"}
	}
	return out, nil
}
