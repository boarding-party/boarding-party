package project

import (
	"strings"
	"testing"
)

func apiProject(apis ...API) Project {
	return Project{Name: "p", Sites: []string{"https://x.test"}, APIs: apis,
		Roles: []Role{{Name: "r", Personas: []Persona{{Name: "Tom"}}, Stories: []Story{{Name: "s", Goal: "g"}}}}}
}

func TestAPIsAreNormalised(t *testing.T) {
	p := apiProject(API{Name: "market", URL: " https://API.market.example/v2/ ", Key: "Bearer abc"})
	if err := p.validate(); err != nil {
		t.Fatal(err)
	}
	a, ok := p.APINamed("market")
	if !ok || a.URL != "https://api.market.example/v2" || a.Header != "Authorization" || a.Key != "Bearer abc" {
		t.Fatalf("%+v %v", a, ok)
	}
	if _, ok := p.APINamed("other"); ok {
		t.Fatal("found an API that is not there")
	}
}

func TestAPIsAreChecked(t *testing.T) {
	long := strings.Repeat("k", MaxAPIKey+1)
	for name, a := range map[string]API{
		"no name":         {URL: "https://api.market.example"},
		"bad name":        {Name: "My API", URL: "https://api.market.example"},
		"plain http":      {Name: "m", URL: "http://api.market.example"},
		"no host":         {Name: "m", URL: "https:///v1"},
		"ip address":      {Name: "m", URL: "https://10.0.0.1/v1"},
		"metadata server": {Name: "m", URL: "https://169.254.169.254/"},
		"internal name":   {Name: "m", URL: "https://kubernetes.default.svc"},
		"with a port":     {Name: "m", URL: "https://api.market.example:8443"},
		"with a query":    {Name: "m", URL: "https://api.market.example/v1?token=x"},
		"with a user":     {Name: "m", URL: "https://u:p@api.market.example"},
		"bad header":      {Name: "m", URL: "https://api.market.example", Header: "X Key"},
		"host header":     {Name: "m", URL: "https://api.market.example", Header: "Host"},
		"key on 2 lines":  {Name: "m", URL: "https://api.market.example", Key: "a\nb"},
		"key too long":    {Name: "m", URL: "https://api.market.example", Key: long},
	} {
		p := apiProject(a)
		if err := p.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	p := apiProject(API{Name: "m", URL: "https://a.market.example"}, API{Name: "m", URL: "https://b.market.example"})
	if err := p.validate(); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("same name twice: %v", err)
	}
	var many []API
	for i := 0; i <= MaxAPIs; i++ {
		many = append(many, API{Name: "m" + string(rune('a'+i)), URL: "https://api.market.example"})
	}
	p = apiProject(many...)
	if err := p.validate(); err == nil {
		t.Error("too many APIs accepted")
	}
}

// An API is called by the director: its host never goes on the allow-list
// that run pods may reach.
func TestAPIHostsStayOffTheAllowList(t *testing.T) {
	p := apiProject(API{Name: "m", URL: "https://api.market.example"})
	for _, h := range p.Hosts() {
		if h == "api.market.example" {
			t.Fatal("an API host is on the run allow-list")
		}
	}
}

