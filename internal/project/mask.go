package project

import (
	"encoding/json"
	"fmt"
)

// SavedSecret stands in for a saved password in a project shown to an AI
// assistant (the project MCP server): passwords are set on the board, so the
// assistant's model never holds one.
const SavedSecret = "(saved on the board)"

// HideSecrets returns a copy of p with every owner password replaced by
// SavedSecret: the logins', the site's basic auth and, for a persona signed
// in with a login, its identity's password. A persona's own password, one it
// made signing up, is its own and stays.
func (p Project) HideSecrets() Project {
	c := p.clone()
	for i := range c.Logins {
		c.Logins[i].Password = SavedSecret
	}
	if c.SiteAuth != nil {
		c.SiteAuth.Password = SavedSecret
	}
	for ri := range c.Roles {
		for pi := range c.Roles[ri].Personas {
			pe := &c.Roles[ri].Personas[pi]
			if _, ok := pe.Identity["password"]; ok && pe.Login != "" {
				pe.Identity["password"] = SavedSecret
			}
		}
	}
	return c
}

// KeepSecrets puts the saved passwords back where p holds SavedSecret, and
// refuses any other owner password: those are set on the board, never by an
// assistant. A login is matched by kind, a persona by name (or its login,
// for a new persona).
func (p *Project) KeepSecrets(saved Project) error {
	const where = "set passwords on the board (Project page), not through the assistant"
	for i := range p.Logins {
		l := &p.Logins[i]
		old, ok := saved.LoginFor(l.Kind)
		if l.Password != SavedSecret || !ok {
			return fmt.Errorf("login %q: %s", l.Kind, where)
		}
		l.Password = old.Password
	}
	if a := p.SiteAuth; a != nil {
		if a.Password != SavedSecret || saved.SiteAuth == nil {
			return fmt.Errorf("site password: %s", where)
		}
		a.Password = saved.SiteAuth.Password
	}
	for ri := range p.Roles {
		for pi := range p.Roles[ri].Personas {
			pe := &p.Roles[ri].Personas[pi]
			pw, ok := pe.Identity["password"]
			if !ok || pe.Login == "" {
				continue
			}
			if pw != SavedSecret {
				return fmt.Errorf("persona %q: its password comes from its login; %s", pe.Name, where)
			}
			if old, _, ok := saved.Persona(pe.Name); ok && old.Login != "" && old.Identity["password"] != "" {
				pe.Identity["password"] = old.Identity["password"]
			} else if l, ok := p.LoginFor(pe.Login); ok {
				pe.Identity["password"] = l.Password
			} else {
				return fmt.Errorf("persona %q: no login %q", pe.Name, pe.Login)
			}
		}
	}
	return nil
}

// clone deep-copies p through JSON; a Project is plain data.
func (p Project) clone() Project {
	b, err := json.Marshal(p)
	if err != nil {
		panic(err) // plain data always marshals
	}
	var c Project
	if err := json.Unmarshal(b, &c); err != nil {
		panic(err)
	}
	return c
}
