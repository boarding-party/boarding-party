package store

import (
	"errors"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/project"
)

// The project the director runs has its built-in lead and that lead's
// children; the owner's file has neither.
func TestProjectHasTheBuiltinLead(t *testing.T) {
	s := open(t)
	putRaw(t, s, leadRaw(true))
	if err := s.AddChild(child("Ana", project.BuiltinLead)); err != nil {
		t.Fatal(err)
	}
	p, err := s.Project()
	if err != nil {
		t.Fatal(err)
	}
	pe, _, ok := p.Persona(project.BuiltinLead)
	if !ok || !pe.IsBuiltinLead() {
		t.Fatalf("no built-in lead in %+v", p.Roles)
	}
	if r, ok := p.Role("Ana"); !ok || r.MadeBy != project.BuiltinLead {
		t.Fatalf("its child is not merged: %+v %v", r, ok)
	}
	raw, err := s.RawProject()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := raw.Persona(project.BuiltinLead); ok {
		t.Fatal("the owner's file has the built-in lead")
	}
}

func TestLeadTasks(t *testing.T) {
	s := open(t)
	if _, err := s.OpenLeadTask(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no tasks: %v", err)
	}
	a, err := s.AddLeadTask("check the new tax checker", "ann@x.test", t0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.AddLeadTask("try sign-up on a phone", "", t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == 0 || a.ID == b.ID || a.State != TaskOpen || a.Text != "check the new tax checker" || a.By != "ann@x.test" {
		t.Fatalf("added %+v %+v", a, b)
	}
	// The oldest open task is the one the lead is on.
	if got, err := s.OpenLeadTask(); err != nil || got.ID != a.ID {
		t.Fatalf("open %+v %v", got, err)
	}
	if err := s.BumpLeadTask(a.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.LeadTask(a.ID); got.Sessions != 1 {
		t.Fatalf("sessions %d", got.Sessions)
	}
	if err := s.CloseLeadTask(a.ID, TaskDone, "added two stories", t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.LeadTask(a.ID)
	if err != nil || got.State != TaskDone || got.Summary != "added two stories" || !got.Finished.Equal(t0.Add(time.Hour)) {
		t.Fatalf("closed %+v %v", got, err)
	}
	// A closed task can't be closed again, and the next one is now open.
	if err := s.CloseLeadTask(a.ID, TaskCancelled, "", t0.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("closing twice: %v", err)
	}
	if got, err := s.OpenLeadTask(); err != nil || got.ID != b.ID {
		t.Fatalf("next open %+v %v", got, err)
	}
	// Newest first.
	all, err := s.LeadTasks(10)
	if err != nil || len(all) != 2 || all[0].ID != b.ID || all[1].ID != a.ID {
		t.Fatalf("list %+v %v", all, err)
	}
	if n, err := s.OpenLeadTasks(); err != nil || n != 1 {
		t.Fatalf("open count %d %v", n, err)
	}
}
