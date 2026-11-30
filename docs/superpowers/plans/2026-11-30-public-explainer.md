# Public Explainer Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A public page at `boardingparty.io/` whose scroll-driven animated stage explains boardingparty in ten steps.

**Architecture:** The cloud app's `GET /{$}` renders a new `home` template when signed out and the projects page when signed in. The page is one template plus `static/home.css`, `static/home.js` and `static/og.png`; JS adds a class per scene as it scrolls into view and CSS does the animation.

**Tech Stack:** Go `html/template`, embedded files, plain CSS/SVG, vanilla JS (IntersectionObserver). No libraries.

**Spec:** /Users/mtrofimenko/Work/boardingparty/docs/superpowers/specs/2026-11-30-public-explainer-design.md

Code lives in /Users/mtrofimenko/Work/boardingparty-cloud. Tests need `CLOUD_TEST_DATABASE_URL` (throwaway pg14 in the scratchpad: initdb, `pg_ctl -o "-p 55432 -k ''"`).

## Global Constraints

- No cloud pitch, no pricing, no analytics, cookies or third-party scripts.
- CSP `default-src 'self'` (+ Google Fonts): no inline `<script>` or `style=""`, no CDN.
- Reduced motion: every scene readable with animation off (final state shown).
- Phone width: stage above text, no horizontal scroll, 16px gutters.
- GB English, short sentences, humanised copy; frontend-design skill for the look.
- Every scene shows only what is live today (spec, "The steps").
- Example site is invented (climbing gym booking), never a real customer.
- Repo link: https://github.com/boarding-party/boarding-party. "Sign in" small in the header.
- Commit as `git -c user.name="Tiny Systems" -c user.email="dev@tinysystems.io"`, no trailers.

## Review Focus

1. JS fails or is blocked: all ten steps and their final stage state must still show (no content hidden behind a JS-added class). Test: page renders `.scene` content without a `js` class, CSS hides nothing unless `html.js` is set.
2. Signed-in visitor at `/` still gets projects, not the explainer. Test in Task 1.
3. Expired/invalid session cookie at `/`: explainer, not a 500 or redirect loop. Test in Task 1.
4. Narrow phones (320–390px): stage drawings fit without horizontal scroll. Checked by the 390 screenshot plus a `scrollWidth <= innerWidth` assert in the screenshot script.
5. Dark mode: drawings stay legible (tokens, no hard-coded light colours). Checked by a dark-scheme screenshot.

---

### Task 1: Signed-out `/` renders the explainer

**Files:**
- Modify: `internal/web/web.go` (route `GET /{$}`; new `homePage`)
- Create: `internal/web/templates/home.html` (minimal: `{{define "home"}}` with `<h1>` and the Sign in link)
- Test: `internal/web/web_test.go`

**Interfaces:**
- Produces: template name `"home"`, rendered with `nil` data via `s.render(w, "home", nil)`.

- [ ] **Step 1: Replace `TestSignInPageWithoutSession` with failing tests**

```go
func TestHomeWithoutSession(t *testing.T) {
	f := newFix(t)
	rec := f.get("/", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `href="/signin"`) || !strings.Contains(rec.Body.String(), "github.com/boarding-party/boarding-party") {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
}

func TestHomeWithBadCookie(t *testing.T) {
	f := newFix(t)
	rec := f.get("/", &http.Cookie{Name: auth.CookieName, Value: "nope"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `href="/signin"`) {
		t.Fatalf("%d", rec.Code)
	}
}

func TestSignedInRootIsProjects(t *testing.T) {
	f := newFix(t)
	c := f.signIn(t, "a@b.io")
	if rec := f.get("/", c); rec.Code != 200 || strings.Contains(rec.Body.String(), "github.com/boarding-party/boarding-party") {
		t.Fatalf("%d", rec.Code)
	}
}
```

Also: other pages still redirect signed-out GETs to `/signin` (keep an assert on `/team`).

- [ ] **Step 2: Run, expect FAIL** — `go test ./internal/web/ -run 'Home|SignedInRoot'` → 302 instead of 200.
- [ ] **Step 3: Implement** `func (s *Server) homePage(w http.ResponseWriter, r *http.Request)`: if `s.Auth.User(r)` is not ok, render `home`; else call `s.signedIn(s.projectsPage)(w, r)`. Route `GET /{$}` to it.
- [ ] **Step 4: Run whole package, expect PASS** — `go test ./internal/web/`.
- [ ] **Step 5: Commit** `web: show the explainer at / when signed out`.

### Task 2: The explainer page

**Files:**
- Modify: `internal/web/templates/home.html` (full page: own `<head>` with title, description, OG/Twitter tags; header; intro; ten scenes; closing block)
- Create: `internal/web/static/home.css`, `internal/web/static/home.js`, `internal/web/static/og.png` (1200×630, one stage frame)
- Test: `internal/web/web_test.go`

**Interfaces:**
- Consumes: template `"home"` from Task 1.
- Produces: each scene is `<section class="scene" data-scene="N">` (N = 1..10) with an `<h2>`; the stage is one SVG/HTML block whose layers carry `data-for="N"`. `home.js` sets `html.js` and toggles `data-on="N"` on the stage.

- [ ] **Step 1: Failing test** `TestHomeExplainsTenSteps`: body has 10 `data-scene=` sections; contains each heading text below; `og:image` pointing at `/static/og.png`; no `<script>` without `src`; no `style="`.

Headings (copy may be humanised, but the test pins these):
1 "You give it your staging URL" · 2 "An explorer looks round first" · 3 "A lead makes the cast" · 4 "Each persona gets a real browser" · 5 "They hand work to each other" · 6 "When one gets stuck, you get a bug" · 7 "Good runs become journeys" · 8 "Mark a bug fixed and it checks" · 9 "The lead keeps watch" · 10 "One email when something happened"

- [ ] **Step 2: Run, expect FAIL.**
- [ ] **Step 3: Design pass (frontend-design):** token plan (reuse board tokens from `cloud.css` as the base so the page reads as the same product), boarding-pass persona cards, departures-board run list, one orchestrated stage. Write the plan into the ledger, then build. Body copy per spec "The steps", run through humanizer.
- [ ] **Step 4: Run, expect PASS** — `go test ./internal/web/`.
- [ ] **Step 5: Visual check** with a scratchpad Playwright script against `go run ./cmd/...` locally (or a tiny Go test server rendering `home`): screenshots at 1440 and 390, dark scheme, reduced motion; assert `document.documentElement.scrollWidth <= innerWidth`; assert all `h2` visible with JS disabled. Read every screenshot.
- [ ] **Step 6: Commit** `web: animated explainer page`.

### Task 3: Ship

- [ ] `go vet ./... && go test ./...` green locally.
- [ ] `git show --stat HEAD~2..HEAD` checks only intended files.
- [ ] Push main; wait for CI (`GH_TOKEN=$(gh auth token -u tpoxa)`), flux rolls `cloud:main-<n>`.
- [ ] Live check: `curl -s https://boardingparty.io/` returns the page (200, ten scenes); live screenshots at 1440 and 390 read.
