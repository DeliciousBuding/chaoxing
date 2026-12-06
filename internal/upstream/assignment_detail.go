package upstream

import (
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

type AssignmentDetailMeta struct {
	QuestionCount  *int   `json:"question_count,omitempty"`
	FullScore      string `json:"full_score,omitempty"`
	Score          string `json:"score,omitempty"`
	TeacherComment string `json:"teacher_comment,omitempty"`
}

type AssignmentAttachment struct {
	Name     string `json:"name"`
	ObjectID string `json:"object_id,omitempty"`
	Kind     string `json:"kind"`
	Source   string `json:"source"`
}

type AssignmentQuestionView struct {
	Index         int                    `json:"index"`
	Type          string                 `json:"type,omitempty"`
	Title         string                 `json:"title"`
	Score         string                 `json:"score,omitempty"`
	Options       []string               `json:"options,omitempty"`
	MyAnswer      string                 `json:"my_answer,omitempty"`
	CorrectAnswer string                 `json:"correct_answer,omitempty"`
	Analysis      string                 `json:"analysis,omitempty"`
	Attachments   []AssignmentAttachment `json:"attachments,omitempty"`
}

type ParsedAssignmentDetail struct {
	Meta        AssignmentDetailMeta     `json:"meta_info"`
	Questions   []AssignmentQuestionView `json:"questions"`
	Attachments []AssignmentAttachment   `json:"attachments"`
}

var (
	detailQCountPattern   = regexp.MustCompile(`题量\s*[:：]\s*(\d+)`)
	detailFullScorePat    = regexp.MustCompile(`满分\s*[:：]\s*([0-9]+(?:\.[0-9]+)?)`)
	detailScorePattern    = regexp.MustCompile(`(?:最终成绩|成绩|得分|智能分析)\s*[:：]?\s*([0-9]+(?:\.[0-9]+)?)\s*分?`)
	detailCommentPattern  = regexp.MustCompile(`(?:教师评语|批阅评语|评语)\s*[:：]\s*([^\n\r]{1,500})`)
	objectIDHexPattern    = regexp.MustCompile(`[0-9a-fA-F]{24,64}`)
	questionScoreParenPat = regexp.MustCompile(`[（(]([0-9]+(?:\.[0-9]+)?\s*分)[）)]`)
)

func parseAssignmentDetail(doc *html.Node, flatText string) ParsedAssignmentDetail {
	res := ParsedAssignmentDetail{
		Questions:   []AssignmentQuestionView{},
		Attachments: []AssignmentAttachment{},
	}
	if m := detailQCountPattern.FindStringSubmatch(flatText); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 0 {
			res.Meta.QuestionCount = &n
		}
	}
	if m := detailFullScorePat.FindStringSubmatch(flatText); m != nil {
		res.Meta.FullScore = m[1]
	}
	if m := detailScorePattern.FindStringSubmatch(flatText); m != nil {
		res.Meta.Score = m[1]
	}
	if m := detailCommentPattern.FindStringSubmatch(flatText); m != nil {
		res.Meta.TeacherComment = strings.TrimSpace(m[1])
	}

	seenAttach := map[string]bool{}
	collectAttachments := func(root *html.Node, source string) []AssignmentAttachment {
		local := []AssignmentAttachment{}
		walk(root, func(n *html.Node) {
			if n.Type != html.ElementNode {
				return
			}
			// Extract objectid from attributes or JSON data attributes (Chaoxing embeds attachments this way).
			objID := firstNonBlank(attr(n, "objectid"), attr(n, "objectId"), attr(n, "data-objectid"))
			name := firstNonBlank(attr(n, "filename"), attr(n, "title"), attr(n, "data-name"))
			if objID == "" {
				if rawData := strings.TrimSpace(attr(n, "data")); strings.HasPrefix(rawData, "{") {
					var m map[string]any
					if json.Unmarshal([]byte(rawData), &m) == nil {
						objID = firstNonBlank(id(m["objectid"]), id(m["objectId"]))
						if name == "" {
							name = firstNonBlank(str(m, "name"), str(m, "filename"))
						}
					}
				}
			}
			if objID != "" {
				if name == "" {
					name = strings.TrimSpace(text(n))
				}
				if name == "" {
					name = objID
				}
				key := "file:" + objID
				if !seenAttach[key] {
					seenAttach[key] = true
					att := AssignmentAttachment{Name: truncateRunes(name, 160), ObjectID: objID, Kind: "file", Source: source}
					local = append(local, att)
					res.Attachments = append(res.Attachments, att)
				}
				return
			}
			// Check download links inside assignment pages without exposing signed URLs.
			if n.Data == "a" {
				href := attr(n, "href")
				if strings.Contains(href, "download") || strings.Contains(href, "objectid=") || strings.Contains(href, "cldisk.com") {
					extractedID := ""
					if u, err := url.Parse(href); err == nil {
						extractedID = firstNonBlank(u.Query().Get("objectid"), u.Query().Get("objectId"), u.Query().Get("dataId"))
					}
					if extractedID == "" {
						extractedID = objectIDHexPattern.FindString(href)
					}
					label := firstNonBlank(strings.TrimSpace(text(n)), attr(n, "title"), extractedID)
					if label != "" {
						key := "link:" + extractedID + ":" + label
						if !seenAttach[key] {
							seenAttach[key] = true
							att := AssignmentAttachment{Name: truncateRunes(label, 160), ObjectID: extractedID, Kind: "file", Source: source}
							local = append(local, att)
							res.Attachments = append(res.Attachments, att)
						}
					}
				}
			}
			// Embedded images inside question prompts/answers (ignore UI icons/avatars).
			if n.Data == "img" {
				src := strings.TrimSpace(attr(n, "src"))
				if src == "" || strings.HasPrefix(src, "data:") {
					return
				}
				lower := strings.ToLower(src)
				if strings.Contains(lower, "ananas") || strings.Contains(lower, "cldisk") || strings.Contains(lower, "chaoxing.com/star3") || strings.Contains(lower, "p.ananas") {
					obj := objectIDHexPattern.FindString(src)
					imgName := firstNonBlank(attr(n, "alt"), attr(n, "title"), path.Base(src))
					key := "img:" + obj + ":" + imgName
					if !seenAttach[key] {
						seenAttach[key] = true
						att := AssignmentAttachment{Name: truncateRunes(imgName, 160), ObjectID: obj, Kind: "image", Source: source}
						local = append(local, att)
						res.Attachments = append(res.Attachments, att)
					}
				}
			}
		})
		return local
	}

	// Collect structured questions across both editable and graded/submitted Chaoxing DOM templates.
	qIdx := 0
	walk(doc, func(n *html.Node) {
		if n.Type != html.ElementNode || n.Data != "div" {
			return
		}
		if !hasClass(n, "questionLi") && !hasClass(n, "TiMu") && !hasClass(n, "mark_item") {
			return
		}
		// Skip outer wrapper if it contains nested questionLi/TiMu nodes.
		if hasClass(n, "mark_item") && first(n, func(v *html.Node) bool { return v != n && (hasClass(v, "questionLi") || hasClass(v, "TiMu")) }) != nil {
			return
		}
		titleNode := first(n, func(v *html.Node) bool {
			return hasClass(v, "mark_name") || hasClass(v, "Zy_TItle") || hasClass(v, "qtContent") || hasClass(v, "newZy_TItle")
		})
		title := ""
		if titleNode != nil {
			title = strings.TrimSpace(text(titleNode))
		}
		if title == "" {
			return
		}
		qIdx++
		q := AssignmentQuestionView{
			Index: qIdx,
			Title: truncateRunes(title, 2000),
		}
		if m := workTitleTypePattern.FindString(workTitleNumberPattern.ReplaceAllString(title, "")); m != "" {
			q.Type = strings.Trim(strings.TrimSpace(m), "()（）[]【】")
		}
		if m := questionScoreParenPat.FindStringSubmatch(title); m != nil {
			q.Score = strings.TrimSpace(m[1])
		}
		// Options
		walk(n, func(v *html.Node) {
			if v.Type != html.ElementNode {
				return
			}
			if (v.Data == "li" && (hasClass(v, "clearfix") || hasClass(v, "answerBg"))) || (v.Data == "div" && hasClass(v, "answerBg")) {
				opt := strings.TrimSpace(text(v))
				if opt != "" && len(q.Options) < 16 {
					q.Options = append(q.Options, truncateRunes(opt, 400))
				}
			}
		})
		// Student answer / Correct answer / Analysis (graded/submitted views)
		if ansNode := first(n, func(v *html.Node) bool {
			return hasClass(v, "stuAnswerContent") || hasClass(v, "myAnswer") || hasClass(v, "mark_answer")
		}); ansNode != nil {
			q.MyAnswer = truncateRunes(strings.TrimSpace(text(ansNode)), 2000)
		}
		if keyNode := first(n, func(v *html.Node) bool {
			return hasClass(v, "rightAnswerContent") || hasClass(v, "mark_key")
		}); keyNode != nil {
			q.CorrectAnswer = truncateRunes(strings.TrimSpace(text(keyNode)), 1000)
		}
		if anaNode := first(n, func(v *html.Node) bool {
			return hasClass(v, "analysis") || hasClass(v, "mark_fill")
		}); anaNode != nil {
			q.Analysis = truncateRunes(strings.TrimSpace(text(anaNode)), 1000)
		}
		q.Attachments = collectAttachments(n, "question")
		res.Questions = append(res.Questions, q)
	})

	// Also sweep the full page for top-level assignment attachments outside question blocks.
	collectAttachments(doc, "assignment_page")

	if res.Meta.QuestionCount == nil && len(res.Questions) > 0 {
		cnt := len(res.Questions)
		res.Meta.QuestionCount = &cnt
	}
	return res
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > maxLen {
		return string(r[:maxLen]) + "…"
	}
	return string(r)
}
