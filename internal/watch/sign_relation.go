package watch

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/DeliciousBuding/chaoxing/internal/upstream"
)

const (
	// maxSignRelationReads bounds the extra detail reads one class poll may
	// spend on pairing newly seen sign cards.
	maxSignRelationReads = 2
	// maxSignRelationAttempts stops a card whose detail keeps failing from
	// being re-read on every poll while it stays active.
	maxSignRelationAttempts = 2
	// maxSignOutPolls bounds the extra class reads made for an announced
	// sign-out that has not appeared at its publish time.
	maxSignOutPolls = 3
)

// refreshSignRelations records the upstream pairing for sign cards and, for a
// sign-out, the independent attendance state of the main sign-in it closes. An
// active sign card is read once when it appears; a sign-out that already ended
// within the last day is read once too, so a session the watcher missed still
// reports which sign-in it closes. Reads are bounded and never block
// discovery: a failed read leaves the pairing unknown instead of guessing one
// from the title.
func (r *Runner) refreshSignRelations(ctx context.Context, items []upstream.Activity, class Class) {
	reader, ok := r.signer.(SignRelationReader)
	if !ok {
		return
	}
	now := r.now()
	reads := 0
	for _, item := range items {
		if item.CourseID != class.CourseID || item.ClassID != class.ClassID || item.Kind != "signin" || !relationEligible(item, now) {
			continue
		}
		k := key(item)
		e := r.state[k]
		if e.Relation != nil && (e.Relation.MainSignInID == "" || e.MainAttendance != "") {
			continue
		}
		if reads >= maxSignRelationReads || e.RelationAttempts >= maxSignRelationAttempts {
			continue
		}
		reads++
		e.RelationAttempts++
		if e.Relation == nil {
			relation, err := reader.ReadSignRelation(ctx, item.CourseID, item.ClassID, item.ID)
			if err != nil {
				log.Printf("activity watch: sign relation unavailable activity=%s: %s", item.ID, upstream.SafeFault(err).Code)
				r.state[k] = e
				continue
			}
			e.Relation = &relation
			if relation.Role == upstream.SignRoleSignIn && relation.SignOutPublishAt != nil && relation.SignOutPublishAt.After(now) && e.SignOutDueAt.IsZero() {
				e.SignOutDueAt = *relation.SignOutPublishAt
			}
		}
		if e.Relation.MainSignInID != "" && e.MainAttendance == "" {
			if verifier, ok := r.signer.(SignVerifier); ok {
				proof, err := verifier.VerifySignActivity(ctx, upstream.SignRequest{CourseID: item.CourseID, ClassID: item.ClassID, ActivityID: e.Relation.MainSignInID})
				e.MainAttendance = "unconfirmed"
				if err == nil && proof.Verified {
					e.MainAttendance = "confirmed"
				}
			}
		}
		r.state[k] = e
		log.Printf(
			"activity watch: sign relation activity=%s class=%s role=%s main_sign_in=%s sign_out=%s publish_at=%s main_attendance=%s",
			item.ID, class.ClassID, e.Relation.Role, orDash(e.Relation.MainSignInID), orDash(e.Relation.SignOutID),
			optionalTime(e.Relation.SignOutPublishAt), orDash(e.MainAttendance),
		)
	}
	if reads > 0 {
		r.persistState()
	}
}

// relationEligible keeps pairing reads to cards where a pairing can still
// matter: an active sign card, or a sign-out that ended within the last day.
func relationEligible(item upstream.Activity, now time.Time) bool {
	if item.Signable && item.State == "active" {
		return true
	}
	if item.SignRole != upstream.SignRoleSignOut || item.State != "finished" || item.EndsAt == nil {
		return false
	}
	return now.Sub(*item.EndsAt) < 24*time.Hour
}

// resolveSignOutDue drops an announced sign-out once the class feed actually
// contains a sign-out card, so the extra read at the publish time stops.
func (r *Runner) resolveSignOutDue(items []upstream.Activity, class Class) {
	published := false
	for _, item := range items {
		if item.CourseID == class.CourseID && item.ClassID == class.ClassID && item.SignRole == upstream.SignRoleSignOut {
			published = true
			break
		}
	}
	if !published {
		return
	}
	prefix := class.CourseID + ":" + class.ClassID + ":"
	resolved := false
	for k, e := range r.state {
		if !strings.HasPrefix(k, prefix) || (e.SignOutDueAt.IsZero() && e.SignOutPolls == 0) {
			continue
		}
		e.SignOutDueAt, e.SignOutPolls = time.Time{}, 0
		r.state[k] = e
		resolved = true
	}
	if resolved {
		log.Printf("activity watch: signout publish resolved class=%s", class.ClassID)
	}
}

