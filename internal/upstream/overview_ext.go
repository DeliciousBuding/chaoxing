package upstream

import (
	"context"
	"sort"
	"strings"
	"time"
)

type CourseProgressSummary struct {
	CourseID       string `json:"course_id"`
	ClassID        string `json:"class_id"`
	CPI            string `json:"cpi"`
	Course         string `json:"course"`
	Teacher        string `json:"teacher,omitempty"`
	InSchedule     bool   `json:"in_schedule"`
	CompletedTasks *int   `json:"completed_tasks"`
	TotalTasks     *int   `json:"total_tasks"`
	PendingTasks   *int   `json:"pending_tasks"`
	Status         string `json:"status"`
	ErrorCode      string `json:"error_code,omitempty"`
}

func (c *Client) selectOverviewCourses(ctx context.Context, a map[string]any, maxCourses int) ([]Course, map[string]bool, []string, error) {
	courses, err := c.fetchCourses(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	warnings := []string{}
	scheduleNames := map[string]bool{}
	currentOnly := boolArg(a, "current_semester_only")
	if currentOnly {
		sched, _, err := c.fetchSemesterSchedule(ctx, false)
		if err != nil {
			warnings = append(warnings, "semester schedule unavailable; falling back to non-retired courses: "+academicCode(err))
		} else {
			scheduleNames = sched.CourseNames
			warnings = append(warnings, "current_semester_only filters by Chaoxing kb schedule, which may differ from the official school timetable")
		}
	} else if c.semesterSchedule != nil && time.Since(c.semesterScheduleAt) < semesterScheduleTTL {
		scheduleNames = c.semesterSchedule.CourseNames
	}

	hasSelector := str(a, "course") != "" || str(a, "course_id") != "" || str(a, "class_id") != ""
	selected := []Course{}
	seen := map[string]bool{}
	for _, co := range courses {
		if hasSelector {
			if s := str(a, "course"); s != "" && !strings.Contains(co.Name, s) {
				continue
			}
			if s := str(a, "course_id"); s != "" && co.ID != s {
				continue
			}
			if s := str(a, "class_id"); s != "" && co.ClassID != s {
				continue
			}
		} else {
			if co.Retired {
				continue
			}
			if currentOnly && len(scheduleNames) > 0 && !scheduleNames[normalizeCourseName(co.Name)] {
				continue
			}
		}
		key := co.ID + ":" + co.ClassID
		if seen[key] {
			continue
		}
		seen[key] = true
		selected = append(selected, co)
		if len(selected) >= maxCourses {
			if !hasSelector {
				warnings = append(warnings, "course list truncated to bounded scan limit")
			}
			break
		}
	}
	if len(selected) == 0 && hasSelector {
		return nil, scheduleNames, warnings, fault("NOT_FOUND", "no enrolled course matches query")
	}
	return selected, scheduleNames, warnings, nil
}

func (c *Client) progressOverview(ctx context.Context, a map[string]any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	limit := number(a, "limit", 12)
	if limit < 1 || limit > 20 {
		return nil, fault("INVALID_ARGUMENT", "limit must be 1..20")
	}
	selected, scheduleNames, warnings, err := c.selectOverviewCourses(ctx, a, limit)
	if err != nil {
		return nil, err
	}
	items := make([]CourseProgressSummary, 0, len(selected))
	totalPending := 0
	for _, co := range selected {
		if ctx.Err() != nil {
			warnings = append(warnings, "progress scan stopped: request budget exhausted")
			break
		}
		row := CourseProgressSummary{
			CourseID:   co.ID,
			ClassID:    co.ClassID,
			CPI:        co.CPI,
			Course:     co.Name,
			Teacher:    co.Teacher,
			InSchedule: scheduleNames[normalizeCourseName(co.Name)],
			Status:     "ok",
		}
		val, err := c.chapters(ctx, map[string]any{
			"course_id": co.ID,
			"class_id":  co.ClassID,
			"cpi":       co.CPI,
			"limit":     float64(100),
		})
		if err != nil {
			row.Status = "error"
			row.ErrorCode = academicCode(err)
			warnings = append(warnings, "chapter summary failed for course "+co.ID+": "+row.ErrorCode)
			items = append(items, row)
			continue
		}
		m, _ := val.(map[string]any)
		if donePtr, ok := m["completed_tasks"].(*int); ok && donePtr != nil {
			v := *donePtr
			row.CompletedTasks = &v
		}
		if totalPtr, ok := m["total_tasks"].(*int); ok && totalPtr != nil {
			v := *totalPtr
			row.TotalTasks = &v
		}
		if row.CompletedTasks != nil && row.TotalTasks != nil {
			rem := *row.TotalTasks - *row.CompletedTasks
			if rem < 0 {
				rem = 0
			}
			row.PendingTasks = &rem
			totalPending += rem
		}
		items = append(items, row)
	}

	sort.SliceStable(items, func(i, j int) bool {
		pi, pj := -1, -1
		if items[i].PendingTasks != nil {
			pi = *items[i].PendingTasks
		}
		if items[j].PendingTasks != nil {
			pj = *items[j].PendingTasks
		}
		if pi != pj {
			return pi > pj
		}
		return items[i].Course < items[j].Course
	})

	return map[string]any{
		"items":               items,
		"courses_checked":     len(items),
		"total_pending_tasks": totalPending,
		"complete":            false,
		"coverage":            "selected_course_chapter_summaries_only",
		"warnings":            warnings,
		"fetched_at":          time.Now().UTC(),
	}, nil
}

type DeadlineItem struct {
	Assignment    Assignment `json:"assignment"`
	StartTime     any        `json:"start_time"`
	Deadline      any        `json:"deadline"`
	Overdue       *bool      `json:"overdue,omitempty"`
	DaysUntilDue  *int       `json:"days_until_due,omitempty"`
	Timezone      string     `json:"timezone"`
	DatePrecision string     `json:"date_precision"`
	Summary       string     `json:"summary,omitempty"`
	DetailStatus  string     `json:"detail_status"`
}

func resolveDeadlineTime(raw string, now time.Time) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	loc := shanghaiLocation()
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return t, true
		}
	}
	for _, layout := range []string{"01-02 15:04", "1-2 15:04"} {
		if md, err := time.ParseInLocation(layout, raw, loc); err == nil {
			nowLocal := now.In(loc)
			best := time.Date(nowLocal.Year(), md.Month(), md.Day(), md.Hour(), md.Minute(), 0, 0, loc)
			bestDiff := best.Sub(nowLocal)
			if bestDiff < 0 {
				bestDiff = -bestDiff
			}
			for _, dy := range []int{-1, 1} {
				cand := time.Date(nowLocal.Year()+dy, md.Month(), md.Day(), md.Hour(), md.Minute(), 0, 0, loc)
				diff := cand.Sub(nowLocal)
				if diff < 0 {
					diff = -diff
				}
				if diff < bestDiff {
					best = cand
					bestDiff = diff
				}
			}
			return best, true
		}
	}
	return time.Time{}, false
}

