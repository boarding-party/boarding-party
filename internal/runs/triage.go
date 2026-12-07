package runs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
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

// maxTriageTries is how often an issue may fail to be judged before it is
// left to the owner as unclear.
const maxTriageTries = 3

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
	type failure struct {
		id  string
		err error
	}
	var failed []failure
	for _, is := range issues {
		if n+len(failed) == triageBatch || ctx.Err() != nil {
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
		if errors.Is(err, triage.ErrIssue) {
			// One issue that can't be judged must not hold up the rest.
			failed = append(failed, failure{is.ID, err})
			continue
		}
		if err != nil {
			// The API is down or refusing the key: stop, and try them all
			// again next pass, counting none.
			return n, fmt.Errorf("triage: %w", err)
		}
		if err := s.Store.SetIssueTriage(is.ID, store.IssueTriage{Verdict: v.Verdict, Confidence: v.Confidence, Reason: v.Reason, At: now}); err != nil {
			return n, err
		}
		s.forgetTries(is.ID)
		if v.Verdict == triage.Code && v.Confidence == triage.High {
			// Only if still open: the owner may have decided meanwhile.
			if _, err := s.Store.ConfirmOpenIssue(is.ID, now); err != nil {
				return n, err
			}
		}
		n++
	}
	if len(failed) == 0 {
		return n, nil
	}
	var errs []error
	for _, f := range failed {
		errs = append(errs, fmt.Errorf("issue %s: %w", f.id, f.err))
		if s.countTry(f.id) < maxTriageTries {
			continue
		}
		if err := s.Store.SetIssueTriage(f.id, store.IssueTriage{Verdict: triage.Unclear, Confidence: "low",
			Reason: "It could not be judged automatically, so it needs a look.", At: now}); err != nil {
			return n, err
		}
		s.forgetTries(f.id)
	}
	return n, fmt.Errorf("triage: %w", errors.Join(errs...))
}

func (s *Service) countTry(id string) int {
	s.triageMu.Lock()
	defer s.triageMu.Unlock()
	if s.triageTries == nil {
		s.triageTries = map[string]int{}
	}
	s.triageTries[id]++
	return s.triageTries[id]
}

func (s *Service) forgetTries(id string) {
	s.triageMu.Lock()
	defer s.triageMu.Unlock()
	delete(s.triageTries, id)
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
			// Only a real image goes to the model.
			if _, _, err := image.DecodeConfig(bytes.NewReader(b)); len(b) <= maxShotBytes && err == nil {
				in.Shot = b
			}
		}
	}
	return in, nil
}
