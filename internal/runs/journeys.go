package runs

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/store"
)

// tokenLike matches a run token: 64 hex characters, as every director URL
// a run is given carries one.
var tokenLike = regexp.MustCompile(`[0-9a-fA-F]{64}`)

// Limits on what an AI run may save as a journey.
const (
	MaxJourneyCode   = 256 << 10
	MaxJourneyReason = 2000
)

// ReplayResult is what bp-replay prints for one replay of a journey: the
// same shape for an AI run's self-replay and a replay run's report.
type ReplayResult struct {
	Status     string         `json:"status"` // passed | failed | waiting
	Step       int            `json:"step,omitempty"`
	StepName   string         `json:"stepName,omitempty"`
	Error      string         `json:"error,omitempty"`
	Seed       int64          `json:"seed,omitempty"`
	Inputs     map[string]any `json:"inputs,omitempty"`
	DurationMs int            `json:"durationMs,omitempty"`
	// Wait is the journey's bp.waitFor that stopped it (status waiting).
	Wait *ReplayWait `json:"wait,omitempty"`
}

// ReplayWait is the n-th bp.waitFor of a journey (from 1) and what it waits
// for, in finish_run's until shape.
type ReplayWait struct {
	N     int             `json:"n"`
	Until json.RawMessage `json:"until"`
}

// SaveJourney is a revision an AI run asks to store, with the self-replay
// that proves it.
type SaveJourney struct {
	Code       string
	Reason     string
	Kind       store.RevisionKind
	BugID      string // bug revisions: the bug this run reported
	BugStep    int    // bug revisions: the step that fails while the bug is there
	SelfReplay ReplayResult
}

// ErrUnproven means the self-replay does not prove the revision: a full
// revision must pass, a bug revision must fail exactly at its bug step.
var ErrUnproven = errors.New("the self-replay does not prove this revision")

// ErrNoJourneyDecision means a run tried to finish without saving a journey
// revision or saying why it did not.
var ErrNoJourneyDecision = errors.New("before finish_run, call save_journey with a proven revision, or journey_decision with confirmed or not recorded and a reason")

// Journey decision kinds an AI run may make without a revision.
const (
	DecisionConfirmed   = "confirmed"
	DecisionNotRecorded = "not recorded"
)

// SaveJourney stores a proven revision of the run's persona and story
// journey with its decision. Nothing is stored when it is refused.
func (s *Service) SaveJourney(token string, in SaveJourney) (store.Revision, error) {
	r, err := s.Active(token)
	if err != nil {
		return store.Revision{}, err
	}
	if err := s.noAPIChecks(r.ID); err != nil {
		return store.Revision{}, err
	}
	if err := checkText(in.Code, in.Reason); err != nil {
		return store.Revision{}, err
	}
	if err := checkJourneyCode(in.Code); err != nil {
		return store.Revision{}, err
	}
	kind := "recorded"
	switch in.Kind {
	case store.RevisionFull:
		if !provesFull(in.SelfReplay) {
			return store.Revision{}, fmt.Errorf("%w: a full revision's self-replay must pass, it %s", ErrUnproven, describe(in.SelfReplay))
		}
	case store.RevisionBug:
		kind = "bug revision recorded"
		if in.BugStep < 1 {
			return store.Revision{}, errors.New("a bug revision needs bug_step, the step that fails while the bug is there")
		}
		b, err := s.Store.Report(in.BugID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && b.RunID != r.ID) {
			return store.Revision{}, fmt.Errorf("bug_id %q is not a bug this run reported", in.BugID)
		}
		if err != nil {
			return store.Revision{}, err
		}
		if in.SelfReplay.Status != "failed" || in.SelfReplay.Step != in.BugStep {
			return store.Revision{}, fmt.Errorf("%w: a bug revision's self-replay must fail at step %d, it %s", ErrUnproven, in.BugStep, describe(in.SelfReplay))
		}
	default:
		return store.Revision{}, fmt.Errorf("kind must be full or bug, got %q", in.Kind)
	}
	now := time.Now().UTC()
	_, rev, err := s.Store.AddRevision(r.Persona, r.Story,
		store.Revision{Kind: in.Kind, Code: in.Code, Reason: in.Reason, RunID: r.ID, BugID: in.BugID, BugStep: in.BugStep, Created: now},
		store.Decision{RunID: r.ID, Kind: kind, Reason: in.Reason, Actor: store.ActorModel, Created: now, Explored: true})
	return rev, err
}

