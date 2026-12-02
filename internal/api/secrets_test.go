package api

import (
	"archive/zip"
	"bytes"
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
