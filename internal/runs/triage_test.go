package runs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/store"
	"github.com/boarding-party/boardingparty/internal/triage"
)

type fakeJudge struct {
	seen []triage.Input
	v    map[string]triage.Verdict // by summary
	err  error
}

func (f *fakeJudge) Classify(_ context.Context, in triage.Input) (triage.Verdict, error) {
	f.seen = append(f.seen, in)
	return f.v[in.Issue.Summary], f.err
}

func withIssue(t *testing.T, svc *Service, run, bug, summary string, at time.Time) {
	t.Helper()
	if err := svc.Store.CreateRun(store.Run{ID: run, Token: "t-" + run, Persona: "ann", Role: "buyer", Story: "checkout",
		State: store.RunDone, Outcome: "ended at " + summary, Started: at, Chain: run}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Store.AddBug(store.Bug{ID: bug, RunID: run, Summary: summary, Evidence: "bug-1.png: " + summary, Severity: "high", Created: at}); err != nil {
		t.Fatal(err)
	}
}

func TestTriageJudgesNewIssues(t *testing.T) {
	svc, _ := newSvc(t)
	now := time.Now().UTC()
	withIssue(t, svc, "r1", "b1", "total is wrong", now)
	withIssue(t, svc, "r2", "b2", "api on 127.0.0.1", now)
	withIssue(t, svc, "r3", "b3", "maybe a bug", now)
	j := &fakeJudge{v: map[string]triage.Verdict{
		"total is wrong":   {Verdict: triage.Code, Confidence: triage.High, Reason: "the sum ignores VAT"},
		"api on 127.0.0.1": {Verdict: triage.Staging, Confidence: triage.High, Reason: "local address"},
		"maybe a bug":      {Verdict: triage.Code, Confidence: "medium", Reason: "not sure"},
	}}
	svc.Triage = j
	n, err := svc.TriageNew(context.Background(), now)
	if err != nil || n != 3 {
		t.Fatalf("judged %d %v", n, err)
	}
	if in := j.seen[0]; len(in.Reports) != 1 || in.Outcome == "" || len(in.Sites) != 1 || !strings.Contains(in.Reports[0].Evidence, "bug-1.png") {
		t.Fatalf("input %+v", in)
	}
	is, _ := svc.Store.Issues()
	byName := map[string]store.Issue{}
	for _, i := range is {
		byName[i.Summary] = i
	}
	// A code bug it is sure of is confirmed; the rest stay open, labelled.
	if i := byName["total is wrong"]; i.Status != store.IssueConfirmed || i.Triage == nil || i.Triage.Verdict != triage.Code {
		t.Fatalf("code bug %+v", i)
	}
	for _, s := range []string{"api on 127.0.0.1", "maybe a bug"} {
		if i := byName[s]; i.Status != store.IssueOpen || i.Triage == nil || i.Triage.Reason == "" {
			t.Fatalf("%s: %+v", s, i)
		}
	}
	// Judged once.
	if n, _ := svc.TriageNew(context.Background(), now); n != 0 {
		t.Fatalf("judged again: %d", n)
	}
}

func TestTriageWithoutAKeyStopsQuietly(t *testing.T) {
	svc, _ := newSvc(t)
	withIssue(t, svc, "r1", "b1", "x", time.Now().UTC())
	svc.Triage = &fakeJudge{err: triage.ErrNoKey}
	if n, err := svc.TriageNew(context.Background(), time.Now()); n != 0 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	svc.Triage = &fakeJudge{err: errors.New("api down")}
	if _, err := svc.TriageNew(context.Background(), time.Now()); err == nil {
		t.Fatal("an API failure was swallowed")
	}
	svc.Triage = nil
	if n, err := svc.TriageNew(context.Background(), time.Now()); n != 0 || err != nil {
		t.Fatalf("no judge: %d %v", n, err)
	}
}
