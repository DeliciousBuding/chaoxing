package watch

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DeliciousBuding/chaoxing/internal/upstream"
)

// relationSigner covers the three watcher-facing boundaries a paired sign-in /
// sign-out decision needs: submission, the upstream pairing read and the
// independent attendance read of the main sign-in.
type relationSigner struct {
	requests  []upstream.SignRequest
	reads     []string
	relations map[string]upstream.SignRelation
	verified  map[string]bool
}

func (s *relationSigner) SignActivity(_ context.Context, req upstream.SignRequest) (upstream.SignResult, error) {
	s.requests = append(s.requests, req)
	return upstream.SignResult{ActivityID: req.ActivityID, CourseID: req.CourseID, ClassID: req.ClassID, Method: "location", State: "signed", Submitted: true, Verified: true, StateSource: "attendance"}, nil
}

func (s *relationSigner) ReadSignRelation(_ context.Context, _, _, activityID string) (upstream.SignRelation, error) {
	s.reads = append(s.reads, activityID)
	relation, ok := s.relations[activityID]
	if !ok {
		return upstream.SignRelation{}, &upstream.Fault{Code: "UPSTREAM_SCHEMA"}
	}
	return relation, nil
}

func (s *relationSigner) VerifySignActivity(_ context.Context, req upstream.SignRequest) (upstream.SignResult, error) {
	proof := upstream.SignResult{ActivityID: req.ActivityID, CourseID: req.CourseID, ClassID: req.ClassID, Method: "none", State: "signed", StateSource: "attendance", Verified: s.verified[req.ActivityID]}
	if !proof.Verified {
		return proof, &upstream.Fault{Code: "SIGN_VERIFICATION_PENDING"}
	}
	return proof, nil
}

func TestSignOutCardIsLabelledAndLinkedToMainSignIn(t *testing.T) {
	now := time.Date(2026, 12, 4, 17, 40, 0, 0, shanghai)
	item := signIn("c", "k", "out-1", true)
	item.SignRole, item.Title = upstream.SignRoleSignOut, "位置签到-签退"
	source, sender := &fakeSource{items: []upstream.Activity{item}}, &fakeSender{}
	signer := &relationSigner{
		relations: map[string]upstream.SignRelation{"out-1": {Role: upstream.SignRoleSignOut, MainSignInID: "main-1"}},
		verified:  map[string]bool{"main-1": true},
	}
	r, err := New(Config{Interval: time.Minute, AutoSign: true, StatePath: filepath.Join(t.TempDir(), "watch.json"), Classes: []Class{{CourseID: "c", ClassID: "k"}}}, source, sender, signer)
	if err != nil {
		t.Fatal(err)
	}
	r.now = func() time.Time { return now }
	r.Tick(context.Background())

	if len(sender.sent) != 2 || sender.sent[0].Title != "✅ 学习通自动签退成功" || sender.sent[1].Title != "🔔 学习通签退发现提醒" {
		t.Fatalf("sign-out was not labelled: %+v", sender.sent)
	}
	discovery := sender.sent[1].Body
	if !strings.Contains(discovery, "类型：签退") || !strings.Contains(discovery, "关联签到：main-1（考勤已确认）") {
		t.Fatalf("discovery lost the pairing: %s", discovery)
	}
	if !strings.Contains(sender.sent[0].Body, "关联签到：main-1（考勤已确认）") {
		t.Fatalf("result lost the pairing: %s", sender.sent[0].Body)
	}
	e := r.state[key(item)]
	if e.Relation == nil || e.Relation.MainSignInID != "main-1" || e.MainAttendance != "confirmed" || e.Status != "signed" {
		t.Fatalf("pairing not persisted: %+v", e)
	}
	if len(signer.reads) != 1 || signer.requests[0].ActivityID != "out-1" {
		t.Fatalf("unexpected upstream work: reads=%v requests=%+v", signer.reads, signer.requests)
	}

	// A later poll must not re-read the pairing or re-submit the sign-out.
	r.Tick(context.Background())
	if len(signer.reads) != 1 || len(signer.requests) != 1 || len(sender.sent) != 2 {
		t.Fatalf("repeat work: reads=%v requests=%d alerts=%d", signer.reads, len(signer.requests), len(sender.sent))
	}
}

