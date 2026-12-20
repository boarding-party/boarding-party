package ownermcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/boarding-party/boardingparty/internal/devdirector"
	"github.com/boarding-party/boardingparty/internal/project"
)

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// connect starts a dev director with the sample project and an MCP client
// on its /mcp, as the CLI's bridge reaches it.
func connect(t *testing.T) (*devdirector.Director, *mcp.ClientSession) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d, err := devdirector.Start(ctx, devdirector.SampleProject(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: d.Base + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearer{d.Token}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return d, cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// admin calls the director's admin API directly, as the board does.
func admin(t *testing.T, d *devdirector.Director, method, path string, body any) []byte {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, d.Base+path, rd)
	req.Header.Set("Authorization", "Bearer "+d.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b)
	}
	return b
}

func savedProject(t *testing.T, d *devdirector.Director) project.Project {
	var p project.Project
	if err := json.Unmarshal(admin(t, d, "GET", "/api/project", nil), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestToolsCoverTheBoard(t *testing.T) {
	_, cs := connect(t)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, tl := range res.Tools {
		have[tl.Name] = true
	}
	for _, n := range []string{"project_get", "project_apply", "project_setup", "role_upsert", "persona_upsert", "persona_remove",
		"story_upsert", "story_remove", "run_start", "runs_list", "run_get", "run_stop", "pause", "issues_list",
		"issue_set_status", "journeys_list", "journey_replay", "lead_get", "lead_task", "lead_task_cancel", "messages_list", "audit", "health"} {
		if !have[n] {
			t.Errorf("no %s tool", n)
		}
	}
	if cs.InitializeResult().Instructions == "" {
		t.Error("no instructions")
	}
}

func TestPasswordsNeverPassThrough(t *testing.T) {
	d, cs := connect(t)
	p := savedProject(t, d)
	p.Logins = []project.Login{{Kind: "admin", Username: "ops@x.test", Password: "Real-Pw-1"}}
	p.SiteAuth = &project.SiteAuth{Site: p.Sites[0], Username: "gate", Password: "Gate-Pw-2"}
	admin(t, d, "PUT", "/api/project", p)

	got, isErr := call(t, cs, "project_get", map[string]any{})
	if isErr || strings.Contains(got, "Real-Pw-1") || strings.Contains(got, "Gate-Pw-2") || !strings.Contains(got, project.SavedSecret) {
		t.Fatalf("project_get: %v %s", isErr, got)
	}
	// The YAML it gave applies back unchanged, keeping the saved passwords.
	if out, isErr := call(t, cs, "project_apply", map[string]any{"yaml": got}); isErr {
		t.Fatalf("apply back: %s", out)
	}
	if s := savedProject(t, d); s.Logins[0].Password != "Real-Pw-1" || s.SiteAuth.Password != "Gate-Pw-2" {
		t.Fatalf("passwords lost: %+v %+v", s.Logins, s.SiteAuth)
	}
	// A password typed through the assistant is refused.
	changed := strings.Replace(got, project.SavedSecret, "typed-in-chat", 1)
	if out, isErr := call(t, cs, "project_apply", map[string]any{"yaml": changed}); !isErr || !strings.Contains(out, "board") {
		t.Fatalf("new password applied: %v %s", isErr, out)
	}
	// A persona signed in with the login gets its password from the board.
	out, isErr := call(t, cs, "persona_upsert", map[string]any{"role": "visitor", "persona": map[string]any{
		"name": "Olu Adeyemi", "traits": []string{"careful"}, "login": "admin",
		"identity": map[string]string{"username": "ops@x.test", "password": project.SavedSecret}}})
	if isErr {
		t.Fatalf("persona_upsert: %s", out)
	}
	pe, _, ok := savedProject(t, d).Persona("Olu Adeyemi")
	if !ok || pe.Identity["password"] != "Real-Pw-1" {
		t.Fatalf("persona: %+v %v", pe, ok)
	}
}

func TestCastEditsAndRuns(t *testing.T) {
	d, cs := connect(t)
	if out, isErr := call(t, cs, "story_upsert", map[string]any{"role": "visitor", "story": map[string]any{"name": "clear-done", "goal": "Clear the finished todos."}}); isErr {
		t.Fatalf("story_upsert: %s", out)
	}
	if out, isErr := call(t, cs, "persona_upsert", map[string]any{"role": "visitor", "persona": map[string]any{"name": "Bea", "traits": []string{"impatient"}}}); isErr {
		t.Fatalf("persona_upsert: %s", out)
	}
	if out, isErr := call(t, cs, "persona_upsert", map[string]any{"role": "visitor", "persona": map[string]any{"name": "Bea", "nonsense": 1}}); !isErr {
		t.Fatalf("unknown field accepted: %s", out)
	}
	if out, isErr := call(t, cs, "persona_upsert", map[string]any{"role": "nobody", "persona": map[string]any{"name": "Cy"}}); !isErr || !strings.Contains(out, "visitor") {
		t.Fatalf("unknown role: %v %s", isErr, out)
	}
	out, isErr := call(t, cs, "run_start", map[string]any{"persona": "Bea", "story": "clear-done"})
	if isErr || !strings.Contains(out, `"id"`) {
		t.Fatalf("run_start: %s", out)
	}
	if out, _ := call(t, cs, "runs_list", map[string]any{}); !strings.Contains(out, "Bea") {
		t.Fatalf("runs_list: %s", out)
	}
	if out, isErr := call(t, cs, "persona_remove", map[string]any{"name": "Bea"}); isErr {
		t.Fatalf("persona_remove: %s", out)
	}
	if _, _, ok := savedProject(t, d).Persona("Bea"); ok {
		t.Fatal("Bea still there")
	}
	// The audit names the assistant.
	if out, _ := call(t, cs, "audit", map[string]any{}); !strings.Contains(out, `"assistant"`) {
		t.Fatalf("audit: %s", out)
	}
}

func TestHealthSaysWhatStopsRuns(t *testing.T) {
	_, cs := connect(t)
	out, isErr := call(t, cs, "health", map[string]any{})
	var rep struct {
		Ready bool `json:"ready"`
		Items []struct {
			Check, State string
		} `json:"items"`
	}
	if isErr || json.Unmarshal([]byte(out), &rep) != nil || len(rep.Items) == 0 {
		t.Fatalf("health: %v %s", isErr, out)
	}
	seen := map[string]string{}
	for _, it := range rep.Items {
		seen[it.Check] = it.State
	}
	if seen["Project"] != "ok" || seen["Recent runs"] == "" {
		t.Fatalf("items: %+v", rep.Items)
	}
}

// An assistant hands the project's own lead a task and takes it back.
func TestLeadTaskTools(t *testing.T) {
	_, cs := connect(t)
	out, isErr := call(t, cs, "lead_task", map[string]any{"text": "check the new tax checker"})
	if isErr || !strings.Contains(out, `"state":"open"`) {
		t.Fatalf("lead_task: %v %s", isErr, out)
	}
	var tk struct{ ID int64 }
	if err := json.Unmarshal([]byte(out), &tk); err != nil || tk.ID == 0 {
		t.Fatalf("task id: %v %s", err, out)
	}
	if out, isErr := call(t, cs, "lead_get", map[string]any{}); isErr || !strings.Contains(out, "check the new tax checker") {
		t.Fatalf("lead_get with no persona: %v %s", isErr, out)
	}
	if out, isErr := call(t, cs, "lead_task_cancel", map[string]any{"id": tk.ID}); isErr {
		t.Fatalf("lead_task_cancel: %s", out)
	}
	if out, isErr := call(t, cs, "lead_task", map[string]any{"text": " "}); !isErr {
		t.Fatalf("empty task accepted: %s", out)
	}
}
