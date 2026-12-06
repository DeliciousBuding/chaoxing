package upstream

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

func TestParseProfileHTML(t *testing.T) {
	htmlBody := []byte(`<html><body><a aria-label="账号：测试同学"></a><span id="siteName" title="示例大学"></span><script>var uid = '123456'; var fid = '9876';</script></body></html>`)
	p, err := parseProfileHTML(htmlBody)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.Name != "测试同学" || p.School != "示例大学" || p.UID != "123456" || p.FID != "9876" {
		t.Fatalf("unexpected profile: %+v", p)
	}
	if _, err := parseProfileHTML([]byte(`<html><body>empty</body></html>`)); err == nil {
		t.Fatal("expected UPSTREAM_SCHEMA for empty profile page")
	}
}

func TestScheduleAggregationAndICS(t *testing.T) {
	if got := compressWeeks([]int{1, 2, 3, 5, 7, 8}); got != "1-3,5,7-8" {
		t.Fatalf("compressWeeks=%q", got)
	}
	loc := shanghaiLocation()
	firstMonday := time.Date(2026, 9, 7, 0, 0, 0, 0, loc)
	if cw := computeCurrentWeek(firstMonday.UnixMilli(), time.Date(2026, 9, 21, 10, 0, 0, 0, loc)); cw != 3 {
		t.Fatalf("expected week 3, got %d", cw)
	}
	page1 := []byte(`{"result":1,"data":{"curriculum":{"schoolYear":"2026","semester":"1","maxWeek":2,"firstWeekDate":1788710400000,"lessonTimeConfigArray":["08:00-08:45","08:55-09:40"]},"lessonArray":[{"lessonId":"101","name":"计算机网络","teacherName":"张老师","location":"中303","dayOfWeek":2,"beginNumber":1,"length":2,"weeks":"1"}]}}`)
	meta, l1, err := parseSchedulePage(page1)
	if err != nil {
		t.Fatalf("parseSchedulePage: %v", err)
	}
	l2 := []rawScheduleLesson{{LessonID: "101", Name: "计算机网络", Teacher: "张老师", Location: "中303", DayOfWeek: 2, BeginNumber: 1, Length: 2, Weeks: []int{2}}}
	sched := aggregateSemesterLessons(meta, map[int][]rawScheduleLesson{1: l1, 2: l2}, time.Date(2026, 9, 10, 8, 0, 0, 0, loc))
	if len(sched.Lessons) != 1 || sched.Lessons[0].WeeksText != "1-2" {
		t.Fatalf("unexpected aggregated lessons: %+v", sched.Lessons)
	}
	ics, count, err := buildScheduleICS(sched)
	if err != nil {
		t.Fatalf("buildScheduleICS: %v", err)
	}
	if count != 2 || !strings.Contains(ics, "BEGIN:VCALENDAR") || !strings.Contains(ics, "DTSTART;TZID=Asia/Shanghai:") || !strings.Contains(ics, "TRIGGER:-PT30M") {
		t.Fatalf("unexpected ICS output (count=%d):\n%s", count, ics)
	}
	schedNoAnchor := sched
	schedNoAnchor.FirstWeekDateMs = 0
	if _, _, err := buildScheduleICS(schedNoAnchor); err == nil {
		t.Fatal("expected error when firstWeekDate is missing")
	}
}

func TestPanParsingAndValidation(t *testing.T) {
	indexHTML := []byte(`<script>const encstr = "deadbeef01"; const rootdir = "10001"; const currentPuid = "20002";</script>`)
	enc, root, puid, err := parsePanIndex(indexHTML)
	if err != nil || enc != "deadbeef01" || root != "10001" || puid != "20002" {
		t.Fatalf("parsePanIndex failed: %q %q %q %v", enc, root, puid, err)
	}
	if _, _, _, err := parsePanIndex([]byte(`<html>no vars</html>`)); err == nil {
		t.Fatal("expected UPSTREAM_SCHEMA for missing pan vars")
	}
	listJSON := []byte(`{"totalCount":2,"list":[{"id":501,"name":"实验指导.pdf","isfile":true,"filesize":2097152},{"id":502,"name":"课件目录","isfile":false}]}`)
	items, total, err := parsePanList(listJSON)
	if err != nil || total != 2 || len(items) != 2 {
		t.Fatalf("parsePanList failed: %+v total=%d err=%v", items, total, err)
	}
	if items[0].Kind != "file" || items[0].Size != "2.0MB" || items[1].Kind != "folder" {
		t.Fatalf("unexpected pan items: %+v", items)
	}
}

