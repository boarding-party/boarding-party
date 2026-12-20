package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/runs"
	"github.com/boarding-party/boardingparty/internal/store"
)

// withLead stores lead Kate, hand-made ann and Kate's children Ana and Bo.
func withLead(t *testing.T, svc *runs.Service) {
	t.Helper()
	p := project.Project{Name: "p", Sites: []string{"https://x.test"}, Roles: []project.Role{{
		Name:     "buyer",
		Personas: []project.Persona{{Name: "ann"}, {Name: "Kate", Lead: &project.Lead{CreatePersonas: true, StartRuns: true}}},
		Stories:  []project.Story{{Name: "checkout", Goal: "buy a thing"}},
	}}}
	if err := svc.Store.PutProject(p); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"Ana", "Bo"} {
		if err := svc.Store.AddChild(store.Child{Name: n, Lead: "Kate", Reason: "phones", Persona: project.Persona{Name: n},
			Stories: []project.Story{{Name: "pay", Goal: "pay"}}, Created: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Store.CreateRun(store.Run{ID: "c1", Token: "tok-c1", Persona: "Ana", Role: "Ana", Story: "pay",
		State: store.RunDone, Started: time.Now(), Chain: "c1"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Store.LogLead(store.LeadAction{Lead: "Kate", RunID: "l1", Action: "create", Subject: "Ana", Reason: "phones", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func send(t *testing.T, method, url, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestLeadsAPI(t *testing.T) {
	srv, _, svc := setupBoth(t, 1024)
	withLead(t, svc)

	var lead struct {
		Lead     project.Persona
		Usage    runs.LeadUsage
		Children []struct {
			store.Child
			Runs int `json:"runs"`
			Bugs int `json:"bugs"`
		}
		Log []store.LeadAction
	}
	resp := send(t, "GET", srv.URL+"/api/leads/Kate", "")
	if resp.StatusCode != 200 {
		t.Fatalf("get lead %d", resp.StatusCode)
	}
	json.NewDecoder(resp.Body).Decode(&lead)
	if lead.Lead.Name != "Kate" || len(lead.Children) != 2 || lead.Children[0].Name != "Ana" || lead.Children[0].Runs != 1 ||
		lead.Usage.Runs != 1 || len(lead.Log) != 1 || lead.Log[0].Subject != "Ana" {
		t.Fatalf("lead %+v", lead)
	}
	if code := send(t, "GET", srv.URL+"/api/leads/ann", "").StatusCode; code != 404 {
		t.Fatalf("non-lead %d", code)
	}

	if code := send(t, "POST", srv.URL+"/api/leads/Kate/wake", "").StatusCode; code != 202 {
		t.Fatalf("wake %d", code)
	}
	if code := send(t, "POST", srv.URL+"/api/leads/Kate/wake", "").StatusCode; code != 409 {
		t.Fatalf("second wake %d", code)
	}
	if code := send(t, "POST", srv.URL+"/api/leads/ann/wake", "").StatusCode; code != 404 {
		t.Fatalf("wake non-lead %d", code)
	}

	if code := send(t, "PUT", srv.URL+"/api/children/Ana", `{"persona":{"profile":{"device":"toaster"}},"stories":[{"name":"pay","goal":"g"}]}`).StatusCode; code != 400 {
		t.Fatalf("bad adopt %d", code)
	}
	if code := send(t, "PUT", srv.URL+"/api/children/Ana", `{"persona":{"traits":["phone"]},"stories":[{"name":"pay","goal":"pay twice"}]}`).StatusCode; code != 204 {
		t.Fatalf("adopt %d", code)
	}
	if code := send(t, "PUT", srv.URL+"/api/children/Ana", `{"persona":{},"stories":[]}`).StatusCode; code != 404 {
		t.Fatalf("adopt unknown %d", code)
	}
	if code := send(t, "DELETE", srv.URL+"/api/children/Bo", "").StatusCode; code != 204 {
		t.Fatalf("delete %d", code)
	}
	if code := send(t, "DELETE", srv.URL+"/api/children/Bo", "").StatusCode; code != 404 {
		t.Fatalf("delete unknown %d", code)
	}
	raw, _ := svc.Store.RawProject()
	if st, ok := raw.FindStory("Ana", "pay"); !ok || st.Goal != "pay twice" {
		t.Fatal("adopted child not in the project file")
	}
}

func TestGetProjectIsRaw(t *testing.T) {
	srv, _, svc := setupBoth(t, 1024)
	withLead(t, svc)
	var p project.Project
	json.NewDecoder(send(t, "GET", srv.URL+"/api/project", "").Body).Decode(&p)
	if _, ok := p.Role("Ana"); ok || len(p.Roles) != 1 {
		t.Fatalf("project shows children: %+v", p.Roles)
	}
}

func TestSaveProjectChildNameIs400(t *testing.T) {
	srv, _, svc := setupBoth(t, 1024)
	withLead(t, svc)
	body := `{"name":"p","sites":["https://x.test"],"roles":[{"name":"buyer","personas":[{"name":"Ana"}],"stories":[]}]}`
	if code := send(t, "PUT", srv.URL+"/api/project", body).StatusCode; code != 400 {
		t.Fatalf("code %d", code)
	}
}

func TestStartRunOverLeadBudgetIs409(t *testing.T) {
	srv, _, svc := setupBoth(t, 1024)
	withLead(t, svc)
	p, _ := svc.Store.RawProject()
	p.Roles[0].Personas[1].Lead.DailyRuns = 1 // Ana's run today uses it
	if err := svc.Store.PutProject(p); err != nil {
		t.Fatal(err)
	}
	resp := do(t, "POST", srv.URL+"/api/runs", `{"persona":"Ana","story":"pay"}`)
	if resp.StatusCode != 409 {
		t.Fatalf("code %d", resp.StatusCode)
	}
}

func TestLeadPageShowsLoginWait(t *testing.T) {
	srv, _, svc := setupBoth(t, 1024)
	withLead(t, svc)
	if err := svc.Store.CreateRun(store.Run{ID: "c2", Token: "tok-c2", Persona: "Bo", Role: "Bo", Story: "pay",
		State: store.RunRunning, Started: time.Now().Add(time.Second), Chain: "c2"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := svc.Store.FinishRunWaiting("c2", "needs admin", time.Now(), store.Wait{Kind: "login", Login: "admin", Deadline: time.Now().Add(time.Hour)}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	var lead struct {
		Children []struct {
			Name      string
			LoginWait string `json:"loginWait"`
			LoginRun  string `json:"loginRun"`
		}
	}
	json.NewDecoder(send(t, "GET", srv.URL+"/api/leads/Kate", "").Body).Decode(&lead)
	if len(lead.Children) != 2 || lead.Children[0].LoginWait != "" || lead.Children[1].LoginWait != "admin" || lead.Children[1].LoginRun != "c2" {
		t.Fatalf("children %+v", lead.Children)
	}
}

func TestLeadAskAndRaise(t *testing.T) {
	srv, _, svc := setupBoth(t, 1024)
	withLead(t, svc)
	if err := svc.LogAsk("Kate", "l2", runs.Ask{Limit: runs.AskChildren, To: 8}, "a venue persona", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var lead struct {
		Ask *struct {
			Limit  string
			To     float64
			Now    float64
			Reason string
			RunID  string `json:"runId"`
		}
	}
	json.NewDecoder(send(t, "GET", srv.URL+"/api/leads/Kate", "").Body).Decode(&lead)
	if a := lead.Ask; a == nil || a.Limit != "maxChildren" || a.To != 8 || a.Now != 6 || a.Reason != "a venue persona" || a.RunID != "l2" {
		t.Fatalf("ask %+v", lead.Ask)
	}
	if code := send(t, "POST", srv.URL+"/api/leads/Kate/raise", `{"limit":"maxChildren","to":5}`).StatusCode; code != 400 {
		t.Fatalf("lower raise %d", code)
	}
	if code := send(t, "POST", srv.URL+"/api/leads/ann/raise", `{"limit":"maxChildren","to":8}`).StatusCode; code != 400 {
		t.Fatalf("raise non-lead %d", code)
	}
	if code := send(t, "POST", srv.URL+"/api/leads/Kate/raise", `{"limit":"maxChildren","to":8}`).StatusCode; code != 204 {
		t.Fatalf("raise %d", code)
	}
	p, _ := svc.Store.RawProject()
	if pe, _, _ := p.Persona("Kate"); pe.Lead.MaxChildren != 8 {
		t.Fatalf("maxChildren %d", pe.Lead.MaxChildren)
	}
	lead.Ask = nil
	json.NewDecoder(send(t, "GET", srv.URL+"/api/leads/Kate", "").Body).Decode(&lead)
	if lead.Ask != nil {
		t.Fatalf("met ask shown: %+v", lead.Ask)
	}
}

func TestLeadDeclineAsk(t *testing.T) {
	srv, _, svc := setupBoth(t, 1024)
	withLead(t, svc)
	if code := send(t, "POST", srv.URL+"/api/leads/Kate/decline", `{"limit":"maxChildren"}`).StatusCode; code != 400 {
		t.Fatalf("decline with no ask %d", code)
	}
	if err := svc.LogAsk("Kate", "l2", runs.Ask{Limit: runs.AskChildren, To: 8}, "a venue persona", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if code := send(t, "POST", srv.URL+"/api/leads/Kate/decline", `{"limit":"maxChildren"}`).StatusCode; code != 204 {
		t.Fatalf("decline %d", code)
	}
	var lead struct {
		Ask *runs.OpenAsk
		Log []struct{ Action, Subject string }
	}
	json.NewDecoder(send(t, "GET", srv.URL+"/api/leads/Kate", "").Body).Decode(&lead)
	if lead.Ask != nil {
		t.Fatalf("declined ask shown: %+v", lead.Ask)
	}
	if len(lead.Log) == 0 || lead.Log[0].Action != "decline" || lead.Log[0].Subject != "maxChildren 6" {
		t.Fatalf("log %+v", lead.Log)
	}
	p, _ := svc.Store.RawProject()
	if pe, _, _ := p.Persona("Kate"); pe.Lead.Children() != 6 {
		t.Fatalf("maxChildren changed to %d", pe.Lead.Children())
	}
}

// The project's own lead takes tasks from the board: add, list, cancel.
func TestLeadTasksAPI(t *testing.T) {
	srv, _, svc := setupBoth(t, 1024)
	withLead(t, svc)

	req, _ := http.NewRequest("POST", srv.URL+"/api/lead/tasks", strings.NewReader(`{"text":"check the new tax checker"}`))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-BP-Actor", "ann@x.test")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var tk store.LeadTask
	json.NewDecoder(resp.Body).Decode(&tk)
	if resp.StatusCode != 201 || tk.ID == 0 || tk.State != store.TaskOpen || tk.By != "ann@x.test" {
		t.Fatalf("add %d %+v", resp.StatusCode, tk)
	}
	if code := send(t, "POST", srv.URL+"/api/lead/tasks", `{"text":"  "}`).StatusCode; code != 400 {
		t.Fatalf("empty task %d", code)
	}

	var lead struct {
		Builtin     bool `json:"builtin"`
		MaxSessions int  `json:"maxSessions"`
		Tasks       []store.LeadTask
		Children    []any
	}
	resp = send(t, "GET", srv.URL+"/api/leads/"+project.BuiltinLead, "")
	if resp.StatusCode != 200 {
		t.Fatalf("get the built-in lead %d", resp.StatusCode)
	}
	json.NewDecoder(resp.Body).Decode(&lead)
	if !lead.Builtin || lead.MaxSessions < 2 || len(lead.Tasks) != 1 || lead.Tasks[0].Text != "check the new tax checker" || lead.Children == nil {
		t.Fatalf("lead %+v", lead)
	}
	// A hand-made lead has no tasks.
	var kate map[string]any
	json.NewDecoder(send(t, "GET", srv.URL+"/api/leads/Kate", "").Body).Decode(&kate)
	if _, has := kate["tasks"]; has || kate["builtin"] == true {
		t.Fatalf("Kate %+v", kate)
	}
	// The built-in lead wakes for tasks, not by hand.
	if code := send(t, "POST", srv.URL+"/api/leads/"+project.BuiltinLead+"/wake", "").StatusCode; code != 400 {
		t.Fatalf("wake by hand %d", code)
	}

	id := strings.TrimSpace(string(mustJSON(t, tk.ID)))
	if code := send(t, "DELETE", srv.URL+"/api/lead/tasks/"+id, "").StatusCode; code != 204 {
		t.Fatalf("cancel %d", code)
	}
	if code := send(t, "DELETE", srv.URL+"/api/lead/tasks/"+id, "").StatusCode; code != 404 {
		t.Fatalf("cancel twice %d", code)
	}
	if code := send(t, "DELETE", srv.URL+"/api/lead/tasks/nope", "").StatusCode; code != 404 {
		t.Fatalf("bad id %d", code)
	}
	if got, _ := svc.Store.LeadTask(tk.ID); got.State != store.TaskCancelled {
		t.Fatalf("task %+v", got)
	}
	as, err := svc.Store.AuditLog(10)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, a := range as {
		seen[a.Action] = true
	}
	if !seen["lead.task"] || !seen["lead.task.cancel"] {
		t.Fatalf("audit %+v", as)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
