package runs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/store"
)

// reportOn stores a bug on page from a finished run of ann doing checkout.
func reportOn(t *testing.T, svc *Service, run, page, summary, issue string, when time.Time) string {
	t.Helper()
	if err := svc.Store.CreateRun(store.Run{ID: run, Token: "tok-" + run, Persona: "ann", Role: "buyer", Story: "checkout",
		State: store.RunDone, Started: when, Chain: run}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Store.AddBug(store.Bug{ID: "b-" + run, RunID: run, Summary: summary, Step: "s", Page: page,
		Created: when, IssueID: issue, Difference: map[bool]string{true: "another page"}[issue != ""]}); err != nil {
		t.Fatal(err)
	}
	bugs, _ := svc.Store.Bugs(run)
	return bugs[0].IssueID
}

// startNext starts the only queued item and returns its run.
func startNext(t *testing.T, svc *Service) store.Run {
	t.Helper()
	q, _ := svc.Store.Queue()
	if len(q) != 1 {
		t.Fatalf("queue %+v", q)
	}
	r, err := svc.StartQueued(context.Background(), q[0])
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func finishGone(t *testing.T, svc *Service, r store.Run, note string) {
	t.Helper()
	if err := svc.FinishChecked(context.Background(), r.Token, store.RunDone, "checked", &store.Verdict{Reached: true, Note: note}); err != nil {
		t.Fatal(err)
	}
}

func TestFixCheckCoversEveryPage(t *testing.T) {
	svc, _ := newSvc(t)
	id := reportOn(t, svc, "r1", "/martyns-law", "pa system in lower case", "", at)
	reportOn(t, svc, "r2", "/privacy-policy", "uk and crm in lower case", id, at.Add(time.Hour))
	if err := svc.SetIssueStatus(id, store.IssueFixed, "", at); err != nil {
		t.Fatal(err)
	}
	r := startNext(t, svc)
	if c := ctxOf(t, r.Context); c.Verify.Summary != "uk and crm in lower case" {
		t.Fatalf("first check %+v", c.Verify)
	}
	finishGone(t, svc, r, "UK and CRM in capitals")
	if is := issueNow(t, svc, id); is.Status != store.IssueVerifying {
		t.Fatalf("closed after one of two pages: %+v", is)
	}
	r2 := startNext(t, svc)
	if c := ctxOf(t, r2.Context); c.Verify.Summary != "pa system in lower case" || c.Verify.IssueID != id {
		t.Fatalf("second check %+v", c.Verify)
	}
	finishGone(t, svc, r2, "PA system in capitals")
	is := issueNow(t, svc, id)
	if is.Status != store.IssueClosed || !strings.Contains(is.CheckNote, "PA system in capitals") || !strings.Contains(is.CheckNote, "2 places") {
		t.Fatalf("issue %+v", is)
	}
}

func TestFixCheckSecondPageStillThere(t *testing.T) {
	svc, _ := newSvc(t)
	id := reportOn(t, svc, "r1", "/martyns-law", "pa system in lower case", "", at)
	reportOn(t, svc, "r2", "/privacy-policy", "uk and crm in lower case", id, at.Add(time.Hour))
	if err := svc.SetIssueStatus(id, store.IssueFixed, "", at); err != nil {
		t.Fatal(err)
	}
	finishGone(t, svc, startNext(t, svc), "UK and CRM in capitals")
	r2 := startNext(t, svc)
	still := true
	if err := svc.FinishChecked(context.Background(), r2.Token, store.RunDone, "checked",
		&store.Verdict{Reached: true, StillThere: still, Note: "still says pa system"}); err != nil {
		t.Fatal(err)
	}
	if is := issueNow(t, svc, id); is.Status != store.IssueOpen || !strings.Contains(is.CheckNote, "still says pa system") {
		t.Fatalf("issue %+v", is)
	}
}

func TestFixCheckSamePageChecksOnce(t *testing.T) {
	svc, _ := newSvc(t)
	id := reportOn(t, svc, "r1", "/pricing", "total wrong", "", at)
	reportOn(t, svc, "r2", "/pricing", "total wrong again", id, at.Add(time.Hour))
	if err := svc.SetIssueStatus(id, store.IssueFixed, "", at); err != nil {
		t.Fatal(err)
	}
	finishGone(t, svc, startNext(t, svc), "total right")
	if is := issueNow(t, svc, id); is.Status != store.IssueClosed || is.CheckNote != "Gone: total right" {
		t.Fatalf("issue %+v", is)
	}
}

func TestReplayPassIsConfirmedByAIRun(t *testing.T) {
	svc, _ := newSvc(t)
	id, _, _ := linked(t, svc)
	r := fixCheck(t, svc, id)
	if err := svc.FinishReplay(r.Token, ReplayResult{Status: "passed", Seed: r.Seed}, at); err != nil {
		t.Fatal(err)
	}
	if is := issueNow(t, svc, id); is.Status != store.IssueVerifying {
		t.Fatalf("a passing replay closed the issue: %+v", is)
	}
	q, _ := svc.Store.Queue()
	if len(q) != 1 || q[0].Kind == store.RunReplay {
		t.Fatalf("queue %+v", q)
	}
	if c := ctxOf(t, q[0].Context); !strings.Contains(c.Verify.ReplayNote, "got past step 3") || c.Verify.JourneyStep != 0 {
		t.Fatalf("context %+v", c.Verify)
	}
}
