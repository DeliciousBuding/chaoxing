package upstream

import (
	"context"
	"fmt"
	"sort"
	"time"
)

type TodayLesson struct {
	LessonID    string `json:"lesson_id,omitempty"`
	Name        string `json:"name"`
	Teacher     string `json:"teacher,omitempty"`
	Location    string `json:"location,omitempty"`
	Date        string `json:"date"`
	Week        int    `json:"week"`
	DayOfWeek   int    `json:"day_of_week"`
	WeekdayName string `json:"weekday_label"`
	BeginNumber int    `json:"begin_number"`
	Length      int    `json:"length"`
	StartTime   string `json:"start_time"`
	EndTime     string `json:"end_time"`
	Status      string `json:"status,omitempty"`
	MinutesLeft *int   `json:"minutes_until,omitempty"`
}

var chineseWeekdays = [...]string{"", "周一", "周二", "周三", "周四", "周五", "周六", "周日"}

func isoWeekday(t time.Time) int {
	w := int(t.Weekday())
	if w == 0 {
		return 7
	}
	return w
}

func lessonClockWindow(lesson ScheduleLesson, lessonTimes []string) (sh, sm, eh, em int) {
	sh, sm, eh, em = 8, 0, 8, 50
	endSec := lesson.BeginNumber + max(1, lesson.Length) - 1
	if lesson.BeginNumber-1 >= 0 && lesson.BeginNumber-1 < len(lessonTimes) {
		if a, b1, c1, d1, ok := parseTimeSlot(lessonTimes[lesson.BeginNumber-1]); ok {
			sh, sm, eh, em = a, b1, c1, d1
		}
	}
	if endSec-1 >= 0 && endSec-1 < len(lessonTimes) {
		if _, _, c1, d1, ok := parseTimeSlot(lessonTimes[endSec-1]); ok {
			eh, em = c1, d1
		}
	}
	return sh, sm, eh, em
}

func lessonHasWeek(weeks []int, target int) bool {
	for _, w := range weeks {
		if w == target {
			return true
		}
	}
	return false
}

func buildTodaySchedule(s SemesterSchedule, now time.Time) map[string]any {
	loc := shanghaiLocation()
	nowLocal := now.In(loc)
	todayDay := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
	curWeek := computeCurrentWeek(s.FirstWeekDateMs, nowLocal)
	wd := isoWeekday(nowLocal)
	inSemester := s.FirstWeekDateMs > 0 && curWeek >= 1 && (s.MaxWeek == 0 || curWeek <= s.MaxWeek)

	todayLessons := []TodayLesson{}
	var currentLesson *TodayLesson
	var nextLesson *TodayLesson
	var nextStart time.Time

	// Scan today + next 14 days for accurate today list and next upcoming lesson.
	for offset := 0; offset <= 14; offset++ {
		day := todayDay.AddDate(0, 0, offset)
		w := computeCurrentWeek(s.FirstWeekDateMs, day)
		if w < 1 || (s.MaxWeek > 0 && w > s.MaxWeek) {
			continue
		}
		dayWD := isoWeekday(day)
		dayDate := day.Format("2006-01-02")

		dayMatches := []TodayLesson{}
		for _, lesson := range s.Lessons {
			if lesson.DayOfWeek != dayWD || !lessonHasWeek(lesson.Weeks, w) {
				continue
			}
			sh, sm, eh, em := lessonClockWindow(lesson, s.LessonTimes)
			dtStart := time.Date(day.Year(), day.Month(), day.Day(), sh, sm, 0, 0, loc)
			dtEnd := time.Date(day.Year(), day.Month(), day.Day(), eh, em, 0, 0, loc)

			status := "upcoming"
			if !nowLocal.Before(dtStart) && nowLocal.Before(dtEnd) {
				status = "ongoing"
			} else if !nowLocal.Before(dtEnd) {
				status = "finished"
			}

			item := TodayLesson{
				LessonID:    lesson.LessonID,
				Name:        lesson.Name,
				Teacher:     lesson.Teacher,
				Location:    lesson.Location,
				Date:        dayDate,
				Week:        w,
				DayOfWeek:   dayWD,
				WeekdayName: chineseWeekdays[dayWD],
				BeginNumber: lesson.BeginNumber,
				Length:      lesson.Length,
				StartTime:   fmt.Sprintf("%02d:%02d", sh, sm),
				EndTime:     fmt.Sprintf("%02d:%02d", eh, em),
				Status:      status,
			}
			if offset == 0 {
				dayMatches = append(dayMatches, item)
			}
			if status == "ongoing" && currentLesson == nil {
				cp := item
				currentLesson = &cp
			}
			if dtStart.After(nowLocal) && (nextLesson == nil || dtStart.Before(nextStart)) {
				mins := int(dtStart.Sub(nowLocal).Minutes())
				if mins < 0 {
					mins = 0
				}
				cp := item
				cp.MinutesLeft = &mins
				nextLesson = &cp
				nextStart = dtStart
			}
		}

		if offset == 0 {
			sort.SliceStable(dayMatches, func(i, j int) bool {
				if dayMatches[i].BeginNumber != dayMatches[j].BeginNumber {
					return dayMatches[i].BeginNumber < dayMatches[j].BeginNumber
				}
				return dayMatches[i].Name < dayMatches[j].Name
			})
			todayLessons = dayMatches
		}
		if offset > 0 && nextLesson != nil {
			break
		}
	}

	out := map[string]any{
		"date":          todayDay.Format("2006-01-02"),
		"weekday":       wd,
		"weekday_label": chineseWeekdays[wd],
		"current_week":  curWeek,
		"in_semester":   inSemester,
		"school_year":   s.SchoolYear,
		"semester":      s.Semester,
		"today_lessons": todayLessons,
		"today_count":   len(todayLessons),
		"timezone":      "Asia/Shanghai",
		"source":        "chaoxing_kb_curriculum",
		"complete":      true,
		"coverage":      "today_and_next_14d_schedule",
		"warnings":      []string{"chaoxing kb schedule may differ from the official school timetable; do not use it as authoritative for sign-in or attendance scheduling"},
		"fetched_at":    s.FetchedAt,
	}
	if currentLesson != nil {
		out["current_lesson"] = currentLesson
	}
	if nextLesson != nil {
		out["next_lesson"] = nextLesson
	}
	return out
}

func (c *Client) scheduleToday(ctx context.Context, a map[string]any) (any, error) {
	sched, cacheHit, err := c.fetchSemesterSchedule(ctx, boolArg(a, "refresh"))
	if err != nil {
		return nil, err
	}
	out := buildTodaySchedule(sched, time.Now())
	out["cache_hit"] = cacheHit
	return out, nil
}