func TestUnconfirmedMainSignInIsReportedNotInferred(t *testing.T) {
	now := time.Date(2026, 12, 4, 17, 40, 0, 0, shanghai)
	item := signIn("c", "k", "out-1", true)
	item.SignRole = upstream.SignRoleSignOut
	sender := &fakeSender{}
	signer := &relationSigner{relations: map[string]upstream.SignRelation{"out-1": {Role: upstream.SignRoleSignOut, MainSignInID: "main-1"}}}
	r, err := New(Config{Interval: time.Minute, AutoSign: true, StatePath: filepath.Join(t.TempDir(), "watch.json"), Classes: []Class{{CourseID: "c", ClassID: "k"}}}, &fakeSource{items: []upstream.Activity{item}}, sender, signer)
	if err != nil {
		t.Fatal(err)
	}
	r.now = func() time.Time { return now }
	r.Tick(context.Background())
	if !strings.Contains(sender.sent[1].Body, "关联签到：main-1（考勤未确认）") {
		t.Fatalf("unconfirmed main sign-in was not reported: %s", sender.sent[1].Body)
	}
}

func TestFailedPairingReadStaysUnknownAndIsNotRetriedForever(t *testing.T) {
	now := time.Date(2026, 12, 4, 17, 40, 0, 0, shanghai)
	item := signIn("c", "k", "out-1", true)
	item.SignRole = upstream.SignRoleSignOut
	sender := &fakeSender{}
	signer := &relationSigner{relations: map[string]upstream.SignRelation{}}
	r, err := New(Config{Interval: time.Minute, AutoSign: true, StatePath: filepath.Join(t.TempDir(), "watch.json"), Classes: []Class{{CourseID: "c", ClassID: "k"}}}, &fakeSource{items: []upstream.Activity{item}}, sender, signer)
	if err != nil {
		t.Fatal(err)
	}
	r.now = func() time.Time { return now }
	r.Tick(context.Background())
	if !strings.Contains(sender.sent[1].Body, "关联签到：未读取到上游关联信息") {
		t.Fatalf("unknown pairing was not reported as unknown: %s", sender.sent[1].Body)
	}
	for i := 0; i < 3; i++ {
		now = now.Add(time.Minute)
		r.Tick(context.Background())
	}
	if len(signer.reads) != maxSignRelationAttempts {
		t.Fatalf("pairing reads=%d want %d", len(signer.reads), maxSignRelationAttempts)
	}
}

func TestAnnouncedSignOutIsPolledAtItsPublishTime(t *testing.T) {
	// The main sign-in is read inside the Tuesday timetable window; its
	// announced sign-out publishes after that window has ended, so only the
	// publish time can trigger the next read.
	now := time.Date(2026, 12, 1, 11, 0, 0, 0, shanghai)
	due := time.Date(2026, 12, 1, 12, 30, 0, 0, shanghai)
	main := signIn("c", "k", "main-1", true)
	source, sender := &fakeSource{items: []upstream.Activity{main}}, &fakeSender{}
	signer := &relationSigner{relations: map[string]upstream.SignRelation{"main-1": {Role: upstream.SignRoleSignIn, SignOutPublishAt: &due}}, verified: map[string]bool{}}
	r, err := New(Config{Interval: time.Minute, AutoSign: true, StatePath: filepath.Join(t.TempDir(), "watch.json"), Classes: []Class{{CourseID: "c", ClassID: "k", Schedule: classroomSchedule()}}}, source, sender, signer)
	if err != nil {
		t.Fatal(err)
	}
	r.now = func() time.Time { return now }
	r.Tick(context.Background())
	if e := r.state[key(main)]; !e.SignOutDueAt.Equal(due) || source.calls != 1 {
		t.Fatalf("announced publish time not recorded: %+v calls=%d", e, source.calls)
	}
	if !strings.Contains(sender.sent[0].Body, "签退安排：上游已设置签退，将于 12-01 12:30 发布") {
		t.Fatalf("result did not announce the sign-out: %s", sender.sent[0].Body)
	}
	if wake, ok := r.signOutWake(now); !ok || wake != 90*time.Minute {
		t.Fatalf("wake=%v ok=%t", wake, ok)
	}

	// Before the publish time the class feed stays unread off the timetable.
	now = due.Add(-10 * time.Minute)
	r.Tick(context.Background())
	if source.calls != 1 {
		t.Fatalf("early poll: %d", source.calls)
	}

	// At the publish time the class is read once even off the timetable.
	now = due
	signOut := signIn("c", "k", "out-1", true)
	signOut.SignRole = upstream.SignRoleSignOut
	source.items = []upstream.Activity{main, signOut}
	signer.relations["out-1"] = upstream.SignRelation{Role: upstream.SignRoleSignOut, MainSignInID: "main-1"}
	signer.verified["main-1"] = true
	r.Tick(context.Background())
	if source.calls != 2 || !r.state[key(main)].SignOutDueAt.IsZero() {
		t.Fatalf("due poll: calls=%d due=%v", source.calls, r.state[key(main)].SignOutDueAt)
	}
	if e := r.state[key(signOut)]; e.Status != "signed" || e.Relation == nil || e.Relation.MainSignInID != "main-1" {
		t.Fatalf("sign-out not paired after the due poll: %+v", e)
	}
	success, discovered := 0, 0
	for _, message := range sender.sent {
		switch message.Title {
		case "✅ 学习通自动签退成功":
			success++
		case "🔔 学习通签退发现提醒":
			discovered++
		}
	}
	if success != 1 || discovered != 1 || len(signer.requests) != 2 {
		t.Fatalf("sign-out alerts: success=%d discovered=%d requests=%d", success, discovered, len(signer.requests))
	}
}

