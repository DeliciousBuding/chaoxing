package upstream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

const (
	materialDatalistURL   = "https://mooc2-ans.chaoxing.com/mooc2-ans/coursedata/stu-datalist"
	materialDownloadURL   = "https://mooc1.chaoxing.com/coursedata/downloadData"
	materialMaxSearchDirs = 15
	maxMaterialBytes      = 50 * 1024 * 1024
)

var (
	materialToOpenPattern = regexp.MustCompile(`<dt\s+onclick="toOpen\('([^']*)','([^']*)',(\d+),'([^']*)',\s*'([^']*)','([^']*)',([^,]+),([^,]+),'([^']*)','([^']*)'`)
	materialEncPattern    = regexp.MustCompile(`^[0-9a-zA-Z_-]{1,128}$`)
	cdFilenameStarPattern = regexp.MustCompile(`(?i)filename\*\s*=\s*(?:UTF-8''|utf-8'')?([^;\r\n]+)`)
	cdFilenamePattern     = regexp.MustCompile(`(?i)filename\s*=\s*"?([^";\r\n]+)"?`)
)

func extractMaterialFolderEncs(rawHTML []byte) map[string]string {
	out := map[string]string{}
	for _, m := range materialToOpenPattern.FindAllSubmatch(rawHTML, -1) {
		if len(m) >= 11 {
			dataID := strings.TrimSpace(string(m[3]))
			enc := strings.TrimSpace(string(m[10]))
			if dataID != "" && enc != "" {
				out[dataID] = enc
			}
		}
	}
	return out
}

func sanitizeDownloadFilename(name string) string {
	name = strings.TrimSpace(name)
	replacer := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "_", "*", "_", "?", "_",
		"\"", "_", "<", "_", ">", "_", "|", "_", "\r", "", "\n", "", "\t", " ",
	)
	name = replacer.Replace(name)
	for strings.Contains(name, "..") {
		name = strings.ReplaceAll(name, "..", "_")
	}
	name = strings.Trim(name, ". ")
	if name == "" {
		return "download.bin"
	}
	runes := []rune(name)
	if len(runes) > 160 {
		name = string(runes[:160])
	}
	return name
}

func parseContentDispositionFilename(cd string) string {
	if cd == "" {
		return ""
	}
	if m := cdFilenameStarPattern.FindStringSubmatch(cd); m != nil {
		raw := strings.TrimSpace(m[1])
		if decoded, err := url.QueryUnescape(raw); err == nil && decoded != "" {
			raw = decoded
		}
		if !utf8.ValidString(raw) {
			raw = latin1ToUTF8(raw)
		}
		return strings.Trim(raw, `" `)
	}
	if m := cdFilenamePattern.FindStringSubmatch(cd); m != nil {
		raw := strings.TrimSpace(m[1])
		if decoded, err := url.QueryUnescape(raw); err == nil && decoded != "" {
			raw = decoded
		}
		if !utf8.ValidString(raw) {
			raw = latin1ToUTF8(raw)
		}
		return strings.Trim(raw, `" `)
	}
	return ""
}

func latin1ToUTF8(s string) string {
	buf := make([]byte, 0, len(s))
	for _, r := range s {
		if r <= 0xff {
			buf = append(buf, byte(r))
		}
	}
	if utf8.Valid(buf) {
		return string(buf)
	}
	return s
}

func allowedDownloadCDN(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "cldisk.com" || strings.HasSuffix(h, ".cldisk.com") || h == "chaoxing.com" || strings.HasSuffix(h, ".chaoxing.com")
}

func isAntispiderResponse(loc string, body []byte) bool {
	l := strings.ToLower(loc)
	if strings.Contains(l, "antispider") || strings.Contains(l, "verify") {
		return true
	}
	s := strings.ToLower(string(body))
	return strings.Contains(s, "antispider") || strings.Contains(s, "人机验证") || strings.Contains(s, "9010")
}

