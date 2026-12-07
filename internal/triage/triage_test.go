package triage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/boarding-party/boardingparty/internal/store"
)

var png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)

func sample() Input {
	return Input{
		Issue: store.Issue{Summary: "Sign-up fails with dial tcp 127.0.0.1:18757", Severity: "high", Page: "/auth/register",
			Step: "Create an account", Reports: 1, Personas: []string{"Tom Walker"}},
		Reports: []store.Report{{Bug: store.Bug{Summary: "Sign-up fails", Evidence: "bug-2.png: failed to get admin token ... connection refused"},
			Persona: "Tom Walker", Story: "account-first-audit"}},
		Sites:   []string{"https://staging.shop.test"},
		Outcome: "Stuck at sign-up",
		Console: []string{"GET failed: 500 /api/register"},
		Shot:    png,
	}
}

// One Messages call: the system prompt, the screenshot then the report,
// a JSON schema for the answer, low effort, the project's key.
func TestClaudeClassify(t *testing.T) {
	var got map[string]any
	var key string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The SDK sends the key as a bearer token, and nothing else.
		key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Header.Get("X-Api-Key") != "" {
			t.Error("sent a second credential")
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","stop_reason":"end_turn",
			"content":[{"type":"text","text":"{\"verdict\":\"staging\",\"confidence\":\"high\",\"reason\":\"The API calls 127.0.0.1, a local address, so staging is misconfigured.\"}"}],
			"usage":{"input_tokens":10,"output_tokens":10}}`)
	}))
	defer srv.Close()
	c := Claude{Key: func(context.Context) (string, error) { return "sk-ant-test", nil }, BaseURL: srv.URL}
	v, err := c.Classify(context.Background(), sample())
	if err != nil {
		t.Fatal(err)
	}
	if v.Verdict != Staging || v.Confidence != High || !strings.Contains(v.Reason, "127.0.0.1") {
		t.Fatalf("verdict %+v", v)
	}
	if key != "sk-ant-test" || got["model"] != DefaultModel {
		t.Fatalf("key %q model %v", key, got["model"])
	}
	oc, _ := got["output_config"].(map[string]any)
	format, _ := oc["format"].(map[string]any)
	if oc["effort"] != "low" || format["type"] != "json_schema" || format["schema"] == nil {
		t.Fatalf("output_config %v", oc)
	}
	msgs, _ := got["messages"].([]any)
	content := msgs[0].(map[string]any)["content"].([]any)
	if content[0].(map[string]any)["type"] != "image" || !strings.Contains(content[1].(map[string]any)["text"].(string), "127.0.0.1:18757") {
		t.Fatalf("content %v", content)
	}
}

func TestClaudeNeedsAKey(t *testing.T) {
	c := Claude{Key: func(context.Context) (string, error) { return "", nil }}
	if _, err := c.Classify(context.Background(), sample()); !errors.Is(err, ErrNoKey) {
		t.Fatalf("err = %v", err)
	}
}

func TestParseChecksTheAnswer(t *testing.T) {
	for _, bad := range []string{``, `{"verdict":"maybe","confidence":"high","reason":"x"}`, `{"verdict":"code","confidence":"sure","reason":"x"}`} {
		if _, err := parse(bad); !errors.Is(err, ErrIssue) {
			t.Errorf("%q: err = %v, want ErrIssue", bad, err)
		}
	}
	if v, err := parse(` {"verdict":"agent","confidence":"low","reason":" misread "} `); err != nil || v.Reason != "misread" {
		t.Fatalf("%+v %v", v, err)
	}
}

func TestPromptCarriesTheEvidence(t *testing.T) {
	p := Prompt(sample())
	for _, want := range []string{"staging.shop.test", "Create an account", "Tom Walker", "connection refused", "Stuck at sign-up", "500 /api/register", "screenshot"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
	in := sample()
	in.Shot = []byte("not an image")
	if strings.Contains(Prompt(in), "attached image") && imageType(in.Shot) == "" {
		t.Error("says an image is attached when it is none")
	}
}

// A request the API rejects is the issue's fault; the API failing is not.
func TestClaudeTellsIssueFailuresFromOutages(t *testing.T) {
	for _, c := range []struct {
		code  int
		issue bool
	}{{400, true}, {413, true}, {500, false}, {429, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(c.code)
			io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"nope"}}`)
		}))
		cl := Claude{Key: func(context.Context) (string, error) { return "k", nil }, BaseURL: srv.URL}
		_, err := cl.Classify(context.Background(), sample())
		srv.Close()
		if err == nil || errors.Is(err, ErrIssue) != c.issue {
			t.Errorf("%d: err = %v, issue %v", c.code, err, c.issue)
		}
	}
}
