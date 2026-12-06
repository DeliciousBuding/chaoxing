package upstream

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	scheduleLessonsURL  = "https://kb.chaoxing.com/pc/curriculum/getMyLessons"
	semesterScheduleTTL = 6 * time.Hour
)

type ScheduleLesson struct {
	LessonID    string `json:"lesson_id,omitempty"`
	Name        string `json:"name"`
	Teacher     string `json:"teacher,omitempty"`
	Location    string `json:"location,omitempty"`
	DayOfWeek   int    `json:"day_of_week"`
	BeginNumber int    `json:"begin_number"`
	Length      int    `json:"length"`
	Weeks       []int  `json:"weeks"`
	WeeksText   string `json:"weeks_text"`
}

type SemesterSchedule struct {
	SchoolYear      string           `json:"school_year,omitempty"`
	Semester        string           `json:"semester,omitempty"`
	MaxWeek         int              `json:"max_week"`
	FirstWeekDateMs int64            `json:"first_week_date_ms,omitempty"`
	CurrentWeek     int              `json:"current_week,omitempty"`
	LessonTimes     []string         `json:"lesson_times,omitempty"`
	Lessons         []ScheduleLesson `json:"lessons"`
	CourseNames     map[string]bool  `json:"-"`
	FetchedAt       time.Time        `json:"fetched_at"`
}

type scheduleCurriculumMeta struct {
	SchoolYear      string
	Semester        string
	MaxWeek         int
	FirstWeekDateMs int64
	LessonTimes     []string
}

type rawScheduleLesson struct {
	LessonID    string
	Name        string
	Teacher     string
	Location    string
	DayOfWeek   int
	BeginNumber int
	Length      int
	Weeks       []int
}

func shanghaiLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}

func computeCurrentWeek(firstWeekDateMs int64, now time.Time) int {
	if firstWeekDateMs <= 0 {
		return 0
	}
	loc := shanghaiLocation()
	start := time.UnixMilli(firstWeekDateMs).In(loc)
	startDay := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	nowLocal := now.In(loc)
	nowDay := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	days := int(nowDay.Sub(startDay).Hours() / 24)
	if days < 0 {
		return 0
	}
	return days/7 + 1
}

func compressWeeks(weeks []int) string {
	if len(weeks) == 0 {
		return ""
	}
	seen := map[int]bool{}
	sorted := make([]int, 0, len(weeks))
	for _, w := range weeks {
		if w > 0 && !seen[w] {
			seen[w] = true
			sorted = append(sorted, w)
		}
	}
	sort.Ints(sorted)
	parts := []string{}
	start, prev := sorted[0], sorted[0]
	for _, w := range sorted[1:] {
		if w == prev+1 {
			prev = w
			continue
		}
		if start == prev {
			parts = append(parts, strconv.Itoa(start))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", start, prev))
		}
		start, prev = w, w
	}
	if start == prev {
		parts = append(parts, strconv.Itoa(start))
	} else {
		parts = append(parts, fmt.Sprintf("%d-%d", start, prev))
	}
	return strings.Join(parts, ",")
}

func parseWeeksField(v any, fallbackWeek int) []int {
	s := strings.TrimSpace(id(v))
	if s == "" {
		if fallbackWeek > 0 {
			return []int{fallbackWeek}
		}
		return nil
	}
	out := []int{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if dash := strings.IndexByte(part, '-'); dash > 0 {
			a, e1 := strconv.Atoi(strings.TrimSpace(part[:dash]))
			b, e2 := strconv.Atoi(strings.TrimSpace(part[dash+1:]))
			if e1 == nil && e2 == nil && a > 0 && b >= a && b <= 30 {
				for w := a; w <= b; w++ {
					out = append(out, w)
				}
			}
			continue
		}
		if w, err := strconv.Atoi(part); err == nil && w > 0 && w <= 30 {
			out = append(out, w)
		}
	}
	if len(out) == 0 && fallbackWeek > 0 {
		return []int{fallbackWeek}
	}
	return out
}

func intFromAny(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case json.Number:
		i, _ := strconv.Atoi(x.String())
		return i
	case string:
		i, _ := strconv.Atoi(strings.TrimSpace(x))
		return i
	}
	return 0
}

func int64FromAny(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case json.Number:
		i, _ := strconv.ParseInt(x.String(), 10, 64)
		return i
	case string:
		i, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return i
	}
	return 0
}