func (c *Client) fetchMaterialFolder(ctx context.Context, cid, cl, cpi, folderDataID, folderEnc string) ([]MaterialItem, string, error) {
	q := url.Values{"courseid": {cid}, "clazzid": {cl}, "cpi": {cpi}, "ut": {"s"}}
	if folderDataID != "" {
		q.Set("dataId", folderDataID)
		if folderEnc != "" {
			q.Set("enc", folderEnc)
		}
	}
	b, err := c.get(ctx, materialDatalistURL+"?"+q.Encode())
	if err != nil {
		return nil, "", err
	}
	doc, err := html.Parse(bytes.NewReader(b))
	if err != nil {
		return nil, "", fault("UPSTREAM_SCHEMA", "invalid materials HTML")
	}
	rows := parseMaterialRows(doc)
	encs := extractMaterialFolderEncs(b)
	for i := range rows {
		if enc := encs[rows[i].ID]; enc != "" {
			rows[i].FolderEnc = enc
		}
	}
	return rows, text(doc), nil
}

type MaterialSearchMatch struct {
	MaterialItem
	FolderPath   string `json:"folder_path"`
	FolderDataID string `json:"folder_data_id,omitempty"`
}

func (c *Client) findMaterials(ctx context.Context, a map[string]any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	keyword := strings.TrimSpace(str(a, "keyword"))
	if keyword == "" {
		return nil, fault("INVALID_ARGUMENT", "keyword is required")
	}
	maxDepth := number(a, "max_depth", 2)
	if maxDepth < 1 || maxDepth > 3 {
		return nil, fault("INVALID_ARGUMENT", "max_depth must be 1..3")
	}
	co, err := c.resolveCourseTriple(ctx, a)
	if err != nil {
		return nil, err
	}
	cid, cl, cpi := co.ID, co.ClassID, co.CPI

	type queueEntry struct {
		dataID string
		enc    string
		path   string
		depth  int
	}
	queue := []queueEntry{{path: "/"}}
	visited := map[string]bool{}
	matches := []MaterialSearchMatch{}
	warnings := []string{}
	foldersVisited := 0
	kwLower := strings.ToLower(keyword)

	for len(queue) > 0 {
		if ctx.Err() != nil {
			warnings = append(warnings, "search stopped: request budget exhausted")
			break
		}
		if foldersVisited >= materialMaxSearchDirs {
			warnings = append(warnings, "search stopped: folder traversal limit reached")
			break
		}
		cur := queue[0]
		queue = queue[1:]
		visitKey := cur.dataID + ":" + cur.enc
		if visited[visitKey] {
			continue
		}
		visited[visitKey] = true
		foldersVisited++

		rows, _, err := c.fetchMaterialFolder(ctx, cid, cl, cpi, cur.dataID, cur.enc)
		if err != nil {
			if foldersVisited == 1 {
				return nil, err
			}
			warnings = append(warnings, "subfolder read skipped: "+academicCode(err))
			continue
		}
		for _, row := range rows {
			if strings.Contains(strings.ToLower(row.Name), kwLower) {
				matches = append(matches, MaterialSearchMatch{
					MaterialItem: row,
					FolderPath:   cur.path,
					FolderDataID: cur.dataID,
				})
			}
			if row.IsFolder && row.ID != "" && cur.depth < maxDepth {
				nextPath := cur.path
				if nextPath == "/" {
					nextPath = "/" + row.Name
				} else {
					nextPath = nextPath + "/" + row.Name
				}
				queue = append(queue, queueEntry{
					dataID: row.ID,
					enc:    row.FolderEnc,
					path:   nextPath,
					depth:  cur.depth + 1,
				})
			}
		}
	}

	return map[string]any{
		"items":           matches,
		"count":           len(matches),
		"folders_visited": foldersVisited,
		"complete":        len(warnings) == 0 && len(queue) == 0,
		"coverage":        "bounded_course_material_search",
		"warnings":        warnings,
		"fetched_at":      time.Now().UTC(),
	}, nil
}

