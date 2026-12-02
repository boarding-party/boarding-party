package project

import "testing"

func TestLoginSecretsForPersonaWithLogin(t *testing.T) {
	p := Project{Logins: []Login{{Kind: "admin", Username: "ops@cragtime.test", Password: `p"a'ss#1`}},
		Roles: []Role{{Name: "r", Personas: []Persona{{Name: "Tom", Login: "admin"}, {Name: "Aisha"}}}}}
	if got := p.Secrets("Tom"); got[LoginSecret] != `p"a'ss#1` || len(got) != 1 {
		t.Fatalf("Tom: %v", got)
	}
	if got := p.Secrets("Aisha"); len(got) != 0 {
		t.Fatalf("Aisha has no login: %v", got)
	}
	if got := p.Secrets("Nobody"); len(got) != 0 {
		t.Fatalf("unknown persona: %v", got)
	}
}

func TestMaskedIdentityHidesOnlyTheLoginPassword(t *testing.T) {
	id := map[string]string{"name": "Tom", "username": "ops@cragtime.test", "password": "real"}
	got := MaskIdentity(Persona{Login: "admin", Identity: id})
	if got["password"] != LoginSecret || got["username"] != "ops@cragtime.test" {
		t.Fatalf("masked: %v", got)
	}
	if id["password"] != "real" {
		t.Fatal("MaskIdentity changed the persona's own map")
	}
	own := map[string]string{"name": "Aisha", "password": "made-by-persona"}
	if got := MaskIdentity(Persona{Identity: own}); got["password"] != "made-by-persona" {
		t.Fatalf("a persona's own password is not the owner's and stays: %v", got)
	}
}
