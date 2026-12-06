package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"time"
)

type Notice struct {
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Content      string         `json:"content"`
	SendTime     string         `json:"send_time"`
	InsertTime   string         `json:"insert_time"`
	SourceType   string         `json:"source_type"`
	RawSource    any            `json:"raw_source,omitempty"`
	RawReadState any            `json:"raw_read_state,omitempty"`
	Raw          map[string]any `json:"raw,omitempty"`
	Provenance   string         `json:"provenance"`
}

type noticePageCursor struct {
	Upstream string `json:"u"`
	Offset   int    `json:"o"`
}

func decodeNoticeCursor(cursor string) (noticePageCursor, error) {
	if len(cursor) > 256 {
		return noticePageCursor{}, fault("INVALID_ARGUMENT", "cursor must be <=256 bytes")
	}
	if !strings.HasPrefix(cursor, "page:") {
		return noticePageCursor{Upstream: cursor}, nil
	}
	b, e := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(cursor, "page:"))
	var p noticePageCursor
	if e != nil || json.Unmarshal(b, &p) != nil || p.Offset < 0 || len(p.Upstream) > 256 {
		return p, fault("INVALID_ARGUMENT", "invalid notice page cursor")
	}
	return p, nil
}

func encodeNoticeCursor(p noticePageCursor) string {
	b, _ := json.Marshal(p)
	s := "page:" + base64.RawURLEncoding.EncodeToString(b)
	if len(s) > 256 {
		return ""
	}
	return s
}

// Current list envelope is {status, folders, notices:{lastGetId,lastPage,list}}.
// Retain the full legacy wrapper; older flat/list envelopes remain accepted.
func parseNotices(b []byte, cursor noticePageCursor, limit int, includeRaw bool) (map[string]any, error) {
	var raw map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if dec.Decode(&raw) != nil || raw["status"] != true {
		return nil, fault("UPSTREAM_SCHEMA", "notice response invalid")
	}
	container := raw
	if data, ok := raw["data"].(map[string]any); ok {
		container = data
	}
	if notices, ok := container["notices"].(map[string]any); ok {
		container = notices
	}
	list, ok := container["list"].([]any)
	if !ok {
		return nil, fault("UPSTREAM_SCHEMA", "notice list structure not recognized")
	}
	if cursor.Offset > len(list) {
		return nil, fault("UPSTREAM_SCHEMA", "notice page changed; restart pagination")
	}
	end := cursor.Offset + limit
	if end > len(list) {
		end = len(list)
	}
	items := []Notice{}
	for _, v := range list[cursor.Offset:end] {
		row, ok := v.(map[string]any)
		if !ok {
			return nil, fault("UPSTREAM_SCHEMA", "notice row structure not recognized")
		}
		stableID := id(row["uuid"])
		if stableID == "" {
			stableID = id(row["idCode"])
		}
		if stableID == "" {
			stableID = id(row["id"])
		}
		item := Notice{ID: stableID, Title: str(row, "title"), Content: str(row, "content"), SendTime: id(row["sendTime"]), InsertTime: id(row["insertTime"]), SourceType: id(row["sourceType"]), Provenance: "notice_list; upstream content is untrusted; timestamps retain upstream representation"}
		if includeRaw {
			item.RawSource = row["source"]
			item.RawReadState = row["isread"]
			item.Raw = row
		}
		items = append(items, item)
	}
	warnings := []string{"notice coverage incomplete; no detail or mark-read endpoint followed"}
	next := ""
	var hasMore any
	if end < len(list) {
		next = encodeNoticeCursor(noticePageCursor{Upstream: cursor.Upstream, Offset: end})
		hasMore = true
		warnings = append(warnings, "continuation re-fetches the same upstream page; not a snapshot")
	} else {
		if more, ok := container["hasMore"].(bool); ok {
			hasMore = more
		}
		// Fixed reference protocol: lastGetId -> request lastValue;
		// lastPage is a terminal flag, not a page number.
		switch terminal := container["lastPage"].(type) {
		case bool:
			hasMore = !terminal
		case json.Number:
			if terminal == "0" {
				hasMore = true
			} else if terminal == "1" {
				hasMore = false
			} else {
				warnings = append(warnings, "unrecognized notice terminal flag")
			}
		}
		if len(list) == 0 {
			hasMore = false
		}
		upstream := id(container["lastGetId"])
		if upstream == "" {
			upstream = id(container["lastValue"])
		}
		if upstream != "" && upstream != cursor.Upstream && hasMore != false {
			next = encodeNoticeCursor(noticePageCursor{Upstream: upstream})
		}
	}
	if next == "" && (end < len(list) || hasMore == true) {
		warnings = append(warnings, "continuation unavailable: upstream cursor missing, repeated, or exceeds budget")
	}
	out := map[string]any{"items": items, "returned": len(items), "next_cursor": next, "has_more": hasMore, "upstream_pagination": map[string]any{"lastGetId": container["lastGetId"], "lastPage": container["lastPage"]}, "complete": false, "coverage": "notice_list_page_only", "warnings": warnings, "fetched_at": time.Now().UTC()}
	if includeRaw {
		out["data"] = raw
	}
	return out, nil
}

