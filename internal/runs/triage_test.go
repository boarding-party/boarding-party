package runs

import (
	"context"
	"errors"
	"fmt"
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

// The owner's decision wins: an issue changed while it was being judged
// is not confirmed over it.
func TestTriageKeepsTheOwnersDecision(t *testing.T) {
	svc, _ := newSvc(t)
	now := time.Now().UTC()
	withIssue(t, svc, "r1", "b1", "total is wrong", now)
	id := ""
	if is, _ := svc.Store.Issues(); len(is) == 1 {
		id = is[0].ID
	}
	svc.Triage = judgeFunc(func(context.Context, triage.Input) (triage.Verdict, error) {
		if err := svc.Store.SetIssueStatus(id, store.IssueNotABug, "known", now); err != nil {
			t.Fatal(err)
		}
		return triage.Verdict{Verdict: triage.Code, Confidence: triage.High, Reason: "sure"}, nil
	})
	if _, err := svc.TriageNew(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if is, _ := svc.Store.Issue(id); is.Status != store.IssueNotABug {
		t.Fatalf("owner's not-a-bug overwritten: %+v", is)
	}
}

// One issue that keeps failing doesn't hold up the rest; after a few tries
// it is left to the owner. A pass where every issue fails is an outage and
// counts against none.
func TestTriageSkipsAnIssueThatKeepsFailing(t *testing.T) {
	svc, _ := newSvc(t)
	now := time.Now().UTC()
	withIssue(t, svc, "r1", "b1", "poison", now)
	withIssue(t, svc, "r2", "b2", "fine", now.Add(time.Second))
	down := true
	svc.Triage = judgeFunc(func(_ context.Context, in triage.Input) (triage.Verdict, error) {
		if down {
			return triage.Verdict{}, errors.New("api down")
		}
		if in.Issue.Summary == "poison" {
			return triage.Verdict{}, fmt.Errorf("%w: unreadable answer", triage.ErrIssue)
		}
		return triage.Verdict{Verdict: triage.Agent, Confidence: "medium", Reason: "misread"}, nil
	})
	for range 5 { // an outage: nothing is counted
		svc.TriageNew(context.Background(), now.Add(time.Minute))
	}
	down = false
	if n, _ := svc.TriageNew(context.Background(), now.Add(time.Minute)); n != 1 {
		t.Fatalf("the healthy issue waited behind the failing one: judged %d", n)
	}
	for range maxTriageTries {
		svc.TriageNew(context.Background(), now.Add(time.Minute))
	}
	var poison store.Issue
	is, _ := svc.Store.Issues()
	for _, i := range is {
		if i.Summary == "poison" {
			poison = i
		}
	}
	if poison.Triage == nil || poison.Triage.Verdict != triage.Unclear || poison.Status != store.IssueOpen {
		t.Fatalf("poison issue: %+v", poison)
	}
	if left, _ := svc.Store.UntriagedIssues(); len(left) != 0 {
		t.Fatalf("still asked: %+v", left)
	}
}

type judgeFunc func(context.Context, triage.Input) (triage.Verdict, error)

func (f judgeFunc) Classify(ctx context.Context, in triage.Input) (triage.Verdict, error) {
	return f(ctx, in)
}