func TestMaterialEncSanitizeAndCDNPolicy(t *testing.T) {
	raw := []byte(`<dt onclick="toOpen('chap1','afolder',9001,'a','b','c',1,2,'x','enc9001abc')"></dt>`)
	encs := extractMaterialFolderEncs(raw)
	if encs["9001"] != "enc9001abc" {
		t.Fatalf("unexpected folder enc map: %+v", encs)
	}
	if got := sanitizeDownloadFilename(`../../evil/path:name*.pdf`); strings.Contains(got, "/") || strings.Contains(got, "..") || strings.Contains(got, ":") {
		t.Fatalf("unsafe sanitized filename: %q", got)
	}
	if got := parseContentDispositionFilename(`attachment; filename*=UTF-8''%E8%AF%BE%E4%BB%B6.pdf`); got != "课件.pdf" {
		t.Fatalf("unexpected parsed cd filename: %q", got)
	}
	okURL, _ := url.Parse("https://d0.cldisk.com/download/file.pdf")
	if !allowedDownloadCDN(okURL) {
		t.Fatal("expected cldisk.com CDN to be allowed")
	}
	for _, bad := range []string{"http://d0.cldisk.com/a", "https://evil.example.com/a", "https://d0.cldisk.com:8443/a"} {
		u, _ := url.Parse(bad)
		if allowedDownloadCDN(u) {
			t.Fatalf("expected %s to be rejected", bad)
		}
	}
	if !isAntispiderResponse("https://mooc1.chaoxing.com/antispiderShowVerify.ac", nil) {
		t.Fatal("expected antispider redirect to be detected")
	}
}

func TestNoticeIsUnread(t *testing.T) {
	if !noticeIsUnread(float64(0)) || !noticeIsUnread("0") || !noticeIsUnread(false) {
		t.Fatal("expected unread values to return true")
	}
	if noticeIsUnread(float64(1)) || noticeIsUnread("1") || noticeIsUnread(true) || noticeIsUnread(nil) {
		t.Fatal("expected read/nil values to return false")
	}
}

func TestParseAssignmentDetail(t *testing.T) {
	raw := `<html><body>
<div>题量: 2 满分: 100 最终成绩: 95分 教师评语: 实验分析完整</div>
<div class="questionLi">
  <h3 class="mark_name">1. (单选题, 50分) TCP 拥塞控制包含哪些阶段？</h3>
  <ul><li class="clearfix">A. 慢启动</li><li class="clearfix">B. 拥塞避免</li></ul>
  <div class="stuAnswerContent">A</div>
  <div class="rightAnswerContent">A</div>
  <div class="analysis">基础概念</div>
  <img src="https://p.ananas.chaoxing.com/star3/origin/abcdef0123456789abcdef0123456789.png" alt="拓扑图">
</div>
<div class="questionLi">
  <h3 class="mark_name">2. (简答题, 50分) 提交实验报告</h3>
  <span data='{"objectid":"11223344556677889900aabbccddeeff","name":"实验指导书.docx"}'></span>
</div>
</body></html>`
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	parsed := parseAssignmentDetail(doc, text(doc))
	if parsed.Meta.QuestionCount == nil || *parsed.Meta.QuestionCount != 2 || parsed.Meta.FullScore != "100" || parsed.Meta.Score != "95" {
		t.Fatalf("unexpected meta: %+v", parsed.Meta)
	}
	if len(parsed.Questions) != 2 {
		t.Fatalf("expected 2 questions, got %d", len(parsed.Questions))
	}
	if parsed.Questions[0].Type != "单选题" || parsed.Questions[0].MyAnswer != "A" || len(parsed.Questions[0].Options) != 2 {
		t.Fatalf("unexpected q1: %+v", parsed.Questions[0])
	}
	if len(parsed.Attachments) != 2 {
		t.Fatalf("expected 2 attachments, got %+v", parsed.Attachments)
	}
}

func buildTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractMaterialText(t *testing.T) {
	docxBytes := buildTestZip(t, map[string]string{
		"word/document.xml": `<w:document><w:body><w:p><w:r><w:t>实验一：网络抓包</w:t></w:r></w:p><w:p><w:r><w:t>使用 Wireshark 分析 TCP 三次握手</w:t></w:r></w:p></w:body></w:document>`,
	})
	txt, format, readable, truncated := extractMaterialText("lab1.docx", docxBytes, 1000)
	if !readable || truncated || format != "docx" || !strings.Contains(txt, "Wireshark") {
		t.Fatalf("docx extract failed: readable=%v format=%q txt=%q", readable, format, txt)
	}

	pptxBytes := buildTestZip(t, map[string]string{
		"ppt/slides/slide1.xml": `<p:sld><a:p><a:r><a:t>第一章 概述</a:t></a:r></a:p></p:sld>`,
		"ppt/slides/slide2.xml": `<p:sld><a:p><a:r><a:t>第二页 内容</a:t></a:r></a:p></p:sld>`,
	})
	ptxt, pfmt, pread, _ := extractMaterialText("slides.pptx", pptxBytes, 1000)
	if !pread || pfmt != "pptx" || !strings.Contains(ptxt, "--- Slide 1 ---") || !strings.Contains(ptxt, "--- Slide 2 ---") {
		t.Fatalf("pptx extract failed: %v %q %q", pread, pfmt, ptxt)
	}

	xlsxBytes := buildTestZip(t, map[string]string{
		"xl/sharedStrings.xml":     `<sst><si><t>学号</t></si><si><t>姓名</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>0</v></c><c t="s"><v>1</v></c></row></sheetData></worksheet>`,
	})
	xtxt, xfmt, xread, _ := extractMaterialText("roster.xlsx", xlsxBytes, 1000)
	if !xread || xfmt != "xlsx" || !strings.Contains(xtxt, "学号\t姓名") {
		t.Fatalf("xlsx extract failed: %v %q %q", xread, xfmt, xtxt)
	}

	if _, format, readable, _ := extractMaterialText("scan.pdf", []byte("%PDF-1.7 binary"), 1000); readable || format != "pdf" {
		t.Fatalf("expected pdf to be marked non-readable binary, got readable=%v format=%q", readable, format)
	}
}

func TestExtractPDFText(t *testing.T) {
	plainPDF := []byte("%PDF-1.4\n1 0 obj\n<< /Length 44 >>\nstream\nBT /F1 12 Tf (Hello Chaoxing PDF) Tj ET\nendstream\nendobj\n")
	txt, format, readable, truncated := extractMaterialText("notes.pdf", plainPDF, 1000)
	if !readable || truncated || format != "pdf" || !strings.Contains(txt, "Hello Chaoxing PDF") {
		t.Fatalf("plain pdf extract failed: readable=%v format=%q txt=%q", readable, format, txt)
	}

	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	_, _ = zw.Write([]byte("BT [(Chapter 1: ) -20 (TCP/IP) ] TJ ET"))
	_ = zw.Close()
	flatePDF := append([]byte("%PDF-1.4\n1 0 obj\n<< /Filter /FlateDecode >>\nstream\n"), zbuf.Bytes()...)
	flatePDF = append(flatePDF, []byte("\nendstream\nendobj\n")...)
	ftxt, ffmt, fread, _ := extractMaterialText("slides.pdf", flatePDF, 1000)
	if !fread || ffmt != "pdf" || !strings.Contains(ftxt, "Chapter 1:") || !strings.Contains(ftxt, "TCP/IP") {
		t.Fatalf("flate pdf extract failed: readable=%v format=%q txt=%q", fread, ffmt, ftxt)
	}
}

func TestAgentFeedHelpers(t *testing.T) {
	kinds, err := parseFeedKinds("")
	if err != nil || !kinds["assignment"] || !kinds["notice"] || !kinds["exam"] || kinds["activity"] {
		t.Fatalf("unexpected default kinds: %+v err=%v", kinds, err)
	}
	kinds2, err := parseFeedKinds("assignment, activity")
	if err != nil || !kinds2["assignment"] || !kinds2["activity"] || kinds2["notice"] {
		t.Fatalf("unexpected custom kinds: %+v err=%v", kinds2, err)
	}
	if _, err := parseFeedKinds("score"); err == nil {
		t.Fatal("expected unsupported kind to fail")
	}
	if _, ok, err := parseSinceTime("2026-10-01"); err != nil || !ok {
		t.Fatalf("expected YYYY-MM-DD since to parse: ok=%v err=%v", ok, err)
	}
	if _, ok, err := parseSinceTime("2026-10-01T08:00:00Z"); err != nil || !ok {
		t.Fatalf("expected RFC3339 since to parse: ok=%v err=%v", ok, err)
	}
	if _, _, err := parseSinceTime("not-a-date"); err == nil {
		t.Fatal("expected invalid since to fail")
	}
}