func TestAnnouncedSignOutPollsAreBounded(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, shanghai)
	due := now.Add(time.Minute)
	main := signIn("c", "k", "main-1", false)
	source := &fakeSource{items: []upstream.Activity{main}}
	r, err := New(Config{Interval: time.Minute, StatePath: filepath.Join(t.TempDir(), "watch.json"), Classes: []Class{{CourseID: "c", ClassID: "k", Schedule: classroomSchedule()}}}, source, &fakeSender{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.now = func() time.Time { return now }
	r.state[key(main)] = entry{SignOutDueAt: due}
	for i := 0; i < maxSignOutPolls+2; i++ {
		now = now.Add(time.Minute)
		r.Tick(context.Background())
	}
	if e := r.state[key(main)]; !e.SignOutDueAt.IsZero() || e.SignOutPolls != 0 {
		t.Fatalf("due marker survived the bounded polls: %+v", e)
	}
	if source.calls != maxSignOutPolls {
		t.Fatalf("announced sign-out reads=%d want %d", source.calls, maxSignOutPolls)
	}
}

func TestFinishedSignOutStillResolvesItsMainSignIn(t *testing.T) {
	now := time.Date(2026, 12, 4, 20, 16, 0, 0, shanghai)
	ended := now.Add(-2 * time.Hour)
	item := signIn("c", "k", "out-1", false)
	item.SignRole, item.State, item.EndsAt = upstream.SignRoleSignOut, "finished", &ended
	stale := signIn("c", "k", "out-old", false)
	stale.SignRole, stale.State, stale.EndsAt = upstream.SignRoleSignOut, "finished", &[]time.Time{now.Add(-30 * time.Hour)}[0]
	main := signIn("c", "k", "main-1", false)
	main.State, main.EndsAt = "finished", &ended
	source, sender := &fakeSource{items: []upstream.Activity{item, stale, main}}, &fakeSender{}
	signer := &relationSigner{
		relations: map[string]upstream.SignRelation{"out-1": {Role: upstream.SignRoleSignOut, MainSignInID: "main-1"}},
		verified:  map[string]bool{"main-1": true},
	}
	r, err := New(Config{Interval: time.Minute, AutoSign: true, StatePath: filepath.Join(t.TempDir(), "watch.json"), Classes: []Class{{CourseID: "c", ClassID: "k"}}}, source, sender, signer)
	if err != nil {
		t.Fatal(err)
	}
	r.now = func() time.Time { return now }
	r.Tick(context.Background())
	if e := r.state[key(item)]; e.Relation == nil || e.Relation.MainSignInID != "main-1" || e.MainAttendance != "confirmed" {
		t.Fatalf("finished sign-out lost its pairing: %+v", e)
	}
	if e := r.state[key(stale)]; e.Relation != nil || e.RelationAttempts != 0 {
		t.Fatalf("stale sign-out was read: %+v", e)
	}
	if e := r.state[key(main)]; e.Relation != nil || e.RelationAttempts != 0 {
		t.Fatalf("finished main sign-in was read: %+v", e)
	}
	if len(signer.reads) != 1 || signer.reads[0] != "out-1" {
		t.Fatalf("unexpected pairing reads: %v", signer.reads)
	}
}