// JourneyDecision records that the run saved no revision, and why: its
// journey already does what the run did (confirmed), or no passing journey
// could be made (not recorded).
func (s *Service) JourneyDecision(token, kind, reason string) error {
	r, err := s.Active(token)
	if err != nil {
		return err
	}
	if err := checkText("", reason); err != nil {
		return err
	}
	now := time.Now().UTC()
	var j store.Journey
	switch kind {
	case DecisionConfirmed:
		j, err = s.Store.JourneyFor(r.Persona, r.Story)
		if errors.Is(err, store.ErrNotFound) || (err == nil && j.LiveRev == 0) {
			return errors.New("there is no live journey to confirm; save one with save_journey or say not recorded")
		}
	case DecisionNotRecorded:
		j, err = s.Store.EnsureJourney(r.Persona, r.Story, now)
	default:
		return fmt.Errorf("kind must be %q or %q, got %q", DecisionConfirmed, DecisionNotRecorded, kind)
	}
	if err != nil {
		return err
	}
	return s.Store.AddDecision(store.Decision{JourneyID: j.ID, RunID: r.ID, Kind: kind, Reason: reason,
		Actor: store.ActorModel, RevBefore: j.LiveRev, RevAfter: j.LiveRev, Created: now, Explored: true})
}

// Copilot decision kinds: why a replay failed and what was done about it.
const (
	DecideBug         = "bug"
	DecideSiteChanged = "site changed"
	DecideWeakness    = "journey weakness"
	DecideFlaky       = "flaky"
	DecideRefused     = "input refused correctly"
)

// Limits on a copilot decision's evidence.
const (
	MaxEvidence     = 10
	MaxEvidenceText = 500
)

// Decide is a copilot's answer about a failed replay. Every kind but bug
// carries a new journey revision proven by its self-replay.
type Decide struct {
	Kind, Reason, WhyNotBug, BugID string
	Evidence                       []string
	Code                           string
	SelfReplay                     ReplayResult
}

// IsCopilot reports whether r is a copilot run: an AI run deciding about a
// failed replay.
func IsCopilot(r store.Run) bool {
	var c store.RunContext
	return json.Unmarshal(r.Context, &c) == nil && c.Kind == "replay_failed" && c.Replay != nil
}

