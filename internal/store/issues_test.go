package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

// withRun creates a finished run of persona doing story.
func withRun(t *testing.T, s *Store, id, persona, story string) {
	t.Helper()
	if err := s.CreateRun(Run{ID: id, Token: "tok-" + id, Persona: persona, Role: "visitor", Story: story,
		State: RunDone, Started: t0, Chain: id}); err != nil {
		t.Fatal(err)
	}
}

func addBug(t *testing.T, s *Store, b Bug) {
	t.Helper()
	if err := s.AddBug(b); err != nil {
		t.Fatal(err)
	}
}

func onlyIssue(t *testing.T, s *Store) Issue {
	t.Helper()
	is, err := s.Issues()
	if err != nil || len(is) != 1 {
		t.Fatalf("issues %+v %v", is, err)
	}
	return is[0]
}

func TestReportOpensIssue(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "counter wrong", Severity: "high", Created: t0})
	is := onlyIssue(t, s)
	if is.Status != IssueOpen || is.Summary != "counter wrong" || is.Reports != 1 ||
		len(is.Personas) != 1 || is.Personas[0] != "Ada" || !is.LastSeen.Equal(t0) {
		t.Fatalf("issue %+v", is)
	}
	bugs, _ := s.Bugs("r1")
	if bugs[0].IssueID != is.ID {
		t.Fatalf("bug issue %q, want %q", bugs[0].IssueID, is.ID)
	}
}

func TestReportAttaches(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	withRun(t, s, "r2", "Bob", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "x", Severity: "low", Created: t0})
	first := onlyIssue(t, s)
	later := t0.Add(time.Hour)
	addBug(t, s, Bug{ID: "b2", RunID: "r2", Summary: "x again", Severity: "low", Created: later, IssueID: first.ID})
	is := onlyIssue(t, s)
	if is.Reports != 2 || !is.Updated.Equal(later) || !is.LastSeen.Equal(later) || len(is.Personas) != 2 || is.Summary != "x" {
		t.Fatalf("issue %+v", is)
	}
}

func TestReportUnknownIssueOpensNew(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "x", Created: t0})
	addBug(t, s, Bug{ID: "b2", RunID: "r1", Summary: "y", Created: t0, IssueID: "nope"})
	if is, _ := s.Issues(); len(is) != 2 {
		t.Fatalf("issues %+v", is)
	}
}

func TestReportReopensClosed(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "x", Created: t0})
	id := onlyIssue(t, s).ID
	if err := s.SetIssueStatus(id, IssueClosed, "", t0); err != nil {
		t.Fatal(err)
	}
	at := t0.Add(time.Hour)
	addBug(t, s, Bug{ID: "b2", RunID: "r1", Summary: "x", Created: at, IssueID: id})
	if is := onlyIssue(t, s); is.Status != IssueOpen || !is.Reopened.Equal(at) {
		t.Fatalf("issue %+v", is)
	}
	for i, st := range []IssueStatus{IssueNotABug, IssueVerifying} {
		if _, err := s.db.Exec(`UPDATE issues SET status=?`, string(st)); err != nil {
			t.Fatal(err)
		}
		addBug(t, s, Bug{ID: "b3" + string(rune('a'+i)), RunID: "r1", Summary: "x", Created: at, IssueID: id})
		if is := onlyIssue(t, s); is.Status != st {
			t.Fatalf("after attach to %s: %+v", st, is)
		}
	}
}

func TestSetIssueStatusReason(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "x", Created: t0})
	id := onlyIssue(t, s).ID
	if err := s.SetIssueStatus(id, IssueNotABug, "site default", t0); err != nil {
		t.Fatal(err)
	}
	if is, _ := s.Issue(id); is.Reason != "site default" || is.Status != IssueNotABug {
		t.Fatalf("issue %+v", is)
	}
	if err := s.SetIssueStatus(id, IssueConfirmed, "ignored", t0); err != nil {
		t.Fatal(err)
	}
	if is, _ := s.Issue(id); is.Reason != "" {
		t.Fatalf("reason kept: %+v", is)
	}
	if err := s.SetIssueStatus("nope", IssueConfirmed, "", t0); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
}

