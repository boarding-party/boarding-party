// Package board serves the boardingparty UI on localhost and proxies its API
// calls to the director.
//
// The server fronts the director's admin API, so every request is checked:
// the Host header must name this server (DNS-rebinding guard), the browser
// must hold the session cookie, which it gets once by opening a single-use
// launch link (?key=), and state-changing requests must not come from
// another site.
package board

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed ui
var embedded embed.FS

// UI returns the embedded single-page app.
func UI() (fs.FS, error) { return fs.Sub(embedded, "ui") }

// NewToken returns 32 random bytes, hex-encoded.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// CookieName is per port: cookies aren't port-scoped, so two boards open at
// once would otherwise overwrite each other's session.
func CookieName(port int) string { return "bp_board_" + strconv.Itoa(port) }

// DefaultLinkTTL is how long a launch link stays valid if nobody opens it.
const DefaultLinkTTL = 10 * time.Minute

// CSP allows only this origin, plus the UI's web fonts.
const CSP = "default-src 'self'; img-src 'self' data:; media-src 'self' blob:; " +
	"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; font-src 'self' https://fonts.gstatic.com; " +
	"frame-ancestors 'none'"

// SecurityHeaders sets the headers every response carries.
func SecurityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", CSP)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
}

// Config is what the handler needs.
type Config struct {
	Port    int              // the port the server listens on, for the Host and Origin checks
	Proxy   http.Handler     // the director, for every path: it serves the UI and the API
	LinkTTL time.Duration    // default DefaultLinkTTL
	Now     func() time.Time // default time.Now
	// Target is where the CLI reaches the director, served at TargetPath so
	// the board can show the line that connects an AI assistant. Optional.
	Target *Target
	// Remove deletes the project from its cluster (install.Leave with the
	// CLI's credentials), writing progress to out. Offered at RemovePath
	// when set with a Target; the board asks for the namespace typed back.
	Remove func(ctx context.Context, out io.Writer) error
}

// Target is a director's kubeconfig context and namespace.
type Target struct {
	Context   string `json:"context"`
	Namespace string `json:"namespace"`
}

// TargetPath is where the board server answers with its Target, beside the
// director's own paths (never under /api). RemovePath takes a POST of
// {"confirm": "<namespace>"} and streams the deletion, ending with
// RemoveDone on success.
const (
	TargetPath = "board-target.json"
	RemovePath = "board-remove"
	RemoveDone = "✓ project deleted"
)

// Handler is the guarded board server.
type Handler struct {
	cfg     Config
	hosts   map[string]bool
	origins map[string]bool
	cookie  string
	session string // the cookie value; never printed, never in a URL

	mu       sync.Mutex
	nonce    string // current launch key; "" once used
	removing sync.Mutex
	expires  time.Time
}

// NewHandler returns the guarded handler: /api/* goes to cfg.Proxy, the rest
// is the UI with index.html as the fallback for client-side routes. Call
// NewLink for the key to put in the printed URL.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.LinkTTL <= 0 {
		cfg.LinkTTL = DefaultLinkTTL
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	session, err := NewToken()
	if err != nil {
		return nil, err
	}
	p := strconv.Itoa(cfg.Port)
	return &Handler{
		cfg:     cfg,
		hosts:   map[string]bool{"127.0.0.1:" + p: true, "localhost:" + p: true},
		origins: map[string]bool{"http://127.0.0.1:" + p: true, "http://localhost:" + p: true},
		cookie:  CookieName(cfg.Port),
		session: session,
	}, nil
}

// NewLink issues a fresh single-use launch key, valid for LinkTTL, and
// invalidates any earlier one that hasn't been used.
func (h *Handler) NewLink() (string, error) {
	n, err := NewToken()
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	h.nonce, h.expires = n, h.cfg.Now().Add(h.cfg.LinkTTL)
	h.mu.Unlock()
	return n, nil
}

// redeem consumes the launch key if it matches and hasn't expired.
func (h *Handler) redeem(key string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.nonce == "" || !h.cfg.Now().Before(h.expires) {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(key), []byte(h.nonce)) != 1 {
		return false
	}
	h.nonce = ""
	return true
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	SecurityHeaders(w.Header())
	if !h.hosts[strings.ToLower(r.Host)] {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	signedIn := h.hasSession(r)
	if r.URL.Query().Has("key") {
		h.login(w, r, signedIn)
		return
	}
	if !signedIn {
		http.Error(w, "unauthorised: open the link boardingparty board printed", http.StatusUnauthorized)
		return
	}
	if !safeMethod(r.Method) && h.crossSite(r) {
		http.Error(w, "forbidden: cross-site request", http.StatusForbidden)
		return
	}
	if h.cfg.Target != nil && r.URL.Path == "/"+TargetPath && safeMethod(r.Method) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(struct {
			Target
			CanRemove bool `json:"canRemove,omitempty"`
		}{*h.cfg.Target, h.cfg.Remove != nil})
		return
	}
	if r.URL.Path == "/"+RemovePath && r.Method == http.MethodPost && h.cfg.Remove != nil && h.cfg.Target != nil {
		h.remove(w, r)
		return
	}
	// The director serves the UI and the API; the proxy sets the headers on
	// its responses, so clear ours to avoid doubling them.
	for k := range w.Header() {
		w.Header().Del(k)
	}
	h.cfg.Proxy.ServeHTTP(w, r)
}