func TestBuildTodayScheduleAndDeadlineHorizon(t *testing.T) {
	loc := shanghaiLocation()
	firstMonday := time.Date(2026, 9, 7, 0, 0, 0, 0, loc)
	sched := SemesterSchedule{
		SchoolYear:      "2026",
		Semester:        "1",
		MaxWeek:         16,
		FirstWeekDateMs: firstMonday.UnixMilli(),
		LessonTimes:     []string{"08:00-08:45", "08:55-09:40", "10:00-10:45", "10:55-11:40"},
		Lessons: []ScheduleLesson{
			{Name: "计算机网络", DayOfWeek: 1, BeginNumber: 1, Length: 2, Weeks: []int{1, 2}},
			{Name: "操作系统", DayOfWeek: 1, BeginNumber: 3, Length: 2, Weeks: []int{1, 2}},
			{Name: "编译原理", DayOfWeek: 2, BeginNumber: 1, Length: 2, Weeks: []int{1, 2}},
		},
		FetchedAt: firstMonday.UTC(),
	}
	// Monday week 1 at 08:30 -> 计算机网络 ongoing, 操作系统 next
	now := time.Date(2026, 9, 7, 8, 30, 0, 0, loc)
	res := buildTodaySchedule(sched, now)
	if res["current_week"] != 1 || res["today_count"] != 2 {
		t.Fatalf("unexpected today schedule: %+v", res)
	}
	cur, ok := res["current_lesson"].(*TodayLesson)
	if !ok || cur == nil || cur.Name != "计算机网络" {
		t.Fatalf("expected ongoing 计算机网络, got %+v", res["current_lesson"])
	}
	nxt, ok := res["next_lesson"].(*TodayLesson)
	if !ok || nxt == nil || nxt.Name != "操作系统" || nxt.MinutesLeft == nil || *nxt.MinutesLeft != 90 {
		t.Fatalf("expected next 操作系统 in 90m, got %+v", res["next_lesson"])
	}

	// Monday evening -> next lesson should roll over to Tuesday 编译原理
	evening := time.Date(2026, 9, 7, 20, 0, 0, 0, loc)
	res2 := buildTodaySchedule(sched, evening)
	nxt2, ok := res2["next_lesson"].(*TodayLesson)
	if !ok || nxt2 == nil || nxt2.Name != "编译原理" || nxt2.Date != "2026-09-08" {
		t.Fatalf("expected tomorrow 编译原理, got %+v", res2["next_lesson"])
	}

	// Deadline year resolution
	due, ok := resolveDeadlineTime("09-10 23:59", now)
	if !ok || due.Year() != 2026 || due.Month() != 9 || due.Day() != 10 {
		t.Fatalf("unexpected resolved deadline: %v ok=%v", due, ok)
	}
}

func TestSafeChaoxingPageValidationAndSanitize(t *testing.T) {
	okURL, err := validateSafeChaoxingURL("https://mooc1.chaoxing.com/mooc-ans/mooc2/work/task?courseId=1&enc=secret123&cpi=999")
	if err != nil {
		t.Fatalf("expected valid chaoxing URL, got err=%v", err)
	}
	redacted := sanitizeReturnedURL(okURL)
	if strings.Contains(redacted, "secret123") || strings.Contains(redacted, "999") || !strings.Contains(redacted, "REDACTED") {
		t.Fatalf("expected sensitive params redacted, got %q", redacted)
	}
	for _, bad := range []string{
		"http://mooc1.chaoxing.com/a",
		"https://evil.example.com/a",
		"https://127.0.0.1/a",
		"https://mooc1.chaoxing.com:8443/a",
		"https://" + "tester" + "@mooc1.chaoxing.com/a",
		"https://passport2.chaoxing.com/fanyalogin",
		"https://mobilelearn.chaoxing.com/newsign/preSign",
		"https://mooc1.chaoxing.com/mooc-ans/work/addStudentWorkNew",
	} {
		if _, err := validateSafeChaoxingURL(bad); err == nil {
			t.Fatalf("expected %s to be rejected", bad)
		}
	}
	title, body := extractSafePageText([]byte(`<html><head><title>通知详情</title><style>.x{color:red}</style></head><body><script>alert(1)</script><input type="hidden" value="secret"><p>明天下午交实验报告</p></body></html>`))
	if title != "通知详情" || !strings.Contains(body, "明天下午交实验报告") || strings.Contains(body, "alert") || strings.Contains(body, "secret") {
		t.Fatalf("unexpected extracted page: title=%q body=%q", title, body)
	}
}