type DownloadMaterialRequest struct {
	CourseID string
	ClassID  string
	CPI      string
	DataID   string
	Filename string
}

type DownloadMaterialResult struct {
	DataID    string    `json:"data_id"`
	Filename  string    `json:"filename"`
	SizeBytes int64     `json:"size_bytes"`
	Content   []byte    `json:"-"`
	FetchedAt time.Time `json:"fetched_at"`
}

func (c *Client) DownloadMaterial(ctx context.Context, req DownloadMaterialRequest) (DownloadMaterialResult, error) {
	if err := c.lock(ctx); err != nil {
		return DownloadMaterialResult{}, err
	}
	defer c.queries.Release()
	return c.downloadMaterialLocked(ctx, req, maxMaterialBytes)
}

// StreamMaterial streams a verified course material directly into dst using
// bounded constant memory (~32 KiB buffer) rather than loading up to 50 MiB
// into RAM. onHeaders is invoked once before body bytes are written.
func (c *Client) StreamMaterial(ctx context.Context, req DownloadMaterialRequest, onHeaders func(filename string, sizeBytes int64), dst io.Writer) (DownloadMaterialResult, error) {
	if err := c.lock(ctx); err != nil {
		return DownloadMaterialResult{}, err
	}
	defer c.queries.Release()
	if !digitsOnlyPattern.MatchString(req.DataID) {
		return DownloadMaterialResult{}, fault("INVALID_ARGUMENT", "data_id must contain digits only")
	}
	courses, err := c.fetchCourses(ctx)
	if err != nil {
		return DownloadMaterialResult{}, err
	}
	matched := false
	for _, co := range courses {
		if co.ID == req.CourseID && co.ClassID == req.ClassID && co.CPI == req.CPI {
			matched = true
			break
		}
	}
	if !matched {
		return DownloadMaterialResult{}, fault("COURSE_ACCESS", "course triple must match list_courses")
	}
	cdnURL, err := c.resolveMaterialCDNURL(ctx, req.CourseID, req.ClassID, req.CPI, req.DataID)
	if err != nil {
		return DownloadMaterialResult{}, err
	}
	cdnClient := c.newDownloadCDNClient(90 * time.Second)
	for attempt := 0; attempt < 2; attempt++ {
		cdnReq, err := http.NewRequestWithContext(c.requestContext(ctx), http.MethodGet, cdnURL, nil)
		if err != nil {
			return DownloadMaterialResult{}, fault("INVALID_URL", "invalid CDN request")
		}
		cdnReq.Header.Set("User-Agent", c.userAgent())
		cdnReq.Header.Set("Referer", "https://pan-yz.chaoxing.com/")
		resp, err := cdnClient.Do(cdnReq)
		if err != nil {
			return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "CDN download failed")
		}
		if resp.StatusCode == http.StatusAccepted && attempt == 0 {
			resp.Body.Close()
			select {
			case <-ctx.Done():
				return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "download cancelled")
			case <-time.After(1500 * time.Millisecond):
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			peek, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
			resp.Body.Close()
			if isAntispiderResponse("", peek) {
				return DownloadMaterialResult{}, fault("CAPTCHA_REQUIRED", "download blocked by antispider verification")
			}
			return DownloadMaterialResult{}, httpStatusFault(resp.StatusCode, "download_cdn")
		}
		if resp.ContentLength > maxMaterialBytes {
			resp.Body.Close()
			return DownloadMaterialResult{}, fault("RESPONSE_TOO_LARGE", "material exceeds size limit")
		}
		fname := strings.TrimSpace(req.Filename)
		if fname == "" {
			fname = parseContentDispositionFilename(resp.Header.Get("Content-Disposition"))
		}
		if fname == "" {
			fname = req.DataID + ".bin"
		}
		fname = sanitizeDownloadFilename(fname)
		if onHeaders != nil {
			onHeaders(fname, resp.ContentLength)
		}
		n, copyErr := io.Copy(dst, io.LimitReader(resp.Body, maxMaterialBytes+1))
		resp.Body.Close()
		if copyErr != nil {
			return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "CDN stream write failed")
		}
		if n > maxMaterialBytes {
			return DownloadMaterialResult{}, fault("RESPONSE_TOO_LARGE", "material exceeds size limit")
		}
		return DownloadMaterialResult{
			DataID:    req.DataID,
			Filename:  fname,
			SizeBytes: n,
			FetchedAt: time.Now().UTC(),
		}, nil
	}
	return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "CDN download failed after retry")
}

