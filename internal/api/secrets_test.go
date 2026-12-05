package api

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/boarding-party/boardingparty/internal/project"
)

func TestWorkerSecrets(t *testing.T) {
	srv, wsrv, svc := setupBoth(t, 0)
	run := startRun(t, srv, svc)
	get := func(path string) (int, string, string) {
		resp, err := http.Get(wsrv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.TrimSpace(string(b)), resp.Header.Get("Cache-Control")
	}
	if code, b, _ := get("/secrets/" + run.Token); code != 200 || b != "{}" {
		t.Fatalf("no login: %d %q", code, b)
	}
	p, err := svc.Store.RawProject()
	if err != nil {
		t.Fatal(err)
	}
	p.Logins = []project.Login{{Kind: "admin", Username: "ops@x.test", Password: `pa"ss\word`}}
	p.Roles[0].Personas[0].Login = "admin"
	if err := svc.Store.PutProject(p); err != nil {
		t.Fatal(err)
	}
	code, b, cache := get("/secrets/" + run.Token)
	if code != 200 || b != `{"BP_LOGIN_PASSWORD":"pa\"ss\\word"}` || cache != "no-store" {
		t.Fatalf("login: %d %q cache %q", code, b, cache)
	}
	if code, _, _ := get("/secrets/deadbeef"); code != 404 {
		t.Errorf("unknown token: %d", code)
	}
}

func TestUploadsAreScrubbedOfTheLoginPassword(t *testing.T) {
	srv, wsrv, svc := setupBoth(t, 1<<20)
	run := startRun(t, srv, svc)
	p, err := svc.Store.RawProject()
	if err != nil {
		t.Fatal(err)
	}
	p.Logins = []project.Login{{Kind: "admin", Username: "ops@x.test", Password: "Owner&Pw1"}}
	p.Roles[0].Personas[0].Login = "admin"
	if err := svc.Store.PutProject(p); err != nil {
		t.Fatal(err)
	}
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w, _ := zw.Create("trace.trace")
	io.WriteString(w, `{"method":"fill","value":"Owner&Pw1"} body=Owner%26Pw1`)
	zw.Close()
	for name, body := range map[string][]byte{"trace.zip": zbuf.Bytes(), "notes.txt": []byte("typed Owner&Pw1")} {
		req, _ := http.NewRequest("PUT", wsrv.URL+"/artifacts/"+run.Token+"/"+name, bytes.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 201 {
			t.Fatalf("%s: %d", name, resp.StatusCode)
		}
	}
	rc, err := svc.Artifacts.Open(run.ID, "notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "typed BP_LOGIN_PASSWORD" {
		t.Errorf("notes: %q", b)
	}
	rc, err = svc.Artifacts.Open(run.ID, "trace.zip")
	if err != nil {
		t.Fatal(err)
	}
	zb, _ := io.ReadAll(rc)
	rc.Close()
	zr, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
	if err != nil {
		t.Fatal(err)
	}
	f, _ := zr.File[0].Open()
	tb, _ := io.ReadAll(f)
	if strings.Contains(string(tb), "Pw1") {
		t.Errorf("trace leaks: %s", tb)
	}
}

func TestWorkerSecretsCarryTheSiteBasicAuth(t *testing.T) {
	srv, wsrv, svc := setupBoth(t, 1<<20)
	run := startRun(t, srv, svc)
	p, err := svc.Store.RawProject()
	if err != nil {
		t.Fatal(err)
	}
	p.SiteAuth = &project.SiteAuth{Site: p.Sites[0], Username: "gate", Password: "Gate&Pw9"}
	if err := svc.Store.PutProject(p); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(wsrv.URL + "/secrets/" + run.Token)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		HTTPCredentials *project.HTTPCredentials `json:"httpCredentials"`
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	err = json.Unmarshal(raw, &got)
	header := base64.StdEncoding.EncodeToString([]byte("gate:Gate&Pw9"))
	// Only as httpCredentials: never a secret the agent's typing swaps in.
	if strings.Contains(string(raw), "BP_SITE") {
		t.Fatalf("the site password is a typeable secret: %s", raw)
	}
	if err != nil || got.HTTPCredentials == nil ||
		got.HTTPCredentials.Username != "gate" || got.HTTPCredentials.Password != "Gate&Pw9" || got.HTTPCredentials.Origin == "" {
		t.Fatalf("secrets: %+v %v", got, err)
	}
	// The trace records the Authorization header the browser sent.
	body := "Authorization: Basic " + header + " typed Gate&Pw9"
	req, _ := http.NewRequest("PUT", wsrv.URL+"/artifacts/"+run.Token+"/notes.txt", strings.NewReader(body))
	if resp, err = http.DefaultClient.Do(req); err != nil || resp.StatusCode != 201 {
		t.Fatalf("upload: %v %v", resp, err)
	}
	resp.Body.Close()
	rc, err := svc.Artifacts.Open(run.ID, "notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "Authorization: Basic BP_SITE_AUTH typed BP_SITE_PASSWORD" {
		t.Errorf("notes: %q", b)
	}
}
