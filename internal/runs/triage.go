package runs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/boarding-party/boardingparty/internal/store"
	"github.com/boarding-party/boardingparty/internal/triage"
)

// Judge gives an issue a first opinion (triage.Claude).
type Judge interface {
	Classify(ctx context.Context, in triage.Input) (triage.Verdict, error)
}

// triageBatch caps the issues one pass judges, so a burst of reports is
// spread over passes.
const triageBatch = 10

// maxShotBytes caps the screenshot sent with an issue.
const maxShotBytes = 4 << 20

// TriageNew judges the open issues with no first opinion, or a report newer
// than theirs, and returns how many it judged. A code bug it is sure of is
// confirmed; every other verdict leaves the issue open, labelled, for the
// owner. Without an API key it judges nothing and says nothing.
func (s *Service) TriageNew(ctx context.Context, now time.Time) (int, error) {
	if s.Triage == nil {
		return 0, nil
	}
	issues, err := s.Store.UntriagedIssues()
	if err != nil {
		return 0, err
	}
	p, err := s.Store.Project()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return 0, err
	}
	n := 0
	for _, is := range issues {
		if n == triageBatch || ctx.Err() != nil {
			break
		}
		in, err := s.triageInput(is, p.Sites)
		if err != nil {
			return n, err
		}
		v, err := s.Triage.Classify(ctx, in)
		if errors.Is(err, triage.ErrNoKey) {
			return n, nil
		}
		if err != nil {
			return n, fmt.Errorf("triage issue %s: %w", is.ID, err)
		}
		if err := s.Store.SetIssueTriage(is.ID, store.IssueTriage{Verdict: v.Verdict, Confidence: v.Confidence, Reason: v.Reason, At: now}); err != nil {
			return n, err
		}
		if v.Verdict == triage.Code && v.Confidence == triage.High && is.Status == store.IssueOpen {
			if err := s.SetIssueStatus(is.ID, store.IssueConfirmed, "", now); err != nil {
				return n, err
			}
		}
		n++
	}
	return n, nil
}

// triageInput gathers what an issue is judged on: its reports, the main
// report's run outcome and console errors, and its screenshot.
func (s *Service) triageInput(is store.Issue, sites []string) (triage.Input, error) {
	in := triage.Input{Issue: is, Sites: sites}
	reports, err := s.Store.IssueReports(is.ID)
	if err != nil {
		return in, err
	}
	in.Reports = reports
	runID := ""
	for _, r := range reports {
		if r.ID == is.Main {
			runID = r.RunID
		}
	}
	if runID == "" && len(reports) > 0 {
		runID = reports[0].RunID
	}
	if runID != "" {
		if r, err := s.Store.RunByID(runID); err == nil {
			in.Outcome = r.Outcome
		}
		if ev, err := s.Store.Console(runID); err == nil {
			for _, e := range ev {
				if e.Level == "error" {
					in.Console = append(in.Console, e.Text)
				}
			}
		}
	}
	if is.Shot != nil && s.Artifacts != nil {
		if f, err := s.Artifacts.Open(is.Shot.RunID, is.Shot.Name); err == nil {
			b, _ := io.ReadAll(io.LimitReader(f, maxShotBytes+1))
			f.Close()
			if len(b) <= maxShotBytes {
				in.Shot = b
			}
		}
	}
	return in, nil
}
