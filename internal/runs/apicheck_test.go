package runs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/artifacts"
	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/store"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body))}
}

// apiSvc is a service whose project has one API, and whose calls go to fn.
func apiSvc(t *testing.T, fn roundTrip) *Service {
	t.Helper()
	svc, _ := newSvc(t)
	p, err := svc.Store.Project()
	if err != nil {
		t.Fatal(err)
	}
	p.APIs = []project.API{{Name: "market", URL: "https://api.market.example/v2", Header: "X-Key", Key: "Bearer s3cret-token-1"}}
	if err := svc.Store.PutProject(p); err != nil {
		t.Fatal(err)
	}
	svc.APIClient = &http.Client{Transport: fn}
	svc.Artifacts = artifacts.NewFS(t.TempDir(), 1<<20)
	seed(t, svc, "r1", store.RunRunning, "s1", 0)
	return svc
}

func TestAPIGetCallsWithTheKeyAndKeepsItFromTheRun(t *testing.T) {
	var got *http.Request
	svc := apiSvc(t, func(r *http.Request) (*http.Response, error) {
		got = r
		return answer(200, `{"price":4390,"echo":"Bearer s3cret-token-1","bare":"s3cret-token-1"}`), nil
	})
	res, err := svc.APIGet(context.Background(), "tok-r1", "market", "/items/42?fields=price", t0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodGet || got.URL.String() != "https://api.market.example/v2/items/42?fields=price" || got.Header.Get("X-Key") != "Bearer s3cret-token-1" {
		t.Fatalf("request: %s %s %v", got.Method, got.URL, got.Header)
	}
	if res.Status != 200 || res.ContentType != "application/json" || !strings.Contains(res.Body, `"price":4390`) || res.Truncated {
		t.Fatalf("%+v", res)
	}
	if strings.Contains(res.Body, "s3cret") {
		t.Fatalf("the key came back to the run: %s", res.Body)
	}
	checks, err := svc.APIChecks("r1")
	if err != nil || len(checks) != 1 || checks[0].API != "market" || checks[0].Path != "/items/42?fields=price" || checks[0].Status != 200 {
		t.Fatalf("checks %+v %v", checks, err)
	}
}

func TestAPIGetStaysUnderTheDeclaredAddress(t *testing.T) {
	called := false
	svc := apiSvc(t, func(*http.Request) (*http.Response, error) { called = true; return answer(200, "{}"), nil })
	for name, c := range map[string]struct{ api, path string }{
		"unknown API":            {"other", "/x"},
		"no leading slash":       {"market", "items"},
		"another host":           {"market", "//evil.example/x"},
		"a whole URL":            {"market", "https://evil.example/x"},
		"up a level":             {"market", "/../admin"},
		"up a level, hidden":     {"market", "/%2e%2e/admin"},
		"backslash":              {"market", `/\evil.example`},
		"up, with a parameter":   {"market", "/..;/admin"},
		"here, with a parameter": {"market", "/.;x=1/admin"},
		"up, encoded twice":      {"market", "/%252e%252e/admin"},
		"a slash, encoded twice": {"market", "/a%252fb"},
		"an encoded slash":       {"market", "/a%2f..%2fadmin"},
		"a fragment":             {"market", "/x#y"},
		"too long":               {"market", "/" + strings.Repeat("a", maxAPIPath)},
		"a line break":           {"market", "/x\r\nHost: evil"},
	} {
		if _, err := svc.APIGet(context.Background(), "tok-r1", c.api, c.path, t0); err == nil {
			t.Errorf("%s: called", name)
		}
	}
	if called {
		t.Fatal("a refused call reached the network")
	}
}

func TestAPIGetOnlyForALiveAIRun(t *testing.T) {
	svc := apiSvc(t, func(*http.Request) (*http.Response, error) { return answer(200, "{}"), nil })
	if _, err := svc.APIGet(context.Background(), "nope", "market", "/x", t0); !errors.Is(err, ErrNotActive) {
		t.Fatalf("unknown token: %v", err)
	}
	seed(t, svc, "r2", store.RunDone, "s2", 0)
	if _, err := svc.APIGet(context.Background(), "tok-r2", "market", "/x", t0); !errors.Is(err, ErrNotActive) {
		t.Fatalf("finished run: %v", err)
	}
	rp := store.Run{ID: "r3", Token: "tok-r3", Persona: "ann", Role: "buyer", Story: "checkout", State: store.RunRunning, Kind: store.RunReplay, Started: t0}
	if err := svc.Store.CreateRun(rp); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.APIGet(context.Background(), "tok-r3", "market", "/x", t0); !errors.Is(err, ErrNotActive) {
		t.Fatalf("replay: %v", err)
	}
}

func TestAPIGetCutsALongAnswerAndCountsCalls(t *testing.T) {
	svc := apiSvc(t, func(*http.Request) (*http.Response, error) {
		return answer(200, strings.Repeat("a", maxAPIBody+50)), nil
	})
	res, err := svc.APIGet(context.Background(), "tok-r1", "market", "/big", t0)
	if err != nil || !res.Truncated || len(res.Body) != maxAPIBody {
		t.Fatalf("%v truncated=%v len=%d", err, res.Truncated, len(res.Body))
	}
	for i := 1; i < maxAPICalls; i++ {
		if _, err := svc.APIGet(context.Background(), "tok-r1", "market", "/big", t0); err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
	}
	if _, err := svc.APIGet(context.Background(), "tok-r1", "market", "/big", t0); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("over the limit: %v", err)
	}
}

