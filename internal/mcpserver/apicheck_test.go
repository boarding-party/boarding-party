package mcpserver

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/boarding-party/boardingparty/internal/artifacts"
	"github.com/boarding-party/boardingparty/internal/project"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAPIGetToolReadsADeclaredAPI(t *testing.T) {
	svc, st, srv, run := setup(t)
	p, _ := st.Project()
	p.APIs = []project.API{{Name: "market", URL: "https://api.market.example/v2", Header: "Authorization", Key: "Bearer s3cret-token-1"}}
	if err := st.PutProject(p); err != nil {
		t.Fatal(err)
	}
	svc.Artifacts = artifacts.NewFS(t.TempDir(), 1<<20)
	svc.APIClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer s3cret-token-1" || r.URL.Path != "/v2/items/42" {
			t.Errorf("request %s %v", r.URL, r.Header)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"price":4390}`))}, nil
	})}
	cs := connect(t, srv, run.Token)

	out, isErr := call(t, cs, "next_assignment", nil)
	if isErr {
		t.Fatal(out)
	}
	var a struct {
		APIs []map[string]string `json:"apis"`
	}
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		t.Fatal(err)
	}
	if len(a.APIs) != 1 || a.APIs[0]["name"] != "market" || a.APIs[0]["url"] != "https://api.market.example/v2" || strings.Contains(out, "s3cret") {
		t.Fatalf("assignment apis %v", a.APIs)
	}

	out, isErr = call(t, cs, "api_get", map[string]any{"api": "market", "path": "/items/42"})
	if isErr || !strings.Contains(out, `"status":200`) || !strings.Contains(out, `4390`) {
		t.Fatalf("api_get: %v %s", isErr, out)
	}
	if out, isErr = call(t, cs, "api_get", map[string]any{"api": "market", "path": "//evil.example/"}); !isErr || !strings.Contains(out, "path") {
		t.Fatalf("a path off the API was not refused: %v %s", isErr, out)
	}
	if out, isErr = call(t, cs, "api_get", map[string]any{"api": "nope", "path": "/x"}); !isErr {
		t.Fatalf("an unknown API was not refused: %s", out)
	}
}

func TestAssignmentWithoutAPIsListsNone(t *testing.T) {
	_, _, srv, run := setup(t)
	out, _ := call(t, connect(t, srv, run.Token), "next_assignment", nil)
	if !strings.Contains(out, `"apis":[]`) {
		t.Fatalf("assignment: %s", out)
	}
}
