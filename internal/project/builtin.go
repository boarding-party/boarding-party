package project

import "strings"

// BuiltinLead is the name of the lead every set-up project has, and of its
// role. It is not in the project file: the director adds it.
const BuiltinLead = "Lead"

// BuiltinBrief is the built-in lead's brief.
const BuiltinBrief = `You are this project's lead. The owner gives you tasks, one at a time; your assignment carries the task you are on. Do only what the task asks.
For a task, find what the project does not test yet: read the hand-made personas, your children and their stories first, and add only stories that none of them covers. Put new stories on a new child (or on a child of yours that fits), then run them. If the task names a part of the site, keep to that part.
When the task's runs have finished and you have read them, call task_done with a few plain sentences for the owner: what you added, what the runs found, and what is still open.`

// IsBuiltinLead reports whether the persona is the lead the director added.
func (pe Persona) IsBuiltinLead() bool { return pe.Lead != nil && pe.Lead.builtin }

// WithBuiltinLead returns p with its built-in lead: a role and a persona
// named BuiltinLead, with the powers a task needs, the limits of p.Lead and,
// unless that sets one, the project's daily budget as its own. A project
// with no roles is not set up and gets none; a role or persona already
// called Lead keeps the name, and the project then has no built-in lead.
func (p Project) WithBuiltinLead() Project {
	if len(p.Roles) == 0 {
		return p
	}
	for _, r := range p.Roles {
		if strings.EqualFold(r.Name, BuiltinLead) {
			return p
		}
		for _, pe := range r.Personas {
			if strings.EqualFold(pe.Name, BuiltinLead) {
				return p
			}
		}
	}
	l := Lead{}
	if p.Lead != nil {
		l = *p.Lead
	}
	if l.DailyBudget == nil {
		b := p.Budget()
		l.DailyBudget = &b
	}
	l.Brief, l.SeeRuns, l.CreatePersonas, l.StartRuns, l.TidyBugs, l.WakeAt, l.builtin = BuiltinBrief, true, true, true, false, "", true
	roles := make([]Role, len(p.Roles), len(p.Roles)+1)
	copy(roles, p.Roles)
	p.Roles = append(roles, Role{Name: BuiltinLead, Description: "Takes the owner's tasks and adds the stories they need",
		Personas: []Persona{{Name: BuiltinLead, Identity: map[string]string{}, Lead: &l}}})
	return p
}

// normaliseLead checks the built-in lead's limits. Only limits are kept:
// its brief, powers and wake time are the director's.
func (p Project) normaliseLead() error {
	if p.Lead == nil {
		return nil
	}
	l := Lead{DailyBudget: p.Lead.DailyBudget, DailyRuns: p.Lead.DailyRuns, MaxChildren: p.Lead.MaxChildren}
	if err := l.normalise(); err != nil {
		return err
	}
	*p.Lead = l
	return nil
}
