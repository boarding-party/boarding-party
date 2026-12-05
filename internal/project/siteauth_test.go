package project

import (
	"encoding/base64"
	"strings"
	"testing"
)

// authProject is a project JSON with two sites and the given siteAuth.
func authProject(auth string) string {
	return `{"name":"p","sites":["https://Staging.x.test/shop","https://blog.x.test"],"siteAuth":` + auth +
		`,"roles":[{"name":"r","personas":[{"name":"Kate"},{"name":"Tom"}]}]}`
}

func TestSiteAuthValidate(t *testing.T) {
	long := strings.Repeat("a", MaxLoginField+1)
	bad := []struct{ name, json, want string }{
		{"site not in the project", authProject(`{"site":"https://other.x.test","username":"u","password":"p"}`), "one of the project's sites"},
		{"not a URL", authProject(`{"site":"staging","username":"u","password":"p"}`), "one of the project's sites"},
		{"empty username", authProject(`{"site":"https://blog.x.test","username":" ","password":"p"}`), "username"},
		{"colon in username", authProject(`{"site":"https://blog.x.test","username":"a:b","password":"p"}`), "username"},
		{"long username", authProject(`{"site":"https://blog.x.test","username":"` + long + `","password":"p"}`), "username"},
		{"empty password", authProject(`{"site":"https://blog.x.test","username":"u","password":""}`), "password"},
		{"long password", authProject(`{"site":"https://blog.x.test","username":"u","password":"` + long + `"}`), "password"},
		{"line break in password", authProject(`{"site":"https://blog.x.test","username":"u","password":"a\nb"}`), "password"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadJSON([]byte(tc.json))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
	// Any URL on a site's origin names that site: path, case and the
	// default port don't matter.
	p, err := LoadJSON([]byte(authProject(`{"site":" https://staging.X.test:443/other ","username":" gate ","password":" pw "}`)))
	if err != nil {
		t.Fatal(err)
	}
	c := p.HTTPCredentials()
	if c == nil || c.Origin != "https://staging.x.test" || c.Username != "gate" || c.Password != " pw " {
		t.Fatalf("HTTPCredentials = %+v", c)
	}
	if (Project{}).HTTPCredentials() != nil {
		t.Fatal("credentials without siteAuth")
	}
}

func TestSiteAuthSecretsForEveryPersona(t *testing.T) {
	p, err := LoadJSON([]byte(authProject(`{"site":"https://blog.x.test","username":"gate","password":"s3cr&t"}`)))
	if err != nil {
		t.Fatal(err)
	}
	header := base64.StdEncoding.EncodeToString([]byte("gate:s3cr&t"))
	for _, name := range []string{"Kate", "Tom"} {
		got := p.ScrubSecrets(name)
		if got[SitePasswordSecret] != "s3cr&t" || got[SiteAuthSecret] != header || len(got) != 2 {
			t.Fatalf("%s: %v", name, got)
		}
		// Basic auth is answered by the browser context: never a word the
		// agent can have typed, into any page's password field.
		if got := p.Secrets(name); len(got) != 0 {
			t.Fatalf("%s can type the site password: %v", name, got)
		}
	}
	// With an owner's login too, both are scrubbed; only the login is typed.
	p.Logins = []Login{{Kind: "admin", Username: "ops@x.test", Password: "own"}}
	p.Roles[0].Personas[0].Login = "admin"
	if got := p.ScrubSecrets("Kate"); got[LoginSecret] != "own" || got[SiteAuthSecret] != header || len(got) != 3 {
		t.Fatalf("Kate with a login: %v", got)
	}
	if got := p.Secrets("Kate"); got[LoginSecret] != "own" || len(got) != 1 {
		t.Fatalf("Kate types: %v", got)
	}
}
