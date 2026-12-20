package sched

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/runs"
	"github.com/boarding-party/boardingparty/internal/store"
)

// wakeLeads queues a lead run for each lead that should look at its work
// now: on its first wake, after its children finish a batch, and once a day.
// A lead never wakes while it or any child is queued or running, while runs
// are gated, or once its own budget is spent.
func (s *Scheduler) wakeLeads(now time.Time) error {
	p, err := s.Store.Project()
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load project: %w", err)
	}
	leads := p.Leads()
	if len(leads) == 0 {
		return nil
	}
	if err := s.Runs.Gate(now); err != nil {
		if errors.Is(err, runs.ErrPaused) || errors.Is(err, runs.ErrOverBudget) {
			return nil
		}
		return fmt.Errorf("gate: %w", err)
	}
	busy, err := s.busyPersonas(false)
	if err != nil {
		return err
	}
	var errs []error
	for _, l := range leads {
		children := p.ChildrenOf(l.Name)
		if busy[l.Name] || anyOf(busy, children) {
			continue
		}
		if err := s.Runs.LeadGate(p, l.Name, now); err != nil {
			if !errors.Is(err, runs.ErrLeadOverBudget) {
				errs = append(errs, fmt.Errorf("lead %s: %w", l.Name, err))
			}
			continue
		}
		var reason string
		var task int64
		if l.IsBuiltinLead() {
			reason, task, err = s.taskWake(l, children, now)
		} else {
			reason, err = s.wakeReason(p, l, children, now)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("lead %s: %w", l.Name, err))
			continue
		}
		if reason == "" {
			continue
		}
		_, role, _ := p.Persona(l.Name)
		ctxJSON, err := json.Marshal(store.RunContext{Kind: "lead", Reason: reason, Task: task})
		if err != nil {
			return err
		}
		if err := s.Store.Enqueue(store.Queued{ID: s.newID(), Persona: l.Name, Role: role.Name, Story: project.LeadStory,
			Context: ctxJSON, Reason: "Lead: " + store.Clip(reason, maxQueueReason), Created: now}); err != nil {
			errs = append(errs, fmt.Errorf("lead %s: queue: %w", l.Name, err))
			continue
		}
		if task != 0 {
			if err := s.Store.BumpLeadTask(task); err != nil {
				errs = append(errs, fmt.Errorf("lead %s: count the task's session: %w", l.Name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// wakeReason says why the lead should wake now, or "" if it should not.
func (s *Scheduler) wakeReason(p project.Project, l project.Persona, children []string, now time.Time) (string, error) {
	last, err := s.Store.LastRun(l.Name, project.LeadStory)
	if errors.Is(err, store.ErrNotFound) {
		return "First wake", nil
	}
	if err != nil {
		return "", err
	}
	if news, err := s.childNews(children, last.Started); err != nil {
		return "", err
	} else if news {
		return "Children finished", nil
	}
	h, m := l.Lead.Wake()
	loc := p.Location()
	y, mo, d := now.In(loc).Date()
	slot := time.Date(y, mo, d, h, m, 0, 0, loc)
	if !now.Before(slot) && last.Started.Before(slot) {
		return "Daily wake", nil
	}
	return "", nil
}

// childNews reports whether a run of any of children, other than a replay,
// finished after since. A replay is not news a lead plans from, and waking
// one costs a model run.
func (s *Scheduler) childNews(children []string, since time.Time) (bool, error) {
	if len(children) == 0 {
		return false, nil
	}
	rs, err := s.Store.RunsSince(since)
	if err != nil {
		return false, err
	}
	kids := map[string]bool{}
	for _, c := range children {
		kids[c] = true
	}
	for _, r := range rs {
		if kids[r.Persona] && r.Kind != store.RunReplay && r.State.Final() && r.Finished.After(since) {
			return true, nil
		}
	}
	return false, nil
}

// MaxTaskSessions caps the lead runs one task gets, so a task can't keep
// the lead waking for ever.
const MaxTaskSessions = 6

// maxQueueReason bounds the queue's reason line; a task's text can be long.
const maxQueueReason = 200

// taskWake says why the built-in lead should wake now and for which task,
// or "" if it should not. It wakes only for the owner's oldest open task:
// once to start it, then each time runs of its children finish, at most
// MaxTaskSessions times. A task whose lead left with nothing in flight and
// no report is closed here, so the next task can start. The caller has
// checked that the lead and its children are idle.
func (s *Scheduler) taskWake(l project.Persona, children []string, now time.Time) (string, int64, error) {
	t, err := s.Store.OpenLeadTask()
	if errors.Is(err, store.ErrNotFound) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	if t.Sessions == 0 {
		return "Task from the owner: " + t.Text, t.ID, nil
	}
	last, err := s.Store.LastRun(l.Name, project.LeadStory)
	if errors.Is(err, store.ErrNotFound) {
		return "Task from the owner: " + t.Text, t.ID, nil
	}
	if err != nil {
		return "", 0, err
	}
	news, err := s.childNews(children, last.Started)
	if err != nil {
		return "", 0, err
	}
	state, summary := "", ""
	switch {
	case news && t.Sessions < MaxTaskSessions:
		return "Runs for the owner's task finished. The task: " + t.Text, t.ID, nil
	case news:
		state, summary = store.TaskStopped, fmt.Sprintf("Stopped after %d lead sessions. What its runs found is on the Runs and Bugs pages.", t.Sessions)
	case last.State == store.RunDone:
		state, summary = store.TaskDone, last.Outcome
	default:
		state, summary = store.TaskStopped, "The lead's run did not finish: "+last.Outcome
	}
	if err := s.Store.CloseLeadTask(t.ID, state, store.Clip(summary, 2000), now); err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", 0, err
	}
	// The next task, if any, starts on the next tick.
	s.Poke()
	return "", 0, nil
}

func anyOf(set map[string]bool, names []string) bool {
	for _, n := range names {
		if set[n] {
			return true
		}
	}
	return false
}