func (c *Client) newDownloadCDNClient(timeout time.Duration) http.Client {
	cdnClient := *c.http
	if timeout > 0 {
		cdnClient.Timeout = timeout
	}
	cdnClient.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 4 || !allowedDownloadCDN(r.URL) {
			return errors.New("blocked CDN redirect")
		}
		return nil
	}
	return cdnClient
}

func (c *Client) resolveMaterialCDNURL(ctx context.Context, cid, cl, cpi, dataID string) (string, error) {
	q := url.Values{
		"dataId":   {dataID},
		"classId":  {cl},
		"cpi":      {cpi},
		"courseId": {cid},
		"ut":       {"s"},
	}
	dlURL := materialDownloadURL + "?" + q.Encode()

	noRedirect := *c.http
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	for attempt := 0; attempt < 2; attempt++ {
		httpReq, err := http.NewRequestWithContext(c.requestContext(ctx), http.MethodGet, dlURL, nil)
		if err != nil {
			return "", fault("INVALID_URL", "invalid download endpoint")
		}
		httpReq.Header.Set("User-Agent", c.userAgent())
		resp, err := noRedirect.Do(httpReq)
		if err != nil {
			return "", fault("UPSTREAM_UNAVAILABLE", "download redirect failed")
		}
		peek, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		loc := resp.Header.Get("Location")
		if isAntispiderResponse(loc, peek) {
			return "", fault("CAPTCHA_REQUIRED", "download blocked by antispider verification")
		}
		if loginRequired(peek, resp) || strings.Contains(strings.ToLower(loc), "passport2.chaoxing.com") {
			if attempt == 0 {
				if err := c.login(ctx); err != nil {
					return "", err
				}
				continue
			}
			return "", fault("AUTH_REQUIRED", "download session rejected")
		}
		if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusMovedPermanently && resp.StatusCode != http.StatusTemporaryRedirect {
			return "", httpStatusFault(resp.StatusCode, "download")
		}
		parsed, err := url.Parse(loc)
		if err != nil || !allowedDownloadCDN(parsed) {
			return "", fault("INVALID_URL", "download CDN target not permitted")
		}
		return parsed.String(), nil
	}
	return "", fault("UPSTREAM_UNAVAILABLE", "download CDN redirect unavailable")
}

