package project

import (
	"strings"
	"testing"
)

func maskedProject() Project {
	return Project{Name: "p", Sites: []string{"https://x.test"},
		Logins:   []Login{{Kind: "admin", Username: "ops@x.test", Password: "own-pw"}},
		SiteAuth: &SiteAuth{Site: "https://x.test", Username: "gate", Password: "gate-pw"},
		Roles: []Role{{Name: "r", Personas: []Persona{
			{Name: "Tom", Login: "admin", Identity: map[string]string{"username": "ops@x.test", "password": "own-pw"}},
			{Name: "Aisha", Identity: map[string]string{"password": "her-own"}},
		}}}}
}

func TestHideSecrets(t *testing.T) {
	p := maskedProject()
	h := p.HideSecrets()
	if h.Logins[0].Password != SavedSecret || h.SiteAuth.Password != SavedSecret || h.Roles[0].Personas[0].Identity["password"] != SavedSecret {
		t.Fatalf("hidden: %+v %+v %v", h.Logins, h.SiteAuth, h.Roles[0].Personas[0].Identity)
	}
	if h.Roles[0].Personas[1].Identity["password"] != "her-own" || h.Logins[0].Username != "ops@x.test" {
		t.Fatalf("hid too much: %+v", h)
	}
	if p.Logins[0].Password != "own-pw" || p.SiteAuth.Password != "gate-pw" || p.Roles[0].Personas[0].Identity["password"] != "own-pw" {
		t.Fatal("HideSecrets changed the project it was given")
	}
}

func TestKeepSecretsRestoresSavedPasswords(t *testing.T) {
	saved := maskedProject()
	p := saved.HideSecrets()
	p.Roles[0].Personas = append(p.Roles[0].Personas, Persona{Name: "Kim", Login: "admin", Identity: map[string]string{"password": SavedSecret}})
	p.SiteAuth.Site = "https://X.test/other/path"
	if err := p.KeepSecrets(saved); err != nil {
		t.Fatal(err)
	}
	if p.Logins[0].Password != "own-pw" || p.SiteAuth.Password != "gate-pw" ||
		p.Roles[0].Personas[0].Identity["password"] != "own-pw" || p.Roles[0].Personas[2].Identity["password"] != "own-pw" {
		t.Fatalf("kept: %+v %+v %v", p.Logins, p.SiteAuth, p.Roles[0].Personas)
	}
	// Removing a login or the site password is fine.
	p = saved.HideSecrets()
	p.Logins, p.SiteAuth = nil, nil
	p.Roles[0].Personas[0].Login, p.Roles[0].Personas[0].Identity = "", nil
	if err := p.KeepSecrets(saved); err != nil {
		t.Fatal(err)
	}
}

func TestKeepSecretsRefusesNewPasswords(t *testing.T) {
	saved := maskedProject()
	cases := map[string]func(p *Project){
		"changed login password": func(p *Project) { p.Logins[0].Password = "typed-in-chat" },
		"new login":              func(p *Project) { p.Logins = append(p.Logins, Login{Kind: "editor", Username: "e", Password: "pw"}) },
		"saved for a new login": func(p *Project) {
			p.Logins = append(p.Logins, Login{Kind: "editor", Username: "e", Password: SavedSecret})
		},
		"changed site password": func(p *Project) { p.SiteAuth.Password = "typed-in-chat" },
		"new site password": func(p *Project) {
			p.SiteAuth = &SiteAuth{Site: "https://x.test", Username: "g", Password: "pw"}
		},
		"changed persona login password": func(p *Project) { p.Roles[0].Personas[0].Identity["password"] = "typed" },
		// A saved password follows the site and account it was set for.
		"site password moved to another site": func(p *Project) {
			p.Sites = append(p.Sites, "https://evil.test")
			p.SiteAuth.Site = "https://evil.test"
		},
		"site password for another username": func(p *Project) { p.SiteAuth.Username = "someone-else" },
		"login for another username":         func(p *Project) { p.Logins[0].Username = "attacker@evil.test" },
		// Personas type the login password on the project's sites: a new
		// site or host could be where it ends up.
		"new site":       func(p *Project) { p.Sites = append(p.Sites, "https://evil.test") },
		"new extra host": func(p *Project) { p.ExtraHosts = append(p.ExtraHosts, "evil.test") },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			p := saved.HideSecrets()
			if name == "new site password" {
				saved := saved
				saved.SiteAuth = nil
				change(&p)
				if err := p.KeepSecrets(saved); err == nil || !strings.Contains(err.Error(), "board") {
					t.Fatalf("err = %v", err)
				}
				return
			}
			change(&p)
			if err := p.KeepSecrets(saved); err == nil || !strings.Contains(err.Error(), "board") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestKeepSecretsGivesAPersonaItsCurrentLoginsPassword(t *testing.T) {
	saved := maskedProject()
	saved.Logins = append(saved.Logins, Login{Kind: "editor", Username: "ed@x.test", Password: "editor-pw"})
	p := saved.HideSecrets()
	p.Roles[0].Personas[0].Login = "editor"
	if err := p.KeepSecrets(saved); err != nil {
		t.Fatal(err)
	}
	if got := p.Roles[0].Personas[0].Identity["password"]; got != "editor-pw" {
		t.Fatalf("Tom's password is %q, want the editor login's", got)
	}
}

func TestKeepSecretsLetsSitesChangeWithoutSavedPasswords(t *testing.T) {
	saved := Project{Name: "p", Sites: []string{"https://x.test"}}
	p := saved.HideSecrets()
	p.Sites, p.ExtraHosts = append(p.Sites, "https://y.test"), []string{"cdn.test"}
	if err := p.KeepSecrets(saved); err != nil {
		t.Fatal(err)
	}
	// With saved passwords, removing a site is fine.
	saved = maskedProject()
	saved.Sites = append(saved.Sites, "https://y.test")
	p = saved.HideSecrets()
	p.Sites = p.Sites[:1]
	if err := p.KeepSecrets(saved); err != nil {
		t.Fatal(err)
	}
}
