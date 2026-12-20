package runs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/store"
)

// taskSvc has a set-up project with no hand-made lead and a $3 budget.
func taskSvc(t *testing.T) *Service {
	t.Helper()
	svc := emptySvc(t)
	budget := 3.0
	p := project.Project{Name: "p", Sites: []string{"https://x.test"}, DailyBudget: &budget, Roles: []project.Role{{Name: "owner",
		Personas: []project.Persona{{Name: "Tom"}}, Stories: []project.Story{{Name: "invoice", Goal: "make an invoice"}}}}}
	if err := svc.Store.PutProject(p); err != nil {
		t.Fatal(err)
	}
	return svc
}

func builtin(t *testing.T, svc *Service) project.Lead {
	t.Helper()
	p, err := svc.Store.Project()
	if err != nil {
		t.Fatal(err)
	}
	pe, _, ok := p.Persona(project.BuiltinLead)
	if !ok {
		t.Fatal("no built-in lead")
	}
	return *pe.Lead
}

func TestAddLeadTask(t *testing.T) {
	svc := taskSvc(t)
	now := time.Now().UTC()
	tk, err := svc.AddLeadTask("  check the new Making Tax Digital checker \n", "ann@x.test", now)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Text != "check the new Making Tax Digital checker" || tk.State != store.TaskOpen || tk.By != "ann@x.test" {
		t.Fatalf("task %+v", tk)
	}
	for name, text := range map[string]string{"empty": "  ", "too long": strings.Repeat("x", MaxTaskText+1)} {
		if _, err := svc.AddLeadTask(text, "", now); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for i := 1; i < MaxOpenTasks; i++ {
		if _, err := svc.AddLeadTask("another", "", now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.AddLeadTask("one too many", "", now); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "waiting") {
		t.Fatalf("over the cap: %v", err)
	}
}

// A project with no roles, or with its own persona called Lead, has no
// built-in lead to give a task to.
func TestAddLeadTaskNeedsTheLead(t *testing.T) {
	svc := emptySvc(t)
	if _, err := svc.AddLeadTask("x", "", time.Now()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no project: %v", err)
	}
	if err := svc.Store.PutProject(project.Project{Name: "p", Sites: []string{"https://x.test"}, Roles: []project.Role{{Name: "owner",
		Personas: []project.Persona{{Name: "Lead"}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddLeadTask("x", "", time.Now()); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Lead") {
		t.Fatalf("name taken: %v", err)
	}
}

func TestCancelLeadTask(t *testing.T) {
	svc := taskSvc(t)
	now := time.Now().UTC()
	tk, _ := svc.AddLeadTask("x", "", now)
	if err := svc.CancelLeadTask(tk.ID, now); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.Store.LeadTask(tk.ID); got.State != store.TaskCancelled {
		t.Fatalf("task %+v", got)
	}
	if err := svc.CancelLeadTask(tk.ID, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cancelling twice: %v", err)
	}
}

// The built-in lead's limits live on the project, and a bigger budget for
// it raises the project's too: that is the cap that counts.
func TestRaiseBuiltinLeadLimit(t *testing.T) {
	svc := taskSvc(t)
	ctx := context.Background()
	if l := builtin(t, svc); l.Budget() != 3 || l.Children() != project.DefaultLeadChildren {
		t.Fatalf("start %+v", l)
	}
	if err := svc.RaiseLeadLimit(ctx, project.BuiltinLead, Ask{Limit: AskChildren, To: 9}); err != nil {
		t.Fatal(err)
	}
	if err := svc.RaiseLeadLimit(ctx, project.BuiltinLead, Ask{Limit: AskBudget, To: 5}); err != nil {
		t.Fatal(err)
	}
	if l := builtin(t, svc); l.Budget() != 5 || l.Children() != 9 {
		t.Fatalf("raised %+v", l)
	}
	raw, _ := svc.Store.RawProject()
	if raw.Budget() != 5 {
		t.Fatalf("project budget %v", raw.Budget())
	}
	if _, _, ok := raw.Persona(project.BuiltinLead); ok {
		t.Fatal("the built-in lead was written into the owner's file")
	}
}

// The owner can still save the project while the built-in lead has
// children, but can't take its name.
func TestSaveProjectBesideBuiltinLeadsChildren(t *testing.T) {
	svc := taskSvc(t)
	ctx := context.Background()
	if err := svc.Store.AddChild(store.Child{Name: "Ana", Lead: project.BuiltinLead, Persona: project.Persona{Name: "Ana"},
		Stories: []project.Story{{Name: "pay", Goal: "pay"}}, Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	raw, _ := svc.Store.RawProject()
	raw.Name = "renamed"
	if err := svc.SaveProject(ctx, raw); err != nil {
		t.Fatalf("plain save: %v", err)
	}
	raw.Roles[0].Personas = append(raw.Roles[0].Personas, project.Persona{Name: "Lead"})
	if err := svc.SaveProject(ctx, raw); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Lead") {
		t.Fatalf("taking the name: %v", err)
	}
}