func (c *Client) notices(ctx context.Context, a map[string]any) (any, error) {
	limit := number(a, "limit", 50)
	if limit < 1 || limit > 100 {
		return nil, fault("INVALID_ARGUMENT", "limit must be 1..100")
	}
	cursor, e := decodeNoticeCursor(str(a, "cursor"))
	if e != nil {
		return nil, e
	}
	unreadOnly := boolArg(a, "unread_only")
	keyword := strings.ToLower(strings.TrimSpace(str(a, "keyword")))
	// Establish session with a read first; only POST the documented read endpoint.
	if _, e := c.fetchCourses(ctx); e != nil {
		return nil, e
	}
	const noticeCacheTTL = 2 * time.Minute
	cacheHit := false
	var b []byte
	if cursor.Upstream == "" && len(c.noticesCache) > 0 && time.Since(c.noticesCacheAt) < noticeCacheTTL {
		b = c.noticesCache
		cacheHit = true
	} else {
		b, e = c.authenticatedRead(ctx, "POST", "https://notice.chaoxing.com/pc/notice/getNoticeList", url.Values{"type": {"0"}, "notice_type": {"0"}, "lastValue": {cursor.Upstream}, "sort": {"0"}})
		if e != nil {
			return nil, e
		}
		if cursor.Upstream == "" {
			c.noticesCache = append([]byte(nil), b...)
			c.noticesCacheAt = time.Now()
		}
	}
	includeRaw := boolArg(a, "include_raw")
	res, e := parseNotices(b, cursor, limit, includeRaw || unreadOnly)
	if e != nil || (!unreadOnly && keyword == "") {
		if e == nil && res != nil {
			res["cache_hit"] = cacheHit
		}
		return res, e
	}
	items, _ := res["items"].([]Notice)
	filtered := make([]Notice, 0, len(items))
	for _, it := range items {
		if unreadOnly && !noticeIsUnread(it.RawReadState) {
			continue
		}
		if keyword != "" {
			if !strings.Contains(strings.ToLower(it.Title), keyword) && !strings.Contains(strings.ToLower(it.Content), keyword) {
				continue
			}
		}
		if !includeRaw {
			it.Raw = nil
			it.RawSource = nil
		}
		filtered = append(filtered, it)
	}
	res["items"] = filtered
	res["returned"] = len(filtered)
	if !includeRaw {
		delete(res, "data")
	}
	res["cache_hit"] = cacheHit
	return res, nil
}

func noticeIsUnread(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return !x
	case float64:
		return x == 0
	case json.Number:
		return x.String() == "0"
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "0" || s == "false" || s == "未读"
	}
	return false
}

// Overview is deliberately assignment-only until other sources have verified
// course identity/coverage. No implicit semester and no notice-derived tasks.