// DecideJourney records a copilot's decision about the replay its run was
// called for, and ends the repair. Outside a copilot run only journey
// weakness is allowed, as a fresh AI run's sturdier revision. Nothing is
// stored when it is refused.
func (s *Service) DecideJourney(token string, in Decide) (store.Decision, error) {
	r, err := s.Active(token)
	if err != nil {
		return store.Decision{}, err
	}
	var c store.RunContext
	_ = json.Unmarshal(r.Context, &c)
	copilot := c.Kind == "replay_failed" && c.Replay != nil
	switch {
	case r.Story == project.LeadStory:
		return store.Decision{}, errors.New("a lead records no journeys; its personas do")
	case c.Verify != nil:
		return store.Decision{}, errors.New("a fix check records no journey")
	}
	switch in.Kind {
	case DecideBug, DecideSiteChanged, DecideFlaky, DecideRefused:
		if !copilot {
			return store.Decision{}, fmt.Errorf("kind %q is only for a copilot run; outside one, use %q", in.Kind, DecideWeakness)
		}
	case DecideWeakness:
	default:
		return store.Decision{}, fmt.Errorf("kind must be one of %q, %q, %q, %q or %q, got %q",
			DecideBug, DecideSiteChanged, DecideWeakness, DecideFlaky, DecideRefused, in.Kind)
	}
	if err := checkText(in.Code, in.Reason); err != nil {
		return store.Decision{}, err
	}
	if len(in.Evidence) > MaxEvidence {
		return store.Decision{}, fmt.Errorf("evidence has over %d items", MaxEvidence)
	}
	for _, e := range in.Evidence {
		if len(e) > MaxEvidenceText {
			return store.Decision{}, fmt.Errorf("an evidence item is over %d characters", MaxEvidenceText)
		}
	}
	reason := in.Reason
	if in.Kind == DecideSiteChanged {
		if strings.TrimSpace(in.WhyNotBug) == "" {
			return store.Decision{}, errors.New("site changed needs why_not_bug: why the change is right and not a bug")
		}
		reason += "\n\nWhy this is not a bug: " + strings.TrimSpace(in.WhyNotBug)
		if len(reason) > 2*MaxJourneyReason {
			return store.Decision{}, fmt.Errorf("reason and why_not_bug are over %d characters", 2*MaxJourneyReason)
		}
	}
	var j store.Journey
	if copilot {
		j, err = s.Store.Journey(c.Replay.JourneyID)
	} else {
		j, err = s.Store.JourneyFor(r.Persona, r.Story)
		if err == nil && j.LiveRev == 0 {
			err = store.ErrNotFound
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return store.Decision{}, errors.New("there is no live journey to decide about")
	}
	if err != nil {
		return store.Decision{}, err
	}
	now := time.Now().UTC()
	d := store.Decision{JourneyID: j.ID, RunID: r.ID, Kind: in.Kind, Reason: reason, Actor: store.ActorModel, Evidence: in.Evidence,
		Created: now, Explored: !copilot, Resolves: copilot}
	if in.Kind == DecideBug {
		b, err := s.Store.Report(in.BugID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && b.RunID != r.ID) {
			return store.Decision{}, fmt.Errorf("bug_id %q is not a bug this run reported; report it with report_bug first", in.BugID)
		}
		if err != nil {
			return store.Decision{}, err
		}
		d.BlockStep, d.BlockBug = c.Replay.Step, b.ID
		d.RevBefore, d.RevAfter = j.LiveRev, j.LiveRev
		if err := s.Store.AddDecision(d); err != nil {
			return store.Decision{}, err
		}
		return d, nil
	}
	if err := s.noAPIChecks(r.ID); err != nil {
		return store.Decision{}, err
	}
	if err := checkJourneyCode(in.Code); err != nil {
		return store.Decision{}, err
	}
	if !provesFull(in.SelfReplay) {
		return store.Decision{}, fmt.Errorf("%w: the new revision's self-replay must pass, it %s", ErrUnproven, describe(in.SelfReplay))
	}
	if copilot && in.SelfReplay.Status == "waiting" && in.SelfReplay.Step < c.Replay.Step {
		return store.Decision{}, fmt.Errorf("%w: the self-replay stops at a wait after step %d, before step %d where the replay failed, so it cannot prove this fix; when unsure, report the bug and decide bug",
			ErrUnproven, in.SelfReplay.Step, c.Replay.Step)
	}
	_, _, err = s.Store.AddRevision(j.Persona, j.Story,
		store.Revision{Kind: store.RevisionFull, Code: in.Code, Reason: reason, RunID: r.ID, Created: now}, d)
	if err != nil {
		return store.Decision{}, err
	}
	ds, err := s.Store.Decisions(j.ID)
	if err != nil || len(ds) == 0 {
		return d, err
	}
	return ds[0], nil
}

// noAPIChecks refuses a journey revision from a run that checked an API. A
// replay has no model and no director tools, so it can't repeat the check:
// the journey would pass without checking.
func (s *Service) noAPIChecks(runID string) error {
	checks, err := s.APIChecks(runID)
	if err != nil {
		return err
	}
	if len(checks) > 0 {
		return errors.New("this run checked an API with api_get, which a replay can't repeat: save no journey code, and call journey_decision with kind " + DecisionNotRecorded + " and that reason")
	}
	return nil
}

// checkJourneyCode refuses empty code and code holding what looks like a
// run token.
func checkJourneyCode(code string) error {
	if strings.TrimSpace(code) == "" {
		return errors.New("code is required")
	}
	if tokenLike.MatchString(code) {
		return errors.New("the journey holds what looks like a run token or server URL; journeys replay unattended, so they never carry one")
	}
	return nil
}

// provesFull reports whether a self-replay proves a full revision: it
// passed, or reached its first wait (self mode stops there).
func provesFull(res ReplayResult) bool {
	return res.Status == "passed" || (res.Status == "waiting" && res.Wait != nil)
}

// CheckJourneyDecided is ErrNoJourneyDecision until run r has saved a
// revision or made a journey decision. A copilot whose journey was deleted
// meanwhile has nothing to decide.
func (s *Service) CheckJourneyDecided(r store.Run) error {
	ok, err := s.Store.RunDecided(r.ID)
	if err != nil || ok {
		return err
	}
	var c store.RunContext
	if json.Unmarshal(r.Context, &c) == nil && c.Kind == "replay_failed" && c.Replay != nil {
		if _, err := s.Store.Journey(c.Replay.JourneyID); errors.Is(err, store.ErrNotFound) {
			return nil
		}
	}
	return ErrNoJourneyDecision
}

// PauseJourney stops a journey's replays until it is resumed; nothing else
// runs for its persona and story either. A copilot run already under way
// still lands its decision; the journey stays paused.
func (s *Service) PauseJourney(id, actor string) error {
	return s.Store.SetJourneyState(id, store.JourneyPaused, store.Decision{Kind: "paused",
		Reason: "Paused by " + actor, Actor: actor, Created: time.Now().UTC()})
}

// ResumeJourney makes a journey live again.
func (s *Service) ResumeJourney(id, actor string) error {
	return s.Store.SetJourneyState(id, store.JourneyLive, store.Decision{Kind: "resumed",
		Reason: "Resumed by " + actor, Actor: actor, Created: time.Now().UTC()})
}

// RollbackJourney makes the code of full revision n live again, as a new
// revision.
func (s *Service) RollbackJourney(id string, n int, actor string) (store.Revision, error) {
	if n < 1 {
		return store.Revision{}, fmt.Errorf("%w: revision must be 1 or more", ErrInvalid)
	}
	_, rev, err := s.Store.Rollback(id, n, store.Decision{Kind: "rolled back",
		Reason: fmt.Sprintf("Rolled back to revision %d by %s", n, actor), Actor: actor, Created: time.Now().UTC()})
	if errors.Is(err, store.ErrBugRevision) {
		return store.Revision{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return rev, err
}

// DeleteJourney deletes a journey and its revisions; its decisions stay.
func (s *Service) DeleteJourney(id, actor string) error {
	return s.Store.DeleteJourney(id, store.Decision{Kind: "deleted",
		Reason: "Deleted by " + actor, Actor: actor, Created: time.Now().UTC()})
}

func checkText(code, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("reason is required")
	}
	if len(reason) > MaxJourneyReason {
		return fmt.Errorf("reason is over %d characters", MaxJourneyReason)
	}
	if len(code) > MaxJourneyCode {
		return fmt.Errorf("code is over %d bytes", MaxJourneyCode)
	}
	return nil
}

func describe(res ReplayResult) string {
	switch res.Status {
	case "passed":
		return "passed"
	case "waiting":
		return fmt.Sprintf("stopped at a wait after step %d", res.Step)
	case "failed":
		return fmt.Sprintf("failed at step %d", res.Step)
	case "":
		return "was not given"
	}
	return fmt.Sprintf("has status %q", res.Status)
}
