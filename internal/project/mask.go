package project

import (
	"encoding/json"
	"fmt"
	"strings"
)

// SavedSecret stands in for a saved password in a project shown to an AI
// assistant (the project MCP server): passwords are set on the board, so the
// assistant's model never holds one.
const SavedSecret = "(saved on the board)"

// HideSecrets returns a copy of p with every owner password replaced by
// SavedSecret: the logins', the site's basic auth, the API keys and, for a
// persona signed in with a login, its identity's password. A persona's own password, one it
// made signing up, is its own and stays.
func (p Project) HideSecrets() Project {
	c := p.clone()
	for i := range c.Logins {
		c.Logins[i].Password = SavedSecret
	}
	if c.SiteAuth != nil {
		c.SiteAuth.Password = SavedSecret
	}
	for i := range c.APIs {
		if c.APIs[i].Key != "" {
			c.APIs[i].Key = SavedSecret
		}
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
// assistant. A saved password goes back only to the account and site it was
// set for (a login by kind and username, the site password by site and
// username, a persona's from its current login, an API key by name, URL and
// header), and while any is saved the assistant can't add sites, hosts or
// API addresses, where personas would type or send it.
func (p *Project) KeepSecrets(saved Project) error {
	const where = "set passwords on the board (Project page), not through the assistant"
	if len(saved.Logins) > 0 || saved.SiteAuth != nil {
		known := map[string]bool{}
		for _, h := range saved.Hosts() {
			known[h] = true
		}
		for _, h := range p.Hosts() {
			if !known[h] {
				return fmt.Errorf("%s: the project has saved passwords, so add sites and hosts on the board (Project page), not through the assistant", h)
			}
		}
	}
	for i := range p.Logins {
		l := &p.Logins[i]
		old, ok := saved.LoginFor(l.Kind)
		if l.Password != SavedSecret || !ok || strings.TrimSpace(l.Username) != old.Username {
			return fmt.Errorf("login %q: %s", l.Kind, where)
		}
		l.Password = old.Password
	}
	if a := p.SiteAuth; a != nil {
		old := saved.SiteAuth
		if a.Password != SavedSecret || old == nil || origin(a.Site) != origin(old.Site) || strings.TrimSpace(a.Username) != old.Username {
			return fmt.Errorf("site password: %s", where)
		}
		a.Password = old.Password
	}
	// The director reads an API's address for a run, from outside the run's
	// network fence: beside a saved secret, a new address is a way out for it.
	if len(saved.Logins) > 0 || saved.SiteAuth != nil || saved.hasAPIKey() {
		known := map[string]bool{}
		for _, a := range saved.APIs {
			known[a.URL] = true
		}
		for _, a := range p.APIs {
			if base, err := apiBase(a.URL); err != nil || !known[base] {
				return fmt.Errorf("API %q: the project has saved passwords or keys, so add APIs and change their URLs on the board (Project page), not through the assistant", a.Name)
			}
		}
	}
	// An API key goes back only to the address and header it was saved
	// for: anywhere else, the director would send it to a stranger.
	for i := range p.APIs {
		a := &p.APIs[i]
		if a.Key == "" {
			continue
		}
		old, ok := saved.APINamed(strings.TrimSpace(a.Name))
		base, err := apiBase(a.URL)
		header := strings.TrimSpace(a.Header)
		if header == "" {
			header = DefaultAPIHeader
		}
		if a.Key != SavedSecret || !ok || old.Key == "" || err != nil || base != old.URL || !strings.EqualFold(header, old.Header) {
			return fmt.Errorf("API %q: set API keys on the board (Project page), not through the assistant", a.Name)
		}
		a.Key = old.Key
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
			// Always the persona's current login's, as the director signs it in.
			l, ok := p.LoginFor(pe.Login)
			if !ok {
				return fmt.Errorf("persona %q: no login %q", pe.Name, pe.Login)
			}
			pe.Identity["password"] = l.Password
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