func (c *Client) downloadMaterialLocked(ctx context.Context, req DownloadMaterialRequest, maxBytes int64) (DownloadMaterialResult, error) {
	if !digitsOnlyPattern.MatchString(req.DataID) {
		return DownloadMaterialResult{}, fault("INVALID_ARGUMENT", "data_id must contain digits only")
	}
	if maxBytes <= 0 || maxBytes > maxMaterialBytes {
		maxBytes = maxMaterialBytes
	}

	courses, err := c.fetchCourses(ctx)
	if err != nil {
		return DownloadMaterialResult{}, err
	}
	matched := false
	for _, co := range courses {
		if co.ID == req.CourseID && co.ClassID == req.ClassID && co.CPI == req.CPI {
			matched = true
			break
		}
	}
	if !matched {
		return DownloadMaterialResult{}, fault("COURSE_ACCESS", "course triple must match list_courses")
	}

	cdnURL, err := c.resolveMaterialCDNURL(ctx, req.CourseID, req.ClassID, req.CPI, req.DataID)
	if err != nil {
		return DownloadMaterialResult{}, err
	}
	cdnClient := c.newDownloadCDNClient(90 * time.Second)

	for attempt := 0; attempt < 2; attempt++ {
		cdnReq, err := http.NewRequestWithContext(c.requestContext(ctx), http.MethodGet, cdnURL, nil)
		if err != nil {
			return DownloadMaterialResult{}, fault("INVALID_URL", "invalid CDN request")
		}
		cdnReq.Header.Set("User-Agent", c.userAgent())
		cdnReq.Header.Set("Referer", "https://pan-yz.chaoxing.com/")
		resp, err := cdnClient.Do(cdnReq)
		if err != nil {
			return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "CDN download failed")
		}
		if resp.StatusCode == http.StatusAccepted && attempt == 0 {
			resp.Body.Close()
			select {
			case <-ctx.Done():
				return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "download cancelled")
			case <-time.After(1500 * time.Millisecond):
			}
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		cd := resp.Header.Get("Content-Disposition")
		resp.Body.Close()
		if readErr != nil {
			return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "CDN stream read failed")
		}
		if int64(len(data)) > maxBytes {
			return DownloadMaterialResult{}, fault("RESPONSE_TOO_LARGE", "material exceeds size limit")
		}
		if resp.StatusCode != http.StatusOK {
			if isAntispiderResponse("", data[:min(len(data), 2048)]) {
				return DownloadMaterialResult{}, fault("CAPTCHA_REQUIRED", "download blocked by antispider verification")
			}
			return DownloadMaterialResult{}, httpStatusFault(resp.StatusCode, "download_cdn")
		}
		fname := strings.TrimSpace(req.Filename)
		if fname == "" {
			fname = parseContentDispositionFilename(cd)
		}
		if fname == "" {
			fname = req.DataID + ".bin"
		}
		fname = sanitizeDownloadFilename(fname)
		return DownloadMaterialResult{
			DataID:    req.DataID,
			Filename:  fname,
			SizeBytes: int64(len(data)),
			Content:   data,
			FetchedAt: time.Now().UTC(),
		}, nil
	}
	return DownloadMaterialResult{}, fault("UPSTREAM_UNAVAILABLE", "CDN download failed after retry")
}

func (c *Client) resolveCourseTriple(ctx context.Context, a map[string]any) (Course, error) {
	cid := strings.TrimSpace(str(a, "course_id"))
	cl := strings.TrimSpace(str(a, "class_id"))
	cpi := strings.TrimSpace(str(a, "cpi"))
	courseName := strings.TrimSpace(str(a, "course"))
	if cid == "" && cl == "" && cpi == "" && courseName == "" {
		return Course{}, fault("INVALID_ARGUMENT", "provide course or course_id/class_id/cpi")
	}
	courses, err := c.fetchCourses(ctx)
	if err != nil {
		return Course{}, err
	}
	if cid != "" && cl != "" && cpi != "" {
		for _, co := range courses {
			if co.ID == cid && co.ClassID == cl && co.CPI == cpi {
				return co, nil
			}
		}
		return Course{}, fault("INVALID_ARGUMENT", "course triple must match list_courses")
	}
	matches := []Course{}
	exactMatches := []Course{}
	seen := map[string]bool{}
	for _, co := range courses {
		if cid != "" && co.ID != cid {
			continue
		}
		if cl != "" && co.ClassID != cl {
			continue
		}
		if cpi != "" && co.CPI != cpi {
			continue
		}
		if courseName != "" && !strings.Contains(co.Name, courseName) {
			continue
		}
		key := co.ID + ":" + co.ClassID
		if seen[key] {
			continue
		}
		seen[key] = true
		matches = append(matches, co)
		if courseName != "" && co.Name == courseName {
			exactMatches = append(exactMatches, co)
		}
	}
	if len(exactMatches) == 1 {
		return exactMatches[0], nil
	}
	if len(matches) == 0 {
		return Course{}, fault("NOT_FOUND", "no enrolled course matches selector")
	}
	if len(matches) > 1 {
		return Course{}, fault("AMBIGUOUS_COURSE", "multiple courses match selector; pass course_id and class_id from list_courses")
	}
	return matches[0], nil
}

func isReadableInMemoryExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".docx", ".pptx", ".xlsx", ".pdf":
		return true
	default:
		return isPlainTextExt(strings.ToLower(ext))
	}
}

func (c *Client) planMaterialDownload(ctx context.Context, a map[string]any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dataID := strings.TrimSpace(str(a, "data_id"))
	if !digitsOnlyPattern.MatchString(dataID) {
		return nil, fault("INVALID_ARGUMENT", "data_id must contain digits only")
	}
	co, err := c.resolveCourseTriple(ctx, a)
	if err != nil {
		return nil, err
	}
	cdnURL, err := c.resolveMaterialCDNURL(ctx, co.ID, co.ClassID, co.CPI, dataID)
	if err != nil {
		return nil, err
	}
	cdnClient := c.newDownloadCDNClient(20 * time.Second)

	probe := func(method string, rangeHeader string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(c.requestContext(ctx), method, cdnURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", c.userAgent())
		req.Header.Set("Referer", "https://pan-yz.chaoxing.com/")
		if rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}
		return cdnClient.Do(req)
	}

	resp, err := probe(http.MethodHead, "")
	if err != nil || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		if resp != nil {
			resp.Body.Close()
		}
		resp, err = probe(http.MethodGet, "bytes=0-0")
	}
	if err != nil {
		return nil, fault("UPSTREAM_UNAVAILABLE", "CDN metadata probe failed")
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	cd := resp.Header.Get("Content-Disposition")
	ct := resp.Header.Get("Content-Type")
	clHeader := resp.Header.Get("Content-Length")
	crHeader := resp.Header.Get("Content-Range")
	status := resp.StatusCode
	resp.Body.Close()

	if status != http.StatusOK && status != http.StatusPartialContent && status != http.StatusAccepted {
		return nil, httpStatusFault(status, "download_plan_cdn")
	}

	var sizeBytes int64 = -1
	if crHeader != "" {
		if slash := strings.LastIndexByte(crHeader, '/'); slash >= 0 {
			if n, err := strconv.ParseInt(strings.TrimSpace(crHeader[slash+1:]), 10, 64); err == nil && n >= 0 {
				sizeBytes = n
			}
		}
	}
	if sizeBytes < 0 && clHeader != "" {
		if n, err := strconv.ParseInt(strings.TrimSpace(clHeader), 10, 64); err == nil && n >= 0 {
			sizeBytes = n
		}
	}

	fname := parseContentDispositionFilename(cd)
	if fname == "" {
		fname = dataID + ".bin"
	}
	fname = sanitizeDownloadFilename(fname)
	ext := strings.ToLower(filepath.Ext(fname))
	format := strings.TrimPrefix(ext, ".")
	if format == "" {
		format = "unknown"
	}
	withinDownload := sizeBytes < 0 || sizeBytes <= maxMaterialBytes
	readableInMem := isReadableInMemoryExt(ext) && (sizeBytes < 0 || sizeBytes <= maxReadableMaterialBytes)
	recommended := "download_material"
	if !withinDownload {
		recommended = "too_large"
	} else if readableInMem {
		recommended = "read_material"
	}

	return map[string]any{
		"course_id":             co.ID,
		"class_id":              co.ClassID,
		"cpi":                   co.CPI,
		"course":                co.Name,
		"data_id":               dataID,
		"filename":              fname,
		"format":                format,
		"content_type":          ct,
		"size_bytes":            sizeBytes,
		"readable_in_memory":    readableInMem,
		"within_download_limit": withinDownload,
		"recommended_action":    recommended,
		"complete":              true,
		"coverage":              "single_material_metadata_probe",
		"fetched_at":            time.Now().UTC(),
	}, nil
}