func (c *Client) homeworkDeadlines(ctx context.Context, a map[string]any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	limit := number(a, "limit", 20)
	if limit < 1 || limit > 50 {
		return nil, fault("INVALID_ARGUMENT", "limit must be 1..50")
	}
	horizonDays := number(a, "horizon_days", 0)
	if horizonDays < 0 || horizonDays > 90 {
		return nil, fault("INVALID_ARGUMENT", "horizon_days must be 1..90")
	}
	selected, _, warnings, err := c.selectOverviewCourses(ctx, a, 12)
	if err != nil {
		return nil, err
	}
	candidates := []Assignment{}
	details := []AcademicCoverage{}
	for _, co := range selected {
		if ctx.Err() != nil {
			warnings = append(warnings, "deadline scan stopped: request budget exhausted")
			break
		}
		rows, ok, e := c.scanCourse(ctx, co)
		d := AcademicCoverage{CourseID: co.ID, ClassID: co.ClassID, Complete: ok && e == nil}
		if e != nil {
			d.Code = academicCode(e)
		} else if !ok {
			d.Code = "INCOMPLETE_SCAN"
		}
		if d.Code != "" {
			warnings = append(warnings, "assignment class scan incomplete: "+d.Code)
		}
		details = append(details, d)
		for _, row := range rows {
			if row.SubmissionState == "submitted" || row.AvailabilityState == "closed" {
				continue
			}
			candidates = append(candidates, row)
		}
	}

	maxDetails := min(limit, 20)
	items := make([]DeadlineItem, 0, min(len(candidates), maxDetails))
	now := time.Now()
	for i, row := range candidates {
		if i >= maxDetails {
			warnings = append(warnings, "detail fetch capped at bounded limit")
			break
		}
		if ctx.Err() != nil {
			warnings = append(warnings, "detail fetch stopped: request budget exhausted")
			break
		}
		item := DeadlineItem{
			Assignment:    row,
			Timezone:      "Asia/Shanghai",
			DatePrecision: "upstream_month_day; year not inferred",
			DetailStatus:  "ok",
		}
		val, err := c.detail(ctx, row.ID)
		if err != nil {
			item.DetailStatus = academicCode(err)
		} else if m, ok := val.(map[string]any); ok {
			item.StartTime = m["start_time"]
			item.Deadline = m["deadline"]
			if dlStr, ok := item.Deadline.(string); ok {
				if dueAt, parsed := resolveDeadlineTime(dlStr, now); parsed {
					ov := dueAt.Before(now)
					item.Overdue = &ov
					days := int(dueAt.Sub(now).Hours() / 24)
					item.DaysUntilDue = &days
					if horizonDays > 0 && !ov && days > horizonDays {
						continue
					}
				}
			}
			if s, ok := m["summary"].(string); ok {
				runes := []rune(s)
				if len(runes) > 200 {
					s = string(runes[:200]) + "…"
				}
				item.Summary = s
			}
		}
		items = append(items, item)
	}

	sort.SliceStable(items, func(i, j int) bool {
		di, _ := items[i].Deadline.(string)
		dj, _ := items[j].Deadline.(string)
		if di == "" && dj != "" {
			return false
		}
		if di != "" && dj == "" {
			return true
		}
		if di != dj {
			return di < dj
		}
		return items[i].Assignment.Title < items[j].Assignment.Title
	})

	return map[string]any{
		"items":            items,
		"total_candidates": len(candidates),
		"complete":         false,
		"coverage":         "selected_course_pending_assignment_deadlines",
		"coverage_details": academicCoverageDetails(details),
		"warnings":         warnings,
		"fetched_at":       time.Now().UTC(),
	}, nil
}
