package runs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/boarding-party/boardingparty/internal/artifacts"
	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/redact"
	"github.com/boarding-party/boardingparty/internal/store"
)

// An API check is the director reading one of the project's APIs for a run
// (project.API): the persona asks, the director calls with the key and hands
// back the answer. The key stays here, and the run's pod never reaches the
// API's host.

// APIChecksName is the artifact that lists a run's API checks.
const APIChecksName = "api-checks.json"

// API check limits.
const (
	maxAPIBody = 32 << 10 // what of an answer goes back to the run
	maxAPIPath = 2000
	// maxAPIPathShown is how much of a path the list of checks keeps.
	maxAPIPathShown = 300
	maxAPICalls     = 20 // per run
	apiTimeout      = 20 * time.Second
)

// APIResponse is an API's answer as the run gets it.
type APIResponse struct {
	Status      int    `json:"status"`
	ContentType string `json:"contentType,omitempty"`
	Body        string `json:"body"`
	// Truncated says the answer was longer than what came back.
	Truncated bool `json:"truncated,omitempty"`
}

// APICheck is one call as the run page shows it. The answer is not kept.
type APICheck struct {
	At     time.Time `json:"at"`
	API    string    `json:"api"`
	Path   string    `json:"path"`
	Status int       `json:"status,omitempty"`
	Bytes  int       `json:"bytes,omitempty"`
	Error  string    `json:"error,omitempty"`
}

var apiMu sync.Mutex // guards each read-then-write of a list of checks; never held during a call

// APIGet reads path under the named API for the AI run holding token. path
// starts with a slash and may carry a query; it can't leave the API's URL.
func (s *Service) APIGet(ctx context.Context, token, name, path string, now time.Time) (APIResponse, error) {
	r, err := s.Active(token)
	if err != nil {
		return APIResponse{}, err
	}
	if r.Kind == store.RunReplay {
		return APIResponse{}, ErrNotActive // journey code holds a replay's token
	}
	p, err := s.Store.Project()
	if err != nil {
		return APIResponse{}, err
	}
	a, ok := p.APINamed(name)
	if !ok {
		return APIResponse{}, fmt.Errorf("the project has no API named %q", name)
	}
	target, err := apiTarget(a, path)
	if err != nil {
		return APIResponse{}, err
	}
	check := APICheck{At: now.UTC(), API: a.Name, Path: path}
	if len(check.Path) > maxAPIPathShown {
		check.Path = strings.ToValidUTF8(check.Path[:maxAPIPathShown], "") + "…"
	}
	// The call takes its place in the run's list first, so calls made at
	// once can't pass the limit; the lock is not held while the API answers.
	slot, err := s.editAPIChecks(r.ID, func(done []APICheck) ([]APICheck, error) {
		if len(done) >= maxAPICalls {
			return nil, fmt.Errorf("a run makes at most %d API checks", maxAPICalls)
		}
		return append(done, check), nil
	})
	if err != nil {
		return APIResponse{}, err
	}
	res, callErr := s.apiCall(ctx, a, target, p.ScrubSecrets(r.Persona))
	if callErr != nil {
		check.Error = callErr.Error()
	} else {
		check.Status, check.Bytes = res.Status, len(res.Body)
	}
	if _, err := s.editAPIChecks(r.ID, func(done []APICheck) ([]APICheck, error) {
		if slot-1 < len(done) {
			done[slot-1] = check
		}
		return done, nil
	}); err != nil {
		return APIResponse{}, err
	}
	return res, callErr
}

// editAPIChecks changes the run's list of checks under the lock and returns
// its new length.
func (s *Service) editAPIChecks(runID string, edit func([]APICheck) ([]APICheck, error)) (int, error) {
	apiMu.Lock()
	defer apiMu.Unlock()
	done, err := s.APIChecks(runID)
	if err != nil {
		return 0, err
	}
	if done, err = edit(done); err != nil {
		return 0, err
	}
	b, err := json.Marshal(done)
	if err != nil {
		return 0, err
	}
	_, err = s.Artifacts.Put(runID, APIChecksName, bytes.NewReader(b))
	return len(done), err
}

