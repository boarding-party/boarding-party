// Package health says whether a project is ready to run, before money is
// spent on a run that can't work: setup, agent key, mailbox, the egress
// fence, each site as a run would reach it, and how recent runs went. It is
// read-only and free.
package health

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/store"
)

// States of a check.
const (
	OK      = "ok"
	Warn    = "warn"
	Problem = "problem"
)

// Item is one check: what was checked, how it stands, and what to do.
type Item struct {
	Check  string `json:"check"`
	State  string `json:"state"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

// Report is every check; Ready means none is a problem.
type Report struct {
	Ready   bool      `json:"ready"`
	Items   []Item    `json:"items"`
	Checked time.Time `json:"checked"`
}

// SiteResult is what a site answered a run's way in: an HTTP status, or
// the error that stopped the request.
type SiteResult struct {
	Status  int
	Refused bool // the fence's proxy refused the host
	Err     string
}

// Inputs are the facts a report is made of.
type Inputs struct {
	Project       *project.Project // nil: nothing saved yet
	AgentKeyKnown bool             // false: this director doesn't manage the key
	AgentKeySet   bool
	AgentKeyKind  string
	MailState     string // "off", "ok", "error"; "" when there is no inbox service
	MailError     string
	Fenced        bool  // false: started with --no-egress-fence
	FenceErr      error // the fence check's answer, when Fenced
	Paused        bool
	OverBudget    bool
	Runs          []store.Run // newest first
	Probe         func(ctx context.Context, site string, creds *project.HTTPCredentials) SiteResult
	Now           time.Time
}

// Check makes the report.
func Check(ctx context.Context, in Inputs) Report {
	var items []Item
	add := func(check, state, detail, fix string) {
		items = append(items, Item{Check: check, State: state, Detail: detail, Fix: fix})
	}
	p := in.Project
	switch {
	case p == nil:
		add("Project", Problem, "Nothing is saved yet.", "Finish the Set up page (the site and a few stories), or save the Project page.")
	case len(p.Roles) == 0:
		add("Project", Warn, "There are no roles or personas yet, so nothing will run.", "Finish the Set up page, or add a role with personas and stories.")
	default:
		personas, stories := 0, 0
		for _, r := range p.Roles {
			personas += len(r.Personas)
			stories += len(r.Stories)
		}
		if personas == 0 || stories == 0 {
			add("Project", Warn, fmt.Sprintf("%d roles, %d personas, %d stories: a run needs a persona and a story.", len(p.Roles), personas, stories), "Add personas and stories to a role.")
		} else {
			add("Project", OK, fmt.Sprintf("%d roles, %d personas, %d stories.", len(p.Roles), personas, stories), "")
		}
	}
	if in.AgentKeyKnown {
		if in.AgentKeySet {
			add("Agent key", OK, "Set ("+strings.ReplaceAll(in.AgentKeyKind, "-", " ")+").", "")
		} else {
			add("Agent key", Problem, "No agent key, so runs can't start.", "Set it on the Project page, under Agent key.")
		}
	}
	if in.AgentKeyKnown && in.AgentKeySet {
		if in.AgentKeyKind == "api-key" {
			add("Bug triage", OK, "New bugs get a first opinion: code, staging setup or persona mistake.", "")
		} else {
			add("Bug triage", Warn, "Bug triage needs an Anthropic API key; a Claude subscription runs the personas only.", "Set an API key on the Project page, under Agent key, to have new bugs sorted for you.")
		}
	}
	switch in.MailState {
	case "ok":
		add("Mailbox", OK, "Connected.", "")
	case "error":
		add("Mailbox", Problem, "The mailbox fails: "+in.MailError, "Check it on the Project page, under Inbox.")
	case "off":
		add("Mailbox", Warn, "No mailbox, so stories that need an email (sign-up, password reset) stop at the email step.", "Connect one on the Project page, under Inbox.")
	}
	switch {
	case !in.Fenced:
		add("Fence", Warn, "Runs are not fenced: the director was started with --no-egress-fence, so agents can reach any host.", "")
	case in.FenceErr != nil:
		add("Fence", Problem, in.FenceErr.Error(), "")
	default:
		add("Fence", OK, "Runs reach only the sites and extra hosts.", "")
	}
	if p != nil && in.Probe != nil {
		creds := p.HTTPCredentials()
		for _, site := range p.Sites {
			var c *project.HTTPCredentials
			if creds != nil && sameOrigin(site, creds.Origin) {
				c = creds
			}
			items = append(items, siteItem(site, c, in.Probe(ctx, site, c)))
		}
	}
	if in.Paused {
		add("Runs", Warn, "Runs are paused.", "Resume them from the board's header (Pause).")
	}
	if in.OverBudget {
		add("Budget", Warn, "Today's budget is spent, so new runs wait until midnight.", "Raise the daily budget on the Project page if you need more today.")
	}
	items = append(items, recentRuns(in.Runs, in.Now)...)
	r := Report{Ready: true, Items: items, Checked: in.Now}
	for _, it := range items {
		if it.State == Problem {
			r.Ready = false
		}
	}
	return r
}

func siteItem(site string, c *project.HTTPCredentials, res SiteResult) Item {
	it := Item{Check: "Site " + site}
	switch {
	case res.Refused:
		it.State, it.Detail, it.Fix = Problem, "The fence refused it, so runs can't open it.", "It should be on the allow-list once the project is saved; save the Project page again."
	case res.Err != "":
		it.State, it.Detail = Problem, "Runs can't reach it: "+res.Err
	case res.Status == http.StatusUnauthorized && c != nil:
		it.State, it.Detail, it.Fix = Problem, "The site password is wrong (the site answers 401).", "Fix the username or password in the site's row on the Project page."
	case res.Status == http.StatusUnauthorized:
		it.State, it.Detail, it.Fix = Problem, "The site asks for a username and password (401).", "Press Needs a password in the site's row on the Project page."
	case res.Status >= 500:
		it.State, it.Detail = Problem, fmt.Sprintf("The site answers %d: it is up but failing.", res.Status)
	case res.Status >= 400:
		it.State, it.Detail = Warn, fmt.Sprintf("The site answers %d at this address.", res.Status)
	default:
		it.State, it.Detail = OK, fmt.Sprintf("Reachable through the fence (%d).", res.Status)
		if c != nil {
			it.Detail = fmt.Sprintf("Reachable through the fence with the site password (%d).", res.Status)
		}
	}
	return it
}

// recentRuns flags the last day's runs that failed, got stuck or wait for
// the owner.
func recentRuns(runs []store.Run, now time.Time) []Item {
	var total, bad, waiting int
	for _, r := range runs {
		if now.Sub(r.Started) > 24*time.Hour {
			break
		}
		total++
		switch r.State {
		case store.RunFailed, store.RunStuck:
			bad++
		case store.RunWaiting:
			waiting++
		}
	}
	var out []Item
	switch {
	case total == 0:
		out = append(out, Item{Check: "Recent runs", State: OK, Detail: "No runs in the last day."})
	case bad == 0:
		out = append(out, Item{Check: "Recent runs", State: OK, Detail: fmt.Sprintf("%d runs in the last day, none failed or stuck.", total)})
	default:
		out = append(out, Item{Check: "Recent runs", State: Warn, Detail: fmt.Sprintf("%d of %d runs in the last day failed or got stuck.", bad, total), Fix: "Open them on the Runs page to see why."})
	}
	if waiting > 0 {
		out = append(out, Item{Check: "Waiting runs", State: Warn, Detail: fmt.Sprintf("%d runs wait for you, such as for a login.", waiting), Fix: "Open them on the Runs page."})
	}
	return out
}

func sameOrigin(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && ua.Scheme == ub.Scheme && strings.EqualFold(ua.Hostname(), ub.Hostname()) && port(ua) == port(ub)
}

func port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "http" {
		return "80"
	}
	return "443"
}

// Prober opens sites the way a run does: through the fence's proxy (nil
// Proxy: directly), answering the site's basic auth on its own origin only.
type Prober struct {
	Proxy   *url.URL
	Timeout time.Duration // default 10s
}

// Probe GETs site and reports how it answered.
func (pr Prober) Probe(ctx context.Context, site string, creds *project.HTTPCredentials) SiteResult {
	timeout := pr.Timeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tr := &http.Transport{Proxy: http.ProxyURL(pr.Proxy), ForceAttemptHTTP2: true}
	defer tr.CloseIdleConnections()
	if pr.Proxy == nil {
		tr.Proxy = nil
	}
	hc := &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return http.ErrUseLastResponse
		}
		// Basic auth goes to the site's own origin only, as the browser does.
		if creds != nil && sameOrigin(req.URL.String(), creds.Origin) {
			req.SetBasicAuth(creds.Username, creds.Password)
		} else {
			req.Header.Del("Authorization")
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, site, nil)
	if err != nil {
		return SiteResult{Err: "not a URL"}
	}
	req.Header.Set("User-Agent", "boardingparty-health")
	if creds != nil {
		req.SetBasicAuth(creds.Username, creds.Password)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return failure(err, creds)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	// tiny's proxy marks its own refusals (an https site's shows as a
	// failed CONNECT instead, in failure).
	if resp.Header.Get("X-Tiny-Egress") == "denied" {
		return SiteResult{Refused: true}
	}
	return SiteResult{Status: resp.StatusCode}
}

// failure turns a request error into a short reason, never with the
// password in it.
func failure(err error, creds *project.HTTPCredentials) SiteResult {
	msg := err.Error()
	var ue *url.Error
	if errors.As(err, &ue) {
		msg = ue.Err.Error()
	}
	if strings.Contains(msg, "Forbidden") || strings.Contains(msg, "403") {
		return SiteResult{Refused: true}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		msg = "no answer within the time limit"
	}
	if creds != nil && creds.Password != "" {
		msg = strings.ReplaceAll(msg, creds.Password, "…")
	}
	return SiteResult{Err: msg}
}