func TestAPIGetReportsAFailedCall(t *testing.T) {
	svc := apiSvc(t, func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: no route, key Bearer s3cret-token-1")
	})
	_, err := svc.APIGet(context.Background(), "tok-r1", "market", "/x", t0)
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("err = %v", err)
	}
	if checks, _ := svc.APIChecks("r1"); len(checks) != 1 || checks[0].Error == "" {
		t.Fatalf("checks %+v", checks)
	}
}

// The real client never follows a redirect (the key would follow it) and
// never connects to an address inside the cluster or the cloud.
func TestAPIClientIsFenced(t *testing.T) {
	c := safeAPIClient()
	if err := c.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("redirects: %v", err)
	}
	for _, addr := range []string{"127.0.0.1:443", "10.28.0.1:443", "172.16.5.4:443", "192.168.1.1:443", "169.254.169.254:80", "100.64.0.1:443",
		"0.0.0.0:443", "[::1]:443", "[fc00::1]:443", "[fe80::1]:443", "[::ffff:10.0.0.1]:443", "224.0.0.1:443"} {
		if err := publicDial("tcp", addr, syscall.RawConn(nil)); err == nil {
			t.Errorf("%s: allowed", addr)
		}
	}
	for _, addr := range []string{"8.8.8.8:443", "[2606:4700::1111]:443"} {
		if err := publicDial("tcp", addr, syscall.RawConn(nil)); err != nil {
			t.Errorf("%s: %v", addr, err)
		}
	}
	if tr, ok := c.Transport.(*http.Transport); !ok || tr.Proxy != nil || tr.DialContext == nil {
		t.Fatalf("transport %+v", c.Transport)
	}
}

// A journey is replayed with no model and no director tools: it cannot
// repeat an API check, so a run that made one records none.
func TestRunWithAPICheckRecordsNoJourney(t *testing.T) {
	svc := apiSvc(t, func(*http.Request) (*http.Response, error) { return answer(200, "{}"), nil })
	if _, err := svc.APIGet(context.Background(), "tok-r1", "market", "/x", t0); err != nil {
		t.Fatal(err)
	}
	_, err := svc.SaveJourney("tok-r1", SaveJourney{Code: "export default async function journey() {}", Reason: "r", Kind: store.RevisionFull,
		SelfReplay: ReplayResult{Status: "passed"}})
	if err == nil || !strings.Contains(err.Error(), "api_get") {
		t.Fatalf("err = %v", err)
	}
}

// A run that checked an API can't replace a live journey's code either: the
// new revision would replay without the check.
func TestRunWithAPICheckRevisesNoJourney(t *testing.T) {
	svc := apiSvc(t, func(*http.Request) (*http.Response, error) { return answer(200, "{}"), nil })
	code := "export default async function journey() {}"
	if _, _, err := svc.Store.AddRevision("ann", "checkout", store.Revision{Kind: store.RevisionFull, Code: code, Reason: "r", RunID: "r0", Created: t0},
		store.Decision{Kind: "recorded", Reason: "r", Actor: store.ActorModel, Created: t0}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.APIGet(context.Background(), "tok-r1", "market", "/x", t0); err != nil {
		t.Fatal(err)
	}
	_, err := svc.DecideJourney("tok-r1", Decide{Kind: DecideWeakness, Reason: "sturdier", Code: code, SelfReplay: ReplayResult{Status: "passed"}})
	if err == nil || !strings.Contains(err.Error(), "api_get") {
		t.Fatalf("err = %v", err)
	}
}

// One API that answers slowly holds up no other run's check.
func TestASlowAPICheckBlocksNoOtherRun(t *testing.T) {
	hold, entered := make(chan struct{}), make(chan struct{}, 1)
	svc := apiSvc(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/slow" {
			entered <- struct{}{}
			<-hold
		}
		return answer(200, "{}"), nil
	})
	seed(t, svc, "r2", store.RunRunning, "s2", 0)
	done := make(chan error, 1)
	go func() { _, err := svc.APIGet(context.Background(), "tok-r1", "market", "/slow", t0); done <- err }()
	<-entered
	quick := make(chan error, 1)
	go func() { _, err := svc.APIGet(context.Background(), "tok-r2", "market", "/quick", t0); quick <- err }()
	select {
	case err := <-quick:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("another run's check waited for the slow one")
	}
	// The slow call holds its place in the run's count while it is out.
	if checks, _ := svc.APIChecks("r1"); len(checks) != 1 {
		t.Fatalf("checks while calling: %+v", checks)
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if checks, _ := svc.APIChecks("r1"); len(checks) != 1 || checks[0].Status != 200 {
		t.Fatalf("checks after: %+v", checks)
	}
}