// remove deletes the project once the namespace is typed back. The work
// goes on if the tab closes; one deletion at a time.
func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		http.Error(w, "content type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in); err != nil || strings.TrimSpace(in.Confirm) != h.cfg.Target.Namespace {
		http.Error(w, "type the project's namespace to confirm", http.StatusBadRequest)
		return
	}
	if !h.removing.TryLock() {
		http.Error(w, "the project is already being deleted", http.StatusConflict)
		return
	}
	defer h.removing.Unlock()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	out := &flushWriter{w: w}
	if err := h.cfg.Remove(context.WithoutCancel(r.Context()), out); err != nil {
		fmt.Fprintf(out, "✗ %s\n", err)
		return
	}
	fmt.Fprintln(out, RemoveDone)
}

// flushWriter sends each write to the browser as it happens; a closed tab
// only stops the writes.
type flushWriter struct {
	w    http.ResponseWriter
	gone bool
}

func (f *flushWriter) Write(p []byte) (int, error) {
	if !f.gone {
		if _, err := f.w.Write(p); err != nil {
			f.gone = true
		} else if fl, ok := f.w.(http.Flusher); ok {
			fl.Flush()
		}
	}
	return len(p), nil
}

func (h *Handler) hasSession(r *http.Request) bool {
	c, err := r.Cookie(h.cookie)
	return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(h.session)) == 1
}

// login trades the launch key for the session cookie and redirects to the
// same URL without the key, so it doesn't stay in the address bar. A browser
// that already has the session (a reload of the link) is just redirected.
func (h *Handler) login(w http.ResponseWriter, r *http.Request, signedIn bool) {
	q := r.URL.Query()
	if !signedIn {
		if !h.redeem(q.Get("key")) {
			http.Error(w, "unauthorised: this link was already used or has expired; press Enter in the terminal running boardingparty board for a new one", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name: h.cookie, Value: h.session, Path: "/",
			HttpOnly: true, SameSite: http.SameSiteStrictMode,
		})
	}
	q.Del("key")
	loc := r.URL.EscapedPath()
	if loc == "" || !strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//") {
		loc = "/" // never an open redirect
	}
	if enc := q.Encode(); enc != "" {
		loc += "?" + enc
	}
	w.Header().Set("Location", loc)
	w.WriteHeader(http.StatusSeeOther)
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// crossSite reports whether the browser says the request came from another
// origin. Requests without either header (curl, old browsers) pass: they
// still need the cookie, which SameSite=Strict keeps off cross-site requests.
func (h *Handler) crossSite(r *http.Request) bool {
	if s := r.Header.Get("Sec-Fetch-Site"); s != "" && s != "same-origin" && s != "none" {
		return true
	}
	if o := r.Header.Get("Origin"); o != "" && !h.origins[strings.ToLower(o)] {
		return true
	}
	return false
}

// static serves a UI file, or index.html for any path that isn't one.
// Static serves the board's files: GET and HEAD only, with index.html for
// any path that isn't a file (the app routes with #/...).
func Static(ui fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveStatic(ui, w, r) })
}

func serveStatic(ui fs.FS, w http.ResponseWriter, r *http.Request) {
	if !safeMethod(r.Method) {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name != "" && serveFile(ui, w, r, name) {
		return
	}
	// The browser resolves the UI's relative URLs against this path's
	// directory, as it sees it: count the escaped path's slashes.
	depth := strings.Count(r.URL.EscapedPath(), "/") - 1
	if depth <= 0 {
		serveFile(ui, w, r, "index.html")
		return
	}
	page, err := fs.ReadFile(ui, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	base := `<head>` + "\n" + `<base href="` + strings.Repeat("../", depth) + `">`
	page = bytes.Replace(page, []byte("<head>"), []byte(base), 1)
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(page))
}

func serveFile(ui fs.FS, w http.ResponseWriter, r *http.Request, name string) bool {
	f, err := ui.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return false
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		return false
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, time.Time{}, rs)
	return true
}