func TestAPIKeysAreHiddenAndKept(t *testing.T) {
	saved := apiProject(API{Name: "m", URL: "https://api.market.example/v1", Header: "X-Key", Key: "s3cret"},
		API{Name: "open", URL: "https://open.market.example", Header: "Authorization"})
	h := saved.HideSecrets()
	if h.APIs[0].Key != SavedSecret || h.APIs[1].Key != "" || saved.APIs[0].Key != "s3cret" {
		t.Fatalf("hidden: %+v, saved: %+v", h.APIs, saved.APIs)
	}
	if err := h.KeepSecrets(saved); err != nil || h.APIs[0].Key != "s3cret" {
		t.Fatalf("kept: %v %+v", err, h.APIs)
	}
	for name, change := range map[string]func(*Project){
		"a new key":              func(p *Project) { p.APIs[0].Key = "mine" },
		"the key sent elsewhere": func(p *Project) { p.APIs[0].URL = "https://evil.example/v1" },
		"another path":           func(p *Project) { p.APIs[0].URL = "https://api.market.example/v2" },
		"another header":         func(p *Project) { p.APIs[0].Header = "X-Other" },
		"a key from nowhere":     func(p *Project) { p.APIs[1].Key = SavedSecret },
		"a key on a new API": func(p *Project) {
			p.APIs = append(p.APIs, API{Name: "n", URL: "https://n.example", Header: "Authorization", Key: "k"})
		},
	} {
		p := saved.HideSecrets()
		change(&p)
		if err := p.KeepSecrets(saved); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// An assistant may take a key away.
	p := saved.HideSecrets()
	p.APIs[0].Key = ""
	if err := p.KeepSecrets(saved); err != nil {
		t.Fatalf("taking a key away refused: %v", err)
	}
}

// What a run uploads is scrubbed of every API key, whole and without its
// scheme word.
func TestAPIKeysAreScrubbedFromUploads(t *testing.T) {
	p := apiProject(API{Name: "m", URL: "https://api.market.example", Header: "Authorization", Key: "Bearer abc123def456"})
	got := p.ScrubSecrets("Tom")
	var whole, bare bool
	for _, v := range got {
		whole = whole || v == "Bearer abc123def456"
		bare = bare || v == "abc123def456"
	}
	if !whole || !bare {
		t.Fatalf("scrub map %v", got)
	}
}

// Two APIs never share a name in the scrub map, so neither key escapes it.
func TestAPIKeyScrubNamesNeverCollide(t *testing.T) {
	p := apiProject(API{Name: "m", URL: "https://a.market.example", Header: "Authorization", Key: "Bearer first-token-000"},
		API{Name: "m-token", URL: "https://b.market.example", Header: "Authorization", Key: "second-whole-key"})
	have := map[string]bool{}
	for _, v := range p.ScrubSecrets("Tom") {
		have[v] = true
	}
	for _, want := range []string{"Bearer first-token-000", "first-token-000", "second-whole-key"} {
		if !have[want] {
			t.Errorf("%q is not scrubbed", want)
		}
	}
}

// While the project holds a secret, an assistant can't point the director
// at a new address: a run could send what it read there.
func TestAssistantAddsNoAPIAddressBesideSecrets(t *testing.T) {
	saved := apiProject(API{Name: "m", URL: "https://api.market.example/v1", Header: "Authorization", Key: "s3cret"})
	for name, change := range map[string]func(*Project){
		"a new API": func(p *Project) {
			p.APIs = append(p.APIs, API{Name: "n", URL: "https://n.example", Header: "Authorization"})
		},
		"a keyless move": func(p *Project) { p.APIs[0].Key = ""; p.APIs[0].URL = "https://evil.example" },
	} {
		p := saved.HideSecrets()
		change(&p)
		if err := p.KeepSecrets(saved); err == nil || !strings.Contains(err.Error(), "on the board") {
			t.Errorf("%s: %v", name, err)
		}
	}
	withLogin := apiProject()
	withLogin.Logins = []Login{{Kind: "admin", Username: "u", Password: "pw"}}
	p := withLogin.HideSecrets()
	p.APIs = []API{{Name: "n", URL: "https://n.example", Header: "Authorization"}}
	if err := p.KeepSecrets(withLogin); err == nil {
		t.Error("a new API beside a saved login: accepted")
	}
	// With nothing secret saved, the assistant may add a keyless API, rename one, or take a key away.
	plain := apiProject(API{Name: "m", URL: "https://api.market.example/v1", Header: "Authorization"})
	p = plain.HideSecrets()
	p.APIs = append(p.APIs, API{Name: "n", URL: "https://n.example", Header: "Authorization"})
	if err := p.KeepSecrets(plain); err != nil {
		t.Errorf("keyless project: %v", err)
	}
	p = saved.HideSecrets()
	p.APIs[0].Key = ""
	if err := p.KeepSecrets(saved); err != nil {
		t.Errorf("taking a key away: %v", err)
	}
}