// apiCall makes the request and returns the answer with every secret
// swapped for its name, cut to maxAPIBody.
func (s *Service) apiCall(ctx context.Context, a project.API, target string, secrets map[string]string) (APIResponse, error) {
	scrub := func(v string) string { return string(redact.Bytes([]byte(v), secrets)) }
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return APIResponse{}, errors.New("the path is not a valid address")
	}
	req.Header.Set("Accept", "application/json, text/plain;q=0.8, */*;q=0.1")
	req.Header.Set("User-Agent", "boardingparty-api-check")
	if a.Key != "" {
		req.Header.Set(a.Header, a.Key)
	}
	c := s.APIClient
	if c == nil {
		c = defaultAPIClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return APIResponse{}, fmt.Errorf("the call failed: %s", scrub(err.Error()))
	}
	defer resp.Body.Close()
	// Read past the cut, so a secret lying across it is still swapped whole.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIBody+2*project.MaxAPIKey+1))
	if err != nil && len(raw) == 0 {
		return APIResponse{}, fmt.Errorf("the answer could not be read: %s", scrub(err.Error()))
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return APIResponse{}, fmt.Errorf("the answer (HTTP %d) is not text", resp.StatusCode)
	}
	body := strings.ToValidUTF8(scrub(string(raw)), "")
	out := APIResponse{Status: resp.StatusCode, ContentType: mediaType(resp.Header.Get("Content-Type"))}
	if len(body) > maxAPIBody {
		body, out.Truncated = strings.ToValidUTF8(body[:maxAPIBody], ""), true
	}
	out.Body = body
	return out, nil
}

func mediaType(ct string) string {
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	if ct = strings.TrimSpace(ct); len(ct) > 100 {
		return ""
	}
	return ct
}

// apiTarget builds the address of a call: the API's URL, then path. It
// refuses any path that could leave the URL: another host, a step up, or a
// spelling that servers read differently from this check.
func apiTarget(a project.API, path string) (string, error) {
	bad := errors.New(`path must start with "/" and stay under the API's URL, such as /items/42?fields=price`)
	if len(path) > maxAPIPath || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
		strings.ContainsAny(path, "\\#") || strings.IndexFunc(path, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return "", bad
	}
	ref, err := url.Parse(path)
	if err != nil || ref.Scheme != "" || ref.Host != "" || ref.User != nil || ref.Opaque != "" {
		return "", bad
	}
	// ref.Path is decoded once: %2e%2e is ".." here. A "%" still in it is a
	// second layer of encoding, which some servers decode again.
	if strings.Contains(ref.Path, "%") {
		return "", bad
	}
	for _, seg := range strings.Split(ref.Path, "/") {
		// Some servers drop a ";parameter" before they resolve dots.
		name, _, _ := strings.Cut(seg, ";")
		if name == ".." || name == "." || strings.ContainsAny(seg, "/\\") {
			return "", bad
		}
	}
	base, err := url.Parse(a.URL)
	if err != nil {
		return "", bad
	}
	u, err := url.Parse(a.URL + ref.EscapedPath())
	if err != nil || u.Scheme != "https" || u.Host != base.Host || !strings.HasPrefix(u.Path, base.Path+"/") {
		return "", bad
	}
	u.RawQuery = ref.RawQuery
	return u.String(), nil
}

// APIChecks returns the API checks the run made, oldest first.
func (s *Service) APIChecks(runID string) ([]APICheck, error) {
	rc, err := s.Artifacts.Open(runID, APIChecksName)
	if errors.Is(err, artifacts.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var c []APICheck
	if err := json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&c); err != nil {
		return nil, err
	}
	return c, nil
}

var defaultAPIClient = safeAPIClient()

// safeAPIClient is the client API checks go out on. It talks to public
// addresses on the https port only, straight (no proxy), and follows no
// redirect: the next address would get the key.
func safeAPIClient() *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: publicDial}
	return &http.Client{
		Timeout:       apiTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second, MaxResponseHeaderBytes: 64 << 10, DisableKeepAlives: true},
	}
}

// notPublic are address ranges that are not the public internet and that
// netip's own checks don't name: carrier NAT, protocol and test ranges.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("2001:db8::/32"),
}

// publicDial refuses a connection to anything but a public address on port
// 443. It runs on the address actually dialled, after the name resolved, so
// a public name that points inside the cluster is refused too.
func publicDial(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("API checks: bad address %q", address)
	}
	ip := ap.Addr().Unmap()
	if ap.Port() != 443 || !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return fmt.Errorf("API checks reach public https addresses only, not %s", address)
	}
	for _, p := range notPublic {
		if p.Contains(ip) {
			return fmt.Errorf("API checks reach public https addresses only, not %s", address)
		}
	}
	return nil
}
