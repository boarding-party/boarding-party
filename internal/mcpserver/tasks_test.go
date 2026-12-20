package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/store"
)

// taskRun stores a running run of the built-in lead for task id (0 = none).
func (f leadFix) taskRun(t *testing.T, id string, task int64) {
	t.Helper()
	ctx, _ := json.Marshal(store.RunContext{Kind: "lead", Reason: "Task from the owner: x", Task: task})
	if err := f.st.CreateRun(store.Run{ID: id, Token: "tok-" + id, Persona: project.BuiltinLead, Role: project.BuiltinLead,
		Story: project.LeadStory, State: store.RunRunning, Started: time.Now().Add(-time.Minute), Chain: id, Context: ctx}); err != nil {
		t.Fatal(err)
	}
}

// The built-in lead's assignment carries the owner's task and every
// hand-made story, so it can add only what is missing.
func TestBuiltinLeadAssignmentHasTheTask(t *testing.T) {
	f := newLeadFix(t, allPowers())
	tk, err := f.st.AddLeadTask("check the new tax checker", "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f.st.BumpLeadTask(tk.ID)
	f.taskRun(t, "l1", tk.ID)
	text, isErr := call(t, connect(t, f.srv, "tok-l1"), "next_assignment", nil)
	if isErr {
		t.Fatal(text)
	}
	var a struct {
		Lead struct{ Name, Brief string }
		Task *struct {
			Text         string
			Session, Max int
		}
		Personas []struct {
			Name    string
			Stories []struct{ Name string }
		}
	}
	if err := json.Unmarshal([]byte(text), &a); err != nil {
		t.Fatal(err)
	}
	if a.Lead.Name != project.BuiltinLead || !strings.Contains(a.Lead.Brief, "task_done") {
		t.Fatalf("lead %+v", a.Lead)
	}
	if a.Task == nil || a.Task.Text != "check the new tax checker" || a.Task.Session != 1 || a.Task.Max < 2 {
		t.Fatalf("task %+v in %s", a.Task, text)
	}
	if len(a.Personas) == 0 || len(a.Personas[0].Stories) == 0 {
		t.Fatalf("hand-made stories missing: %+v", a.Personas)
	}
}

func TestTaskDone(t *testing.T) {
	f := newLeadFix(t, allPowers())
	tk, _ := f.st.AddLeadTask("check the new tax checker", "", time.Now())
	f.taskRun(t, "l1", tk.ID)
	cs := connect(t, f.srv, "tok-l1")
	if text, isErr := call(t, cs, "task_done", map[string]any{"summary": "  "}); !isErr {
		t.Fatalf("empty summary accepted: %s", text)
	}
	if text, isErr := call(t, cs, "task_done", map[string]any{"summary": "Added Ana's story for the checker; it found one bug."}); isErr {
		t.Fatal(text)
	}
	got, err := f.st.LeadTask(tk.ID)
	if err != nil || got.State != store.TaskDone || got.Summary != "Added Ana's story for the checker; it found one bug." || got.Finished.IsZero() {
		t.Fatalf("task %+v %v", got, err)
	}
	log, _ := f.st.LeadLog(project.BuiltinLead, 5)
	if len(log) != 1 || log[0].Action != "task_done" || log[0].RunID != "l1" {
		t.Fatalf("log %+v", log)
	}
	// Reporting twice, or on a task the owner took back, is said plainly.
	if text, isErr := call(t, cs, "task_done", map[string]any{"summary": "again"}); !isErr || !strings.Contains(text, "not open") {
		t.Fatalf("second report: %v %s", isErr, text)
	}
}

// Only a run that was woken for a task can report one.
func TestTaskDoneNeedsATask(t *testing.T) {
	f := newLeadFix(t, allPowers())
	f.taskRun(t, "l1", 0)
	if text, isErr := call(t, connect(t, f.srv, "tok-l1"), "task_done", map[string]any{"summary": "x"}); !isErr || !strings.Contains(text, "no task") {
		t.Fatalf("%v %s", isErr, text)
	}
	f.run(t, "l2", "Kate", "owner", project.LeadStory, store.RunRunning)
}