func parseSchedulePage(b []byte) (scheduleCurriculumMeta, []rawScheduleLesson, error) {
	var raw map[string]any
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return scheduleCurriculumMeta{}, nil, fault("UPSTREAM_SCHEMA", "schedule response not JSON")
	}
	if intFromAny(raw["result"]) != 1 {
		return scheduleCurriculumMeta{}, nil, fault("UPSTREAM_SCHEMA", "schedule response rejected")
	}
	data, _ := raw["data"].(map[string]any)
	if data == nil {
		return scheduleCurriculumMeta{}, nil, fault("UPSTREAM_SCHEMA", "schedule data missing")
	}
	meta := scheduleCurriculumMeta{}
	if cur, ok := data["curriculum"].(map[string]any); ok {
		meta.SchoolYear = strings.TrimSpace(id(cur["schoolYear"]))
		meta.Semester = strings.TrimSpace(id(cur["semester"]))
		meta.MaxWeek = intFromAny(cur["maxWeek"])
		meta.FirstWeekDateMs = int64FromAny(cur["firstWeekDate"])
		if arr, ok := cur["lessonTimeConfigArray"].([]any); ok {
			for _, item := range arr {
				if s := strings.TrimSpace(id(item)); s != "" {
					meta.LessonTimes = append(meta.LessonTimes, s)
				}
			}
		}
	}
	lessons := []rawScheduleLesson{}
	if arr, ok := data["lessonArray"].([]any); ok {
		for _, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name := strings.TrimSpace(str(m, "name"))
			if name == "" {
				continue
			}
			day := intFromAny(m["dayOfWeek"])
			begin := intFromAny(m["beginNumber"])
			length := intFromAny(m["length"])
			if length <= 0 {
				length = 1
			}
			lessons = append(lessons, rawScheduleLesson{
				LessonID:    strings.TrimSpace(id(m["lessonId"])),
				Name:        name,
				Teacher:     strings.TrimSpace(str(m, "teacherName")),
				Location:    strings.TrimSpace(str(m, "location")),
				DayOfWeek:   day,
				BeginNumber: begin,
				Length:      length,
				Weeks:       parseWeeksField(m["weeks"], 0),
			})
		}
	}
	return meta, lessons, nil
}

func aggregateSemesterLessons(meta scheduleCurriculumMeta, perWeek map[int][]rawScheduleLesson, now time.Time) SemesterSchedule {
	type lessonKey struct {
		lessonID    string
		name        string
		teacher     string
		location    string
		dayOfWeek   int
		beginNumber int
		length      int
	}
	grouped := map[lessonKey]map[int]bool{}
	keys := []lessonKey{}
	courseNames := map[string]bool{}

	weekNums := make([]int, 0, len(perWeek))
	for w := range perWeek {
		weekNums = append(weekNums, w)
	}
	sort.Ints(weekNums)

	for _, w := range weekNums {
		for _, l := range perWeek[w] {
			k := lessonKey{
				lessonID:    l.LessonID,
				name:        l.Name,
				teacher:     l.Teacher,
				location:    l.Location,
				dayOfWeek:   l.DayOfWeek,
				beginNumber: l.BeginNumber,
				length:      l.Length,
			}
			if _, ok := grouped[k]; !ok {
				grouped[k] = map[int]bool{}
				keys = append(keys, k)
			}
			if len(l.Weeks) > 0 {
				for _, lw := range l.Weeks {
					grouped[k][lw] = true
				}
			} else if w > 0 {
				grouped[k][w] = true
			}
			courseNames[normalizeCourseName(l.Name)] = true
		}
	}

	sort.Slice(keys, func(i, j int) bool {
		if keys[i].dayOfWeek != keys[j].dayOfWeek {
			return keys[i].dayOfWeek < keys[j].dayOfWeek
		}
		if keys[i].beginNumber != keys[j].beginNumber {
			return keys[i].beginNumber < keys[j].beginNumber
		}
		return keys[i].name < keys[j].name
	})

	lessons := make([]ScheduleLesson, 0, len(keys))
	for _, k := range keys {
		ws := make([]int, 0, len(grouped[k]))
		for w := range grouped[k] {
			ws = append(ws, w)
		}
		sort.Ints(ws)
		lessons = append(lessons, ScheduleLesson{
			LessonID:    k.lessonID,
			Name:        k.name,
			Teacher:     k.teacher,
			Location:    k.location,
			DayOfWeek:   k.dayOfWeek,
			BeginNumber: k.beginNumber,
			Length:      k.length,
			Weeks:       ws,
			WeeksText:   compressWeeks(ws),
		})
	}
	return SemesterSchedule{
		SchoolYear:      meta.SchoolYear,
		Semester:        meta.Semester,
		MaxWeek:         meta.MaxWeek,
		FirstWeekDateMs: meta.FirstWeekDateMs,
		CurrentWeek:     computeCurrentWeek(meta.FirstWeekDateMs, now),
		LessonTimes:     meta.LessonTimes,
		Lessons:         lessons,
		CourseNames:     courseNames,
		FetchedAt:       now.UTC(),
	}
}

