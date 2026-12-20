package sched

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/store"
)

const plainYAML = `name: p
sites: ["https://x.test"]
timezone: Europe/London
roles:
  - name: owner
    personas: [{name: Tom}]
    stories: [{name: invoice, goal: make an invoice}]
`

func (f *fix) wake() {
	f.t.Helper()
	if err := f.s.wakeLeads(f.clk.Now()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fix) task(text string) store.LeadTask {
	f.t.Helper()
	tk, err := f.st.AddLeadTask(text, "", f.clk.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	return tk
}

func (f *fix) taskNow(id int64) store.LeadTask {
	f.t.Helper()
	tk, err := f.st.LeadTask(id)
	if err != nil {
		f.t.Fatal(err)
	}
	return tk
}

// startQueuedLead turns the queued lead run into a finished one.
func (f *fix) finishQueuedLead(id string, state store.RunState, outcome string) {
	f.t.Helper()
	q, ok := f.leadRuns()[project.BuiltinLead]
	if !ok {
		f.t.Fatal("no lead run queued")
	}
	if err := f.st.DeleteQueued(q.ID); err != nil {
		f.t.Fatal(err)
	}
	at := f.clk.Now()
	if err := f.st.CreateRun(store.Run{ID: id, Token: "tok-" + id, Persona: q.Persona, Role: q.Role, Story: q.Story,
		State: store.RunRunning, Started: at, Chain: id, Context: q.Context}); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.st.FinishRun(id, state, outcome, at.Add(time.Minute)); err != nil {
		f.t.Fatal(err)
	}
	f.clk.Add(2 * time.Minute)
}

// The built-in lead spends nothing until the owner gives it a task.
func TestBuiltinLeadSleepsWithoutATask(t *testing.T) {
	f := newSchedFix(t, plainYAML)
	for _, d := range []time.Duration{0, time.Hour, 30 * time.Hour} {
		f.clk.Add(d)
		f.wake()
		if lr := f.leadRuns(); len(lr) != 0 {
			t.Fatalf("woke with no task: %+v", lr)
		}
	}
}

func TestTaskWakesTheBuiltinLeadOnce(t *testing.T) {
	f := newSchedFix(t, plainYAML)
	tk := f.task("check the new tax checker")
	f.wake()
	q, ok := f.leadRuns()[project.BuiltinLead]
	if !ok || !strings.Contains(q.Reason, "check the new tax checker") {
		t.Fatalf("not woken for the task: %+v", f.leadRuns())
	}
	var rc store.RunContext
	if err := json.Unmarshal(q.Context, &rc); err != nil || rc.Kind != "lead" || rc.Task != tk.ID {
		t.Fatalf("context %+v %v", rc, err)
	}
	if got := f.taskNow(tk.ID); got.Sessions != 1 || got.State != store.TaskOpen {
		t.Fatalf("task %+v", got)
	}
	// Still queued: no second run.
	f.wake()
	if n := len(f.queue()); n != 1 {
		t.Fatalf("%d queued", n)
	}
}

// After the lead's first run, the task wakes it again only when its
// children's runs finish.
func TestTaskFollowsItsChildrensRuns(t *testing.T) {
	f := newSchedFix(t, plainYAML)
	tk := f.task("try sign-up on a phone")
	f.wake()
	if err := f.st.AddChild(store.Child{Name: "Ana", Lead: project.BuiltinLead, Persona: project.Persona{Name: "Ana"},
		Stories: []project.Story{{Name: "pay", Goal: "pay"}}, Created: f.clk.Now()}); err != nil {
		t.Fatal(err)
	}
	f.finishQueuedLead("l1", store.RunDone, "made Ana and queued her run")
	f.running("c1", "Ana", "Ana", "pay", "c1")
	f.wake()
	if lr := f.leadRuns(); len(lr) != 0 {
		t.Fatalf("woke while its child runs: %+v", lr)
	}
	if got := f.taskNow(tk.ID); got.State != store.TaskOpen {
		t.Fatalf("closed while its child runs: %+v", got)
	}
	if _, err := f.st.FinishRun("c1", store.RunDone, "paid", f.clk.Now()); err != nil {
		t.Fatal(err)
	}
	f.clk.Add(time.Minute)
	f.wake()
	q, ok := f.leadRuns()[project.BuiltinLead]
	if !ok || !strings.Contains(q.Reason, "finished") {
		t.Fatalf("not woken by its child's run: %+v", f.leadRuns())
	}
	if got := f.taskNow(tk.ID); got.Sessions != 2 {
		t.Fatalf("sessions %d", got.Sessions)
	}
}

// A lead that leaves with nothing in flight and no report ends the task
// with what it said, and the next task starts.
func TestTaskClosesWhenTheLeadLeaves(t *testing.T) {
	f := newSchedFix(t, plainYAML)
	a, b := f.task("first"), f.task("second")
	f.wake()
	f.finishQueuedLead("l1", store.RunDone, "nothing new is worth testing")
	f.wake()
	if got := f.taskNow(a.ID); got.State != store.TaskDone || got.Summary != "nothing new is worth testing" || got.Finished.IsZero() {
		t.Fatalf("first %+v", got)
	}
	f.wake()
	q, ok := f.leadRuns()[project.BuiltinLead]
	if !ok || !strings.Contains(q.Reason, "second") {
		t.Fatalf("second task not started: %+v", f.leadRuns())
	}
	var rc store.RunContext
	if json.Unmarshal(q.Context, &rc); rc.Task != b.ID {
		t.Fatalf("context %+v", rc)
	}
}

func TestTaskStopsWhenTheLeadsRunFails(t *testing.T) {
	f := newSchedFix(t, plainYAML)
	tk := f.task("first")
	f.wake()
	f.finishQueuedLead("l1", store.RunFailed, "the agent key was refused")
	f.wake()
	if got := f.taskNow(tk.ID); got.State != store.TaskStopped || !strings.Contains(got.Summary, "agent key") {
		t.Fatalf("task %+v", got)
	}
}

func TestTaskHasAtMostSoManySessions(t *testing.T) {
	f := newSchedFix(t, plainYAML)
	tk := f.task("keep going")
	if err := f.st.AddChild(store.Child{Name: "Ana", Lead: project.BuiltinLead, Persona: project.Persona{Name: "Ana"},
		Stories: []project.Story{{Name: "pay", Goal: "pay"}}, Created: f.clk.Now()}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= MaxTaskSessions; i++ {
		f.wake()
		f.finishQueuedLead(fmt.Sprintf("l%d", i), store.RunDone, "queued another run")
		f.done(fmt.Sprintf("c%d", i), "Ana", "Ana", "pay", fmt.Sprintf("c%d", i), "paid")
		f.clk.Add(time.Minute)
	}
	f.wake()
	if lr := f.leadRuns(); len(lr) != 0 {
		t.Fatalf("woke past the cap: %+v", lr)
	}
	if got := f.taskNow(tk.ID); got.State != store.TaskStopped || got.Sessions != MaxTaskSessions {
		t.Fatalf("task %+v", got)
	}
}
