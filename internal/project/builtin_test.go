package project

import (
	"strings"
	"testing"
)

func builtinBase() Project {
	return Project{Name: "p", Sites: []string{"https://x.test"}, Roles: []Role{{Name: "owner",
		Personas: []Persona{{Name: "Tom"}}, Stories: []Story{{Name: "invoice", Goal: "make an invoice"}}}}}
}

// Every project that is set up has one lead of its own, with the powers a
// task needs and the project's budget as its own.
func TestWithBuiltinLeadAddsTheLead(t *testing.T) {
	b := 7.5
	p := builtinBase()
	p.DailyBudget = &b
	got := p.WithBuiltinLead()
	pe, role, ok := got.Persona(BuiltinLead)
	if !ok || role.Name != BuiltinLead || !pe.IsLead() || !pe.IsBuiltinLead() {
		t.Fatalf("no built-in lead: %+v", got.Roles)
	}
	l := *pe.Lead
	if !l.SeeRuns || !l.CreatePersonas || !l.StartRuns || l.TidyBugs {
		t.Errorf("powers %+v", l)
	}
	if l.Budget() != 7.5 || l.Runs() != DefaultLeadRuns || l.Children() != DefaultLeadChildren {
		t.Errorf("limits %v %d %d", l.Budget(), l.Runs(), l.Children())
	}
	if !strings.Contains(l.Brief, "task") {
		t.Errorf("brief %q", l.Brief)
	}
	if len(p.Roles) != 1 {
		t.Error("the project given was changed")
	}
}

// The owner's limits for the lead live on the project.
func TestWithBuiltinLeadKeepsProjectLimits(t *testing.T) {
	b := 2.0
	p := builtinBase()
	p.Lead = &Lead{DailyBudget: &b, DailyRuns: 20, MaxChildren: 9}
	pe, _, _ := p.WithBuiltinLead().Persona(BuiltinLead)
	if l := *pe.Lead; l.Budget() != 2 || l.Runs() != 20 || l.Children() != 9 || !l.CreatePersonas {
		t.Errorf("limits %+v", l)
	}
}

// A project not set up yet has no lead, and a role or persona already
// called Lead keeps the name.
func TestWithBuiltinLeadStandsAside(t *testing.T) {
	if got := (Project{Name: "p"}).WithBuiltinLead(); len(got.Roles) != 0 {
		t.Errorf("empty project got %+v", got.Roles)
	}
	for _, name := range []string{"Lead", "lead"} {
		p := builtinBase()
		p.Roles[0].Personas[0].Name = name
		if got := p.WithBuiltinLead(); len(got.Roles) != 1 {
			t.Errorf("persona %q: %d roles", name, len(got.Roles))
		}
		p = builtinBase()
		p.Roles[0].Name = name
		if got := p.WithBuiltinLead(); len(got.Roles) != 1 {
			t.Errorf("role %q: %d roles", name, len(got.Roles))
		}
	}
	// A hand-made lead called Lead is not the built-in one.
	p := builtinBase()
	p.Roles[0].Personas[0] = Persona{Name: "Lead", Lead: &Lead{StartRuns: true}}
	if pe, _, _ := p.WithBuiltinLead().Persona("Lead"); pe.IsBuiltinLead() {
		t.Error("a hand-made lead reads as built in")
	}
}

func TestProjectLeadLimitsAreChecked(t *testing.T) {
	p := builtinBase()
	p.Lead = &Lead{DailyRuns: MaxLeadRuns + 1}
	if err := p.validate(); err == nil || !strings.Contains(err.Error(), "dailyRuns") {
		t.Fatalf("err %v", err)
	}
	// Powers and a brief on the project's lead mean nothing: they are dropped.
	p.Lead = &Lead{DailyRuns: 5, Brief: "x", TidyBugs: true, WakeAt: "10:00"}
	if err := p.validate(); err != nil {
		t.Fatal(err)
	}
	if l := *p.Lead; l.Brief != "" || l.TidyBugs || l.WakeAt != "" || l.DailyRuns != 5 {
		t.Errorf("kept %+v", l)
	}
}