func normalizeCourseName(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(name)), ""))
}

func (c *Client) fetchSemesterSchedule(ctx context.Context, forceRefresh bool) (SemesterSchedule, bool, error) {
	if !forceRefresh && c.semesterSchedule != nil && time.Since(c.semesterScheduleAt) < semesterScheduleTTL {
		cached := *c.semesterSchedule
		cached.CurrentWeek = computeCurrentWeek(cached.FirstWeekDateMs, time.Now())
		return cached, true, nil
	}
	if _, err := c.fetchCourses(ctx); err != nil {
		return SemesterSchedule{}, false, err
	}
	// Week 1 establishes maxWeek, firstWeekDate and lessonTimeConfigArray.
	b1, err := c.authenticatedRead(ctx, "POST", scheduleLessonsURL, url.Values{"week": {"1"}})
	if err != nil {
		return SemesterSchedule{}, false, err
	}
	meta, w1Lessons, err := parseSchedulePage(b1)
	if err != nil {
		return SemesterSchedule{}, false, err
	}
	maxWeek := meta.MaxWeek
	if maxWeek <= 0 {
		maxWeek = 20
	}
	if maxWeek > 30 {
		maxWeek = 30
	}
	meta.MaxWeek = maxWeek
	perWeek := map[int][]rawScheduleLesson{1: w1Lessons}
	for w := 2; w <= maxWeek; w++ {
		if ctx.Err() != nil {
			break
		}
		bw, err := c.authenticatedRead(ctx, "POST", scheduleLessonsURL, url.Values{"week": {strconv.Itoa(w)}})
		if err != nil {
			// Return partial-free error only if week 1 failed; subsequent week failures stop early.
			return SemesterSchedule{}, false, err
		}
		_, wl, err := parseSchedulePage(bw)
		if err != nil {
			return SemesterSchedule{}, false, err
		}
		perWeek[w] = wl
	}
	sched := aggregateSemesterLessons(meta, perWeek, time.Now())
	c.semesterSchedule = &sched
	c.semesterScheduleAt = time.Now()
	return sched, false, nil
}

func parseTimeSlot(slot string) (startH, startM, endH, endM int, ok bool) {
	parts := strings.Split(strings.TrimSpace(slot), "-")
	if len(parts) != 2 {
		return 0, 0, 0, 0, false
	}
	sParts := strings.Split(strings.TrimSpace(parts[0]), ":")
	eParts := strings.Split(strings.TrimSpace(parts[1]), ":")
	if len(sParts) != 2 || len(eParts) != 2 {
		return 0, 0, 0, 0, false
	}
	sh, e1 := strconv.Atoi(sParts[0])
	sm, e2 := strconv.Atoi(sParts[1])
	eh, e3 := strconv.Atoi(eParts[0])
	em, e4 := strconv.Atoi(eParts[1])
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
		return 0, 0, 0, 0, false
	}
	if sh < 0 || sh > 23 || eh < 0 || eh > 23 || sm < 0 || sm > 59 || em < 0 || em > 59 {
		return 0, 0, 0, 0, false
	}
	return sh, sm, eh, em, true
}

func icsEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, ";", `\;`)
	s = strings.ReplaceAll(s, ",", `\,`)
	s = strings.ReplaceAll(s, "\r\n", `\n`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

func buildScheduleICS(s SemesterSchedule) (string, int, error) {
	if s.FirstWeekDateMs <= 0 {
		return "", 0, fault("UPSTREAM_SCHEMA", "schedule missing firstWeekDate; cannot compute calendar dates")
	}
	loc := shanghaiLocation()
	firstMonday := time.UnixMilli(s.FirstWeekDateMs).In(loc)
	firstDay := time.Date(firstMonday.Year(), firstMonday.Month(), firstMonday.Day(), 0, 0, 0, 0, loc)
	dtstamp := time.Now().UTC().Format("20060102T150405Z")

	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\n")
	b.WriteString("VERSION:2.0\r\n")
	b.WriteString("PRODID:-//Chaoxing//Schedule//CN\r\n")
	b.WriteString("CALSCALE:GREGORIAN\r\n")
	b.WriteString("X-WR-TIMEZONE:Asia/Shanghai\r\n")
	b.WriteString("BEGIN:VTIMEZONE\r\n")
	b.WriteString("TZID:Asia/Shanghai\r\n")
	b.WriteString("BEGIN:STANDARD\r\n")
	b.WriteString("DTSTART:19700101T000000\r\n")
	b.WriteString("TZOFFSETFROM:+0800\r\n")
	b.WriteString("TZOFFSETTO:+0800\r\n")
	b.WriteString("TZNAME:CST\r\n")
	b.WriteString("END:STANDARD\r\n")
	b.WriteString("END:VTIMEZONE\r\n")

	count := 0
	for _, lesson := range s.Lessons {
		if lesson.DayOfWeek < 1 || lesson.DayOfWeek > 7 || lesson.BeginNumber < 1 {
			continue
		}
		endSec := lesson.BeginNumber + max(1, lesson.Length) - 1
		sh, sm, eh, em := 8, 0, 8, 50
		if lesson.BeginNumber-1 < len(s.LessonTimes) {
			if a, b1, c1, d1, ok := parseTimeSlot(s.LessonTimes[lesson.BeginNumber-1]); ok {
				sh, sm, eh, em = a, b1, c1, d1
			}
		}
		if endSec-1 < len(s.LessonTimes) {
			if _, _, c1, d1, ok := parseTimeSlot(s.LessonTimes[endSec-1]); ok {
				eh, em = c1, d1
			}
		}
		for _, w := range lesson.Weeks {
			if w < 1 {
				continue
			}
			day := firstDay.AddDate(0, 0, (w-1)*7+(lesson.DayOfWeek-1))
			dtStart := time.Date(day.Year(), day.Month(), day.Day(), sh, sm, 0, 0, loc)
			dtEnd := time.Date(day.Year(), day.Month(), day.Day(), eh, em, 0, 0, loc)
			uidRaw := fmt.Sprintf("%s|%d|%d|%d|%s", lesson.Name, w, lesson.DayOfWeek, lesson.BeginNumber, lesson.Location)
			sum := sha256.Sum256([]byte(uidRaw))
			uid := hex.EncodeToString(sum[:12]) + "@chaoxing.local"

			descParts := []string{}
			if lesson.Teacher != "" {
				descParts = append(descParts, "教师: "+lesson.Teacher)
			}
			descParts = append(descParts, fmt.Sprintf("第%d周 第%d-%d节", w, lesson.BeginNumber, endSec))

			b.WriteString("BEGIN:VEVENT\r\n")
			b.WriteString("UID:" + uid + "\r\n")
			b.WriteString("DTSTAMP:" + dtstamp + "\r\n")
			b.WriteString("DTSTART;TZID=Asia/Shanghai:" + dtStart.Format("20060102T150405") + "\r\n")
			b.WriteString("DTEND;TZID=Asia/Shanghai:" + dtEnd.Format("20060102T150405") + "\r\n")
			b.WriteString("SUMMARY:" + icsEscape(lesson.Name) + "\r\n")
			if lesson.Location != "" {
				b.WriteString("LOCATION:" + icsEscape(lesson.Location) + "\r\n")
			}
			b.WriteString("DESCRIPTION:" + icsEscape(strings.Join(descParts, " / ")) + "\r\n")
			b.WriteString("BEGIN:VALARM\r\n")
			b.WriteString("TRIGGER:-PT30M\r\n")
			b.WriteString("ACTION:DISPLAY\r\n")
			b.WriteString("DESCRIPTION:" + icsEscape(lesson.Name) + "\r\n")
			b.WriteString("END:VALARM\r\n")
			b.WriteString("END:VEVENT\r\n")
			count++
		}
	}
	b.WriteString("END:VCALENDAR\r\n")
	return b.String(), count, nil
}

func (c *Client) exportScheduleICS(ctx context.Context, a map[string]any) (any, error) {
	sched, cacheHit, err := c.fetchSemesterSchedule(ctx, boolArg(a, "refresh"))
	if err != nil {
		return nil, err
	}
	ics, count, err := buildScheduleICS(sched)
	if err != nil {
		return nil, err
	}
	filename := "schedule.ics"
	if sched.SchoolYear != "" && sched.Semester != "" {
		filename = fmt.Sprintf("schedule-%s-%s.ics", sanitizeDownloadFilename(sched.SchoolYear), sanitizeDownloadFilename(sched.Semester))
	}
	return map[string]any{
		"ics":         ics,
		"filename":    filename,
		"event_count": count,
		"school_year": sched.SchoolYear,
		"semester":    sched.Semester,
		"cache_hit":   cacheHit,
		"complete":    true,
		"coverage":    "full_semester_schedule_ics",
		"fetched_at":  sched.FetchedAt,
	}, nil
}
