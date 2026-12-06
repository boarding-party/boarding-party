package health

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/store"
)

func find(t *testing.T, r Report, check string) Item {
	t.Helper()
	for _, it := range r.Items {
		if it.Check == check {
			return it
		}
	}
	t.Fatalf("no %q in %+v", check, r.Items)
	return Item{}
}

func ready() Inputs {
	p := project.Project{Sites: []string{"https://shop.test"}, Roles: []project.Role{{Name: "r",
		Personas: []project.Persona{{Name: "Ann"}}, Stories: []project.Story{{Name: "buy", Goal: "buy"}}}}}
	return Inputs{Project: &p, AgentKeyKnown: true, AgentKeySet: true, AgentKeyKind: "api-key", MailState: "ok", Fenced: true,
		Probe: func(context.Context, string, *project.HTTPCredentials) SiteResult { return SiteResult{Status: 200} }, Now: time.Now()}
}

func TestReadyProject(t *testing.T) {
	r := Check(context.Background(), ready())
	if !r.Ready {
		t.Fatalf("%+v", r)
	}
	for _, it := range r.Items {
		if it.State != OK {
			t.Errorf("%+v", it)
		}
	}
}

func TestProblemsAndWarnings(t *testing.T) {
	in := Inputs{Now: time.Now(), Fenced: true}
	r := Check(context.Background(), in)
	if r.Ready || find(t, r, "Project").State != Problem {
		t.Fatalf("nothing saved: %+v", r)
	}
	in = ready()
	in.AgentKeySet, in.MailState, in.FenceErr, in.Paused, in.OverBudget = false, "off", errors.New("tiny's egress proxy is off"), true, true
	r = Check(context.Background(), in)
	if r.Ready || find(t, r, "Agent key").State != Problem || find(t, r, "Mailbox").State != Warn || find(t, r, "Fence").State != Problem ||
		find(t, r, "Runs").State != Warn || find(t, r, "Budget").State != Warn {
		t.Fatalf("%+v", r)
	}
	in = ready()
	in.Project.Roles = nil
	if it := find(t, Check(context.Background(), in), "Project"); it.State != Warn {
		t.Fatalf("no roles: %+v", it)
	}
}

func TestSiteAnswers(t *testing.T) {
	cases := []struct {
		res   SiteResult
		creds bool
		state string
		has   string
	}{
		{SiteResult{Status: 200}, true, OK, "with the site password"},
		{SiteResult{Status: 401}, true, Problem, "password is wrong"},
		{SiteResult{Status: 401}, false, Problem, "Needs a password"},
		{SiteResult{Refused: true}, false, Problem, "fence refused"},
		{SiteResult{Err: "no such host"}, false, Problem, "no such host"},
		{SiteResult{Status: 503}, false, Problem, "503"},
		{SiteResult{Status: 404}, false, Warn, "404"},
	}
	for _, c := range cases {
		in := ready()
		if c.creds {
			in.Project.SiteAuth = &project.SiteAuth{Site: "https://shop.test", Username: "u", Password: "p"}
		}
		var gotCreds *project.HTTPCredentials
		in.Probe = func(_ context.Context, _ string, cr *project.HTTPCredentials) SiteResult { gotCreds = cr; return c.res }
		it := find(t, Check(context.Background(), in), "Site https://shop.test")
		if it.State != c.state || !strings.Contains(it.Detail+it.Fix, c.has) || (gotCreds != nil) != c.creds {
			t.Errorf("%+v creds=%v: %+v", c.res, gotCreds != nil, it)
		}
	}
}

func TestRecentRuns(t *testing.T) {
	now := time.Now()
	in := ready()
	in.Runs = []store.Run{{State: store.RunFailed, Started: now.Add(-time.Hour)}, {State: store.RunWaiting, Started: now.Add(-2 * time.Hour)},
		{State: store.RunDone, Started: now.Add(-3 * time.Hour)}, {State: store.RunFailed, Started: now.Add(-48 * time.Hour)}}
	r := Check(context.Background(), in)
	if it := find(t, r, "Recent runs"); it.State != Warn || !strings.Contains(it.Detail, "1 of 3") {
		t.Fatalf("%+v", it)
	}
	if find(t, r, "Waiting runs").State != Warn || !r.Ready {
		t.Fatalf("%+v", r)
	}
}

// The probe goes through the proxy, as runs do, answers basic auth on the
// site's origin only, and reports a proxy refusal as the fence's.
func TestProbeThroughTheProxy(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "gate" || p != "s3cret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, "inside")
	}))
	defer site.Close()
	var proxied []string
	refuse := false
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied = append(proxied, r.URL.Host)
		if refuse {
			w.Header().Set("X-Tiny-Egress", "denied")
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		out, err := http.DefaultTransport.RoundTrip(r)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer out.Body.Close()
		w.WriteHeader(out.StatusCode)
		io.Copy(w, out.Body)
	}))
	defer proxy.Close()
	pu, _ := url.Parse(proxy.URL)
	pr := Prober{Proxy: pu, Timeout: 5 * time.Second}
	creds := &project.HTTPCredentials{Username: "gate", Password: "s3cret", Origin: site.URL}
	if res := pr.Probe(context.Background(), site.URL, creds); res.Status != 200 || len(proxied) != 1 {
		t.Fatalf("with creds: %+v via %v", res, proxied)
	}
	if res := pr.Probe(context.Background(), site.URL, &project.HTTPCredentials{Username: "gate", Password: "wrong", Origin: site.URL}); res.Status != 401 {
		t.Fatalf("wrong creds: %+v", res)
	}
	refuse = true
	if res := pr.Probe(context.Background(), site.URL, nil); !res.Refused {
		t.Fatalf("refused: %+v", res)
	}
	// A site's own 403 is the site's, not the fence's.
	refuse = false
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) }))
	defer forbidden.Close()
	if res := pr.Probe(context.Background(), forbidden.URL, nil); res.Refused || res.Status != 403 {
		t.Fatalf("site 403: %+v", res)
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := "http://" + l.Addr().String()
	l.Close()
	if res := (Prober{Timeout: time.Second}).Probe(context.Background(), dead, creds); res.Err == "" || strings.Contains(res.Err, "s3cret") {
		t.Fatalf("dead: %+v", res)
	}
}
