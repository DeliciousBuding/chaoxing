package upstream

import (
	"bytes"
	"context"
	"strings"
	"time"

	"golang.org/x/net/html"
)

type Exam struct {
	Title             string   `json:"title"`
	Course            string   `json:"course"`
	SubmissionState   string   `json:"submission_state"`
	AvailabilityState string   `json:"availability_state"`
	RawStatus         string   `json:"raw_status"`
	RawColumns        []string `json:"raw_columns"`
	Provenance        string   `json:"provenance"`
}

func parseExams(b []byte) (any, error) {
	doc, e := html.Parse(bytes.NewReader(b))
	if e != nil {
		return nil, e
	}
	rows := [][]string{}
	headers := []string{}
	walk(doc, func(n *html.Node) {
		if n.Data == "th" {
			headers = append(headers, text(n))
		}
	})
	walk(doc, func(n *html.Node) {
		if n.Data == "tr" && hasClass(n, "dataTr") {
			r := []string{}
			for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
				if ch.Data == "td" {
					r = append(r, text(ch))
				}
			}
			rows = append(rows, r)
		}
	})
	if len(rows) == 0 && !strings.Contains(text(doc), "暂无") {
		return nil, fault("UPSTREAM_SCHEMA", "exam table not recognized")
	}
	exams := []Exam{}
	for _, columns := range rows {
		exam := Exam{RawColumns: columns, SubmissionState: "unknown", AvailabilityState: "unknown", Provenance: "exam_list_table"}
		// Header evidence only: table positions are not an upstream contract.
		if len(columns) == len(headers) {
			for i, header := range headers {
				switch header {
				case "考试名称", "考试标题":
					exam.Title = columns[i]
				case "课程名称", "所属课程":
					exam.Course = columns[i]
				case "状态", "考试状态":
					exam.RawStatus = columns[i]
				}
			}
		}
		exam.SubmissionState, exam.AvailabilityState = academicStates(exam.RawStatus)
		exams = append(exams, exam)
	}
	return map[string]any{"items": rows, "exams": exams, "raw_headers": headers, "complete": false, "coverage": "exam_list_page_only; account coverage and pagination not established", "warnings": []string{"exam coverage incomplete; unmapped columns remain raw"}, "fetched_at": time.Now().UTC()}, nil
}

func (c *Client) examList(ctx context.Context) (any, error) {
	const examCacheTTL = 2 * time.Minute
	cacheHit := false
	b := c.examsCache
	if len(b) > 0 && time.Since(c.examsCacheAt) < examCacheTTL {
		cacheHit = true
	} else {
		var e error
		b, e = c.get(ctx, api+"/exam-ans/exam/test/examcode/examlist")
		if e != nil {
			return nil, e
		}
		c.examsCache = append([]byte(nil), b...)
		c.examsCacheAt = time.Now()
	}
	res, err := parseExams(b)
	if err != nil {
		if !cacheHit {
			c.examsCache = nil
		}
		return nil, err
	}
	if m, ok := res.(map[string]any); ok {
		m["cache_hit"] = cacheHit
	}
	return res, nil
}