func TestStuckFindingOpensIssue(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	if _, err := s.db.Exec(`UPDATE runs SET state='running' WHERE id='r1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRunWaiting("r1", "waiting", t0, Wait{Kind: "time", Deadline: t0.Add(time.Hour), At: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveWait("r1", Resolution{Status: WaitStuck, Detail: "late", Ended: t0,
		Finding: &Bug{ID: "f1", RunID: "r1", Summary: "late", Severity: "medium", Created: t0}}); err != nil {
		t.Fatal(err)
	}
	if is := onlyIssue(t, s); is.Summary != "late" {
		t.Fatalf("issue %+v", is)
	}
}

func TestKnownIssuesOrder(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	mk := func(bug string, at time.Time, st IssueStatus) string {
		addBug(t, s, Bug{ID: bug, RunID: "r1", Summary: bug, Created: at})
		bugs, _ := s.Bugs("r1")
		id := ""
		for _, b := range bugs {
			if b.ID == bug {
				id = b.IssueID
			}
		}
		if err := s.SetIssueStatus(id, st, "why", at); err != nil {
			t.Fatal(err)
		}
		return id
	}
	now := t0
	nab := mk("nab", now.Add(-50*24*time.Hour), IssueNotABug)
	opn := mk("open", now.Add(-time.Hour), IssueOpen)
	mk("oldclosed", now.Add(-40*24*time.Hour), IssueClosed)
	cl := mk("newclosed", now.Add(-2*24*time.Hour), IssueClosed)
	got, err := s.KnownIssues(now, 100)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, i := range got {
		ids = append(ids, i.ID)
	}
	if len(ids) != 3 || ids[0] != nab || ids[1] != opn || ids[2] != cl {
		t.Fatalf("order %v, want %v", ids, []string{nab, opn, cl})
	}
	if got[0].Reason != "why" {
		t.Fatalf("reason %+v", got[0])
	}
	got, _ = s.KnownIssues(now, 2)
	if len(got) != 2 || got[0].ID != nab || got[1].ID != opn {
		t.Fatalf("limited %+v", got)
	}
}

func TestBugsBackfill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bp.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE bugs (id TEXT PRIMARY KEY, run_id TEXT NOT NULL, summary TEXT NOT NULL DEFAULT '',
		step TEXT NOT NULL DEFAULT '', evidence TEXT NOT NULL DEFAULT '', severity TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL DEFAULT 0);
		INSERT INTO bugs(id, run_id, summary, created) VALUES('b1', 'r1', 'old bug', 1000)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	is, err := s.Issue("b1")
	if err != nil || is.Status != IssueOpen || is.Summary != "old bug" {
		t.Fatalf("issue %+v %v", is, err)
	}
	bugs, _ := s.Bugs("r1")
	if len(bugs) != 1 || bugs[0].IssueID != "b1" {
		t.Fatalf("bugs %+v", bugs)
	}
}

// verifyRun creates a running fix-check run for issue in chain.
func verifyRun(t *testing.T, s *Store, id, chain, issue string) {
	t.Helper()
	ctx, _ := json.Marshal(RunContext{Kind: "verify", Verify: &ContextVerify{IssueID: issue, Summary: "x"}})
	if err := s.CreateRun(Run{ID: id, Token: "tok-" + id, Persona: "Ada", Role: "visitor", Story: "todos",
		State: RunRunning, Started: t0, Chain: chain, Context: ctx}); err != nil {
		t.Fatal(err)
	}
}

// checking returns an issue whose fix check (queue item q1, chain q1) is under way.
func checking(t *testing.T, s *Store) string {
	t.Helper()
	withRun(t, s, "r0", "Ada", "todos")
	addBug(t, s, Bug{ID: "b0", RunID: "r0", Summary: "x", Created: t0})
	id := onlyIssue(t, s).ID
	ctx, _ := json.Marshal(RunContext{Kind: "verify", Verify: &ContextVerify{IssueID: id, Summary: "x"}})
	ok, err := s.StartCheck(id, Queued{ID: "q1", Chain: "q1", Persona: "Ada", Role: "visitor", Story: "todos",
		Context: ctx, Created: t0}, t0)
	if err != nil || !ok {
		t.Fatalf("start check %v %v", ok, err)
	}
	return id
}

func TestCheckVerdicts(t *testing.T) {
	for _, c := range []struct {
		name   string
		state  RunState
		v      *Verdict
		status IssueStatus
		note   string
		reopen bool
	}{
		{"gone", RunDone, &Verdict{Reached: true, StillThere: false, Note: "ok"}, IssueClosed, "Gone: ok", false},
		{"still", RunDone, &Verdict{Reached: true, StillThere: true, Note: "x"}, IssueOpen, "Still there: x", true},
		{"unreached", RunDone, &Verdict{Reached: false, Note: "y"}, IssueFixed, "Could not check: y", false},
		{"stuck", RunStuck, nil, IssueFixed, "Could not check: the run ended stuck.", false},
		{"failed", RunFailed, nil, IssueFixed, "Could not check: the run ended failed.", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := open(t)
			id := checking(t, s)
			verifyRun(t, s, "v1", "q1", id)
			at := t0.Add(time.Hour)
			if won, err := s.FinishRunChecked("v1", c.state, "out", at, c.v); err != nil || !won {
				t.Fatalf("finish %v %v", won, err)
			}
			is, _ := s.Issue(id)
			if is.Status != c.status || is.CheckNote != c.note || is.CheckChain != "" || is.Reopened.Equal(at) != c.reopen {
				t.Fatalf("issue %+v", is)
			}
		})
	}
}

func TestCheckIgnoresOtherChain(t *testing.T) {
	s := open(t)
	id := checking(t, s)
	verifyRun(t, s, "v1", "q1", id)
	if err := s.SetIssueStatus(id, IssueConfirmed, "", t0); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.StartCheck(id, Queued{ID: "q2", Chain: "q2", Persona: "Ada", Created: t0}, t0); err != nil || !ok {
		t.Fatalf("second check %v %v", ok, err)
	}
	if _, err := s.FinishRunChecked("v1", RunDone, "out", t0, &Verdict{Reached: true}); err != nil {
		t.Fatal(err)
	}
	if is, _ := s.Issue(id); is.Status != IssueVerifying || is.CheckChain != "q2" {
		t.Fatalf("issue %+v", is)
	}
}

func TestCheckIgnoresHandoffRun(t *testing.T) {
	s := open(t)
	id := checking(t, s)
	if err := s.CreateRun(Run{ID: "h1", Token: "tok-h1", Persona: "Bob", State: RunRunning, Started: t0, Chain: "q1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRun("h1", RunFailed, "out", t0); err != nil {
		t.Fatal(err)
	}
	if is, _ := s.Issue(id); is.Status != IssueVerifying {
		t.Fatalf("issue %+v", is)
	}
}

func TestCheckWaitingDoesNotSettle(t *testing.T) {
	s := open(t)
	id := checking(t, s)
	verifyRun(t, s, "v1", "q1", id)
	if _, err := s.FinishRunWaiting("v1", "waiting", t0, Wait{Kind: "time", At: t0.Add(time.Hour), Deadline: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if is, _ := s.Issue(id); is.Status != IssueVerifying {
		t.Fatalf("after waiting %+v", is)
	}
	if _, err := s.ResolveWait("v1", Resolution{Status: WaitStuck, Detail: "late", Ended: t0}); err != nil {
		t.Fatal(err)
	}
	if is, _ := s.Issue(id); is.Status != IssueFixed || is.CheckNote != "Could not check: the run ended stuck." {
		t.Fatalf("after stuck %+v", is)
	}
}

func TestStartCheckOnce(t *testing.T) {
	s := open(t)
	id := checking(t, s)
	if ok, err := s.StartCheck(id, Queued{ID: "q2", Chain: "q2", Created: t0}, t0); err != nil || ok {
		t.Fatalf("second %v %v", ok, err)
	}
	if q, _ := s.Queue(); len(q) != 1 {
		t.Fatalf("queue %+v", q)
	}
}

func TestDeleteQueuedSettles(t *testing.T) {
	s := open(t)
	id := checking(t, s)
	if err := s.DeleteQueued("q1"); err != nil {
		t.Fatal(err)
	}
	if is, _ := s.Issue(id); is.Status != IssueFixed || is.CheckNote != "Could not check: the check was taken off the queue." {
		t.Fatalf("issue %+v", is)
	}
}

func TestNoCheck(t *testing.T) {
	s := open(t)
	withRun(t, s, "r0", "Ada", "todos")
	addBug(t, s, Bug{ID: "b0", RunID: "r0", Summary: "x", Created: t0})
	id := onlyIssue(t, s).ID
	if err := s.NoCheck(id, "Could not check: gone.", t0); err != nil {
		t.Fatal(err)
	}
	if is, _ := s.Issue(id); is.Status != IssueFixed || is.CheckNote != "Could not check: gone." {
		t.Fatalf("issue %+v", is)
	}
}

func TestStatusChangeDropsQueuedCheck(t *testing.T) {
	s := open(t)
	id := checking(t, s)
	if err := s.SetIssueStatus(id, IssueNotABug, "dismissed", t0); err != nil {
		t.Fatal(err)
	}
	if q, _ := s.Queue(); len(q) != 0 {
		t.Fatalf("old check still queued: %+v", q)
	}
	if is, _ := s.Issue(id); is.Status != IssueNotABug || is.CheckNote != "" {
		t.Fatalf("issue %+v", is)
	}
}

func TestFirstFindsCreditsTheEarliestReport(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	withRun(t, s, "r2", "Bob", "signup")
	withRun(t, s, "r3", "Cy", "todos")
	withRun(t, s, "r4", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "old", Created: t0.Add(-48 * time.Hour)})
	old := onlyIssue(t, s)
	addBug(t, s, Bug{ID: "b2", RunID: "r2", Summary: "old again", Created: t0.Add(time.Hour), IssueID: old.ID})
	addBug(t, s, Bug{ID: "b3", RunID: "r3", Summary: "new", Created: t0.Add(2 * time.Hour)})
	addBug(t, s, Bug{ID: "b4", RunID: "r4", Summary: "noise", Created: t0.Add(3 * time.Hour)})
	bugs, _ := s.Bugs("r4")
	if err := s.SetIssueStatus(bugs[0].IssueID, IssueNotABug, "fine", t0.Add(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	finds, err := s.FirstFinds(t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(finds) != 1 || finds[0].RunID != "r3" {
		t.Fatalf("finds %+v, want only r3's: the old issue was found before t0, the noise is not a bug", finds)
	}
}

func reportsByID(t *testing.T, s *Store, issue string) map[string]Report {
	t.Helper()
	rs, err := s.IssueReports(issue)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Report{}
	for _, r := range rs {
		out[r.ID] = r
	}
	return out
}

func TestAttachMarksSameOrDifferent(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "x", Page: "/invoice", Created: t0})
	id := onlyIssue(t, s).ID
	addBug(t, s, Bug{ID: "b2", RunID: "r1", Summary: "x", Created: t0.Add(time.Minute), IssueID: id})
	addBug(t, s, Bug{ID: "b3", RunID: "r1", Summary: "x", Created: t0.Add(2 * time.Minute), IssueID: id, Difference: "on /quote too"})
	rs := reportsByID(t, s, id)
	if rs["b1"].Match != "" || rs["b1"].Page != "/invoice" {
		t.Fatalf("b1 %+v", rs["b1"])
	}
	if rs["b2"].Match != MatchSame || rs["b2"].Difference != "" {
		t.Fatalf("b2 %+v", rs["b2"])
	}
	if rs["b3"].Match != MatchDifferent || rs["b3"].Difference != "on /quote too" {
		t.Fatalf("b3 %+v", rs["b3"])
	}
}

func TestUnknownSameAsIsNoMatch(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "x", Created: t0, IssueID: "nope", Difference: "x"})
	id := onlyIssue(t, s).ID
	if r := reportsByID(t, s, id)["b1"]; r.Match != "" || r.Difference != "" {
		t.Fatalf("report %+v", r)
	}
}

func TestIssueAggregates(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "first-invoice")
	withRun(t, s, "r2", "Bob", "check-invoice")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "vat", Severity: "low", Page: "/invoice", Step: "Add line", Evidence: "no image", Created: t0})
	id := onlyIssue(t, s).ID
	later := t0.Add(time.Hour)
	addBug(t, s, Bug{ID: "b2", RunID: "r2", Summary: "vat", Severity: "high", Evidence: "bug-2.png: x", Created: later, IssueID: id, Difference: "VAT 0%"})
	is := onlyIssue(t, s)
	if is.Main != "b1" || is.Severity != "high" || !is.FirstSeen.Equal(t0) || is.Page != "/invoice" || is.Step != "Add line" ||
		!is.DifferentAt.Equal(later) {
		t.Fatalf("issue %+v", is)
	}
	if len(is.Stories) != 2 || is.Stories[0] != "check-invoice" || is.Stories[1] != "first-invoice" {
		t.Fatalf("stories %v", is.Stories)
	}
	if is.Shot == nil || *is.Shot != (IssueShot{RunID: "r2", Name: "bug-2.png"}) {
		t.Fatalf("shot %+v", is.Shot)
	}
}

func TestIssueShotPrefersMain(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "x", Evidence: "bug-1.png", Created: t0})
	id := onlyIssue(t, s).ID
	addBug(t, s, Bug{ID: "b2", RunID: "r1", Summary: "x", Evidence: "bug-2.png", Created: t0.Add(time.Hour), IssueID: id})
	if is := onlyIssue(t, s); is.Shot == nil || is.Shot.Name != "bug-1.png" {
		t.Fatalf("shot %+v", is.Shot)
	}
	s2 := open(t)
	withRun(t, s2, "r1", "Ada", "todos")
	addBug(t, s2, Bug{ID: "b1", RunID: "r1", Summary: "x", Evidence: "it broke", Created: t0})
	if is := onlyIssue(t, s2); is.Shot != nil || is.Stories == nil {
		t.Fatalf("issue %+v", is)
	}
}

func TestMainBackfill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bp.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE bugs (id TEXT PRIMARY KEY, run_id TEXT NOT NULL, summary TEXT NOT NULL DEFAULT '',
		step TEXT NOT NULL DEFAULT '', evidence TEXT NOT NULL DEFAULT '', severity TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL DEFAULT 0, issue_id TEXT NOT NULL DEFAULT '');
		CREATE TABLE issues (id TEXT PRIMARY KEY, summary TEXT NOT NULL DEFAULT '', status TEXT NOT NULL,
		reason TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL DEFAULT 0, updated INTEGER NOT NULL DEFAULT 0,
		reopened INTEGER NOT NULL DEFAULT 0, check_chain TEXT NOT NULL DEFAULT '', check_note TEXT NOT NULL DEFAULT '');
		INSERT INTO issues(id, summary, status, created, updated) VALUES('i1', 'old', 'open', 1000, 2000);
		INSERT INTO bugs(id, run_id, summary, created, issue_id) VALUES('late', 'r1', 'old again', 2000, 'i1');
		INSERT INTO bugs(id, run_id, summary, created, issue_id) VALUES('early', 'r1', 'old', 1000, 'i1')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	is, err := s.Issue("i1")
	if err != nil || is.Main != "early" {
		t.Fatalf("issue %+v %v", is, err)
	}
	for _, r := range reportsByID(t, s, "i1") {
		if r.Match != "" || r.Page != "" {
			t.Fatalf("report %+v", r)
		}
	}
}

// threeReports opens an issue with reports b1 "A" (t0), b2 "B" (t0+1h) and
// b3 "C" (t0+2h), b1 its main, and returns its id.
func threeReports(t *testing.T, s *Store) string {
	t.Helper()
	withRun(t, s, "r1", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "A", Created: t0})
	id := onlyIssue(t, s).ID
	addBug(t, s, Bug{ID: "b2", RunID: "r1", Summary: "B", Created: t0.Add(time.Hour), IssueID: id, Difference: "on mobile", JourneyID: "j1", JourneyRev: 1, JourneyStep: 2})
	addBug(t, s, Bug{ID: "b3", RunID: "r1", Summary: "C", Created: t0.Add(2 * time.Hour), IssueID: id})
	return id
}

func TestSetMain(t *testing.T) {
	s := open(t)
	id := threeReports(t, s)
	before, _ := s.Issue(id)
	if err := s.SetMain(id, "b2"); err != nil {
		t.Fatal(err)
	}
	is, _ := s.Issue(id)
	if is.Main != "b2" || is.Summary != "B" || !is.Updated.Equal(before.Updated) {
		t.Fatalf("issue %+v", is)
	}
	withRun(t, s, "r2", "Bob", "todos")
	addBug(t, s, Bug{ID: "x1", RunID: "r2", Summary: "other", Created: t0})
	if err := s.SetMain(id, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}
	if err := s.SetMain(id, "x1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other issue's report: %v", err)
	}
}

func TestSplitReport(t *testing.T) {
	s := open(t)
	id := threeReports(t, s)
	at := t0.Add(5 * time.Hour)
	nid, err := s.SplitReport(id, "b2", at)
	if err != nil || nid == "" || nid == id {
		t.Fatalf("split %q %v", nid, err)
	}
	n, _ := s.Issue(nid)
	if n.Status != IssueOpen || !n.Created.Equal(at) || !n.Updated.Equal(at) || n.Main != "b2" || n.Summary != "B" || n.Reports != 1 {
		t.Fatalf("new issue %+v", n)
	}
	if r := reportsByID(t, s, nid)["b2"]; r.Match != "" || r.Difference != "" || r.JourneyID != "j1" {
		t.Fatalf("moved report %+v", r)
	}
	if old, _ := s.Issue(id); old.Reports != 2 || old.Main != "b1" || old.Summary != "A" {
		t.Fatalf("old issue %+v", old)
	}
}

func TestSplitRefusesLastReport(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "A", Created: t0})
	id := onlyIssue(t, s).ID
	if _, err := s.SplitReport(id, "b1", t0); !errors.Is(err, ErrLastReport) {
		t.Fatalf("last report: %v", err)
	}
	if _, err := s.SplitReport(id, "ghost", t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}
	if _, err := s.SplitReport("nope", "b1", t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong issue: %v", err)
	}
}

func TestSplitMainMovesTitle(t *testing.T) {
	s := open(t)
	id := threeReports(t, s)
	if _, err := s.SplitReport(id, "b1", t0.Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if old, _ := s.Issue(id); old.Main != "b2" || old.Summary != "B" {
		t.Fatalf("old issue %+v", old)
	}
}

func TestSplitKeepsOldIssueState(t *testing.T) {
	s := open(t)
	id := threeReports(t, s)
	if _, err := s.db.Exec(`UPDATE issues SET status='verifying', check_chain='c1', reopened=?, updated=? WHERE id=?`,
		ts(t0.Add(3*time.Hour)), ts(t0.Add(4*time.Hour)), id); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Issue(id)
	if _, err := s.SplitReport(id, "b3", t0.Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	old, _ := s.Issue(id)
	if old.Status != IssueVerifying || old.CheckChain != "c1" || !old.Reopened.Equal(before.Reopened) || !old.Updated.Equal(before.Updated) {
		t.Fatalf("old issue %+v", old)
	}
}

// Triage is a first opinion on an issue: kept with it, and asked for again
// only for open issues that have none or got a new report since.
func TestIssueTriage(t *testing.T) {
	s := open(t)
	withRun(t, s, "r1", "Ada", "todos")
	addBug(t, s, Bug{ID: "b1", RunID: "r1", Summary: "x", Created: t0})
	id := onlyIssue(t, s).ID
	if is := onlyIssue(t, s); is.Triage != nil {
		t.Fatalf("triaged before triage: %+v", is.Triage)
	}
	if got, err := s.UntriagedIssues(); err != nil || len(got) != 1 || got[0].ID != id {
		t.Fatalf("untriaged %+v %v", got, err)
	}
	tr := IssueTriage{Verdict: "staging", Confidence: "high", Reason: "the API calls a localhost address", At: t0.Add(time.Minute)}
	if err := s.SetIssueTriage(id, tr); err != nil {
		t.Fatal(err)
	}
	if is := onlyIssue(t, s); is.Triage == nil || *is.Triage != tr {
		t.Fatalf("triage %+v", is.Triage)
	}
	if got, _ := s.UntriagedIssues(); len(got) != 0 {
		t.Fatalf("triaged issue asked again: %+v", got)
	}
	// A new report after the triage asks again.
	addBug(t, s, Bug{ID: "b2", RunID: "r1", Summary: "x", Created: t0.Add(time.Hour), IssueID: id})
	if got, _ := s.UntriagedIssues(); len(got) != 1 {
		t.Fatalf("new report not asked again: %+v", got)
	}
	// Only open issues.
	if err := s.SetIssueStatus(id, IssueNotABug, "no", t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.UntriagedIssues(); len(got) != 0 {
		t.Fatalf("closed issue asked: %+v", got)
	}
	if err := s.SetIssueTriage("nope", tr); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
}