// claimSignOutPoll counts one extra class read for an announced sign-out whose
// publish time has passed. The class is read at most maxSignOutPolls times.
func (r *Runner) claimSignOutPoll(class Class, now time.Time) bool {
	prefix := class.CourseID + ":" + class.ClassID + ":"
	due := false
	for k, e := range r.state {
		if !strings.HasPrefix(k, prefix) || e.SignOutDueAt.IsZero() || now.Before(e.SignOutDueAt) {
			continue
		}
		e.SignOutPolls++
		log.Printf("activity watch: signout publish poll class=%s activity=%s due=%s attempt=%d/%d", class.ClassID, strings.TrimPrefix(k, prefix), e.SignOutDueAt.In(shanghai).Format(time.RFC3339), e.SignOutPolls, maxSignOutPolls)
		if e.SignOutPolls >= maxSignOutPolls {
			e.SignOutDueAt, e.SignOutPolls = time.Time{}, 0
		}
		r.state[k] = e
		due = true
	}
	if due {
		r.persistState()
	}
	return due
}

// signOutWake is the delay until the next announced sign-out publish time.
func (r *Runner) signOutWake(now time.Time) (time.Duration, bool) {
	var best time.Duration
	found := false
	for _, e := range r.state {
		if e.SignOutDueAt.IsZero() || e.SignOutPolls >= maxSignOutPolls {
			continue
		}
		delay := max(time.Second, e.SignOutDueAt.Sub(now))
		if !found || delay < best {
			best, found = delay, true
		}
	}
	return best, found
}

// signNoun names the operator-facing action for a sign card. A sign-out is a
// separate upstream card with its own attendance record, so every sign
// notification has to say which half it is.
func signNoun(a upstream.Activity) string {
	if a.SignRole == upstream.SignRoleSignOut {
		return "签退"
	}
	return "签到"
}

func alreadySignedTitle(a upstream.Activity) string {
	if a.SignRole == upstream.SignRoleSignOut {
		return "✅ 学习通已签退（非本次提交）"
	}
	return "✅ 学习通已签（非本次提交）"
}

// signRelationLines reports the recorded pairing for one activity. An unknown
// pairing stays explicitly unknown; it is never inferred from the card title.
func (r *Runner) signRelationLines(item upstream.Activity) []string {
	lines := []string{}
	e := r.state[key(item)]
	relation := e.Relation
	if item.SignRole == upstream.SignRoleSignOut || (relation != nil && relation.Role == upstream.SignRoleSignOut) {
		lines = append(lines, "类型：签退")
		switch {
		case relation == nil:
			return append(lines, "关联签到：未读取到上游关联信息")
		case relation.MainSignInID == "":
			return append(lines, "关联签到：上游未提供主签到活动")
		}
		line := "关联签到：" + relation.MainSignInID
		switch e.MainAttendance {
		case "confirmed":
			line += "（考勤已确认）"
		case "unconfirmed":
			line += "（考勤未确认）"
		default:
			line += "（考勤未读取）"
		}
		return append(lines, line)
	}
	if relation == nil {
		return lines
	}
	if relation.SignOutID != "" {
		return append(lines, "签退活动：上游已发布（活动 "+relation.SignOutID+"）")
	}
	if relation.SignOutPublishAt != nil {
		return append(lines, "签退安排：上游已设置签退，将于 "+relation.SignOutPublishAt.In(shanghai).Format("01-02 15:04")+" 发布")
	}
	return lines
}

// orDash keeps log fields aligned: an unknown value is "-" rather than empty.
func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func optionalTime(value *time.Time) string {
	if value == nil {
		return "-"
	}
	return value.In(shanghai).Format(time.RFC3339)
}

func appendBodyLines(body string, lines []string) string {
	for _, line := range lines {
		body += "\n" + line
	}
	return body
}
