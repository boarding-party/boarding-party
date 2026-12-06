package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/devdirector"
)

func TestBridgeCarriesMessages(t *testing.T) {
	var seen []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Clone())
		b, _ := io.ReadAll(r.Body)
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		json.Unmarshal(b, &m)
		switch {
		case r.URL.Path != "/mcp":
			http.NotFound(w, r)
		case m.ID == nil:
			w.WriteHeader(http.StatusAccepted)
		case m.Method == "initialize":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(m.ID)+`,
				"result":{"protocolVersion":"2025-06-18"}}`)
		case m.Method == "boom":
			http.Error(w, "unauthorised", http.StatusUnauthorized)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":"+string(m.ID)+",\"result\":{}}\n\n")
		}
	}))
	defer srv.Close()
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		``,
		`{"jsonrpc":"2.0","id":"two","method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"boom"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	connect := func(context.Context) (string, func(), error) { return srv.URL, func() {}, nil }
	if err := serveBridge(context.Background(), strings.NewReader(in), &out, connect, "tok"); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines: %q", len(lines), out.String())
	}
	if lines[0] != `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}` {
		t.Errorf("initialize: %s", lines[0])
	}
	if lines[1] != `{"jsonrpc":"2.0","id":"two","result":{}}` {
		t.Errorf("event stream: %s", lines[1])
	}
	if !strings.Contains(lines[2], `"id":3`) || !strings.Contains(lines[2], `"error"`) || !strings.Contains(lines[2], "unauthorised") {
		t.Errorf("error: %s", lines[2])
	}
	for i, h := range seen {
		if h.Get("Authorization") != "Bearer tok" || !strings.Contains(h.Get("Accept"), "text/event-stream") {
			t.Errorf("request %d headers: %v", i, h)
		}
	}
	if seen[0].Get("Mcp-Protocol-Version") != "" || seen[1].Get("Mcp-Protocol-Version") != "2025-06-18" {
		t.Errorf("protocol version: %q then %q", seen[0].Get("Mcp-Protocol-Version"), seen[1].Get("Mcp-Protocol-Version"))
	}
}

func TestBridgeReconnectsWhenTheForwardDrops(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer ok.Close()
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	n := 0
	connect := func(context.Context) (string, func(), error) {
		n++
		if n == 1 {
			return deadURL, func() {}, nil
		}
		return ok.URL, func() {}, nil
	}
	var out bytes.Buffer
	if err := serveBridge(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), &out, connect, "tok"); err != nil {
		t.Fatal(err)
	}
	if n != 2 || strings.TrimSpace(out.String()) != `{"jsonrpc":"2.0","id":1,"result":{}}` {
		t.Fatalf("connects %d, out %q", n, out.String())
	}
}

func TestMCPNeedsANamespace(t *testing.T) {
	root := NewRoot()
	root.SetArgs([]string{"mcp"})
	root.SetIn(strings.NewReader(""))
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "-n") {
		t.Fatalf("err = %v", err)
	}
}

func TestBridgeReachesTheDirectorsMCP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d, err := devdirector.Start(ctx, devdirector.SampleProject(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"project_get","arguments":{}}}
`
	var out bytes.Buffer
	connect := func(context.Context) (string, func(), error) { return d.Base, func() {}, nil }
	if err := serveBridge(ctx, strings.NewReader(in), &out, connect, d.Token); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"protocolVersion"`) || !strings.Contains(lines[1], "todomvc") {
		t.Fatalf("out: %s", out.String())
	}
}
