# Public explainer page

Date: 2026-11-30. Approach chosen in chat on 2026-11-30 ("1").

## Why

The owner needs to show people how boardingparty works: to explain it in a
link instead of a call. Today `boardingparty.io/` sends every visitor to
`/signin`, so there is nothing to show. The product is early; the page
explains it anyway.

## Goals

- One public page at `boardingparty.io/` that explains, step by step, what
  boardingparty does, from a staging URL to a daily email.
- The centre of the page is an animated explainer: a fixed stage that
  animates each step as the reader scrolls to it.
- Someone who has never heard of it understands, in about two minutes: AI
  users with roles try your staging site in real browsers, and you get bugs
  with video.

## Non-goals

- No cloud sign-up pitch, no pricing, no plans (owner: "no need of cloud or
  pricing").
- No blog, docs, changelog or second page.
- No analytics, no cookies, no third-party scripts.

## Anti-goals

- Claiming something the product does not do. Every step shown must be
  built and live today (list below). "Early" is fine; fiction is not.
- A generic SaaS landing look (hero + three feature cards + gradient).
- Marketing fog. The page explains a mechanism; plain words, GB English.

## The steps (the explainer's script)

Each is one scene on the stage, with a short text beside it. Facts checked
against the code on 2026-11-30.

1. **You give it your staging URL.** Stories (goals in plain words) are
   optional.
2. **An explorer looks round first.** With no stories, an Explorer persona
   visits the site as a first-time visitor, signs up if it can, and writes
   3 to 6 things people come to do ("a shop owner adds their first
   product").
3. **A lead makes the cast.** A lead persona turns those goals into
   personas: a name, a role, a login, a device, a tech confidence, traits,
   a goal.
4. **Each persona gets a real browser.** One run = one pod on your own
   Kubernetes cluster. An AI agent drives real Chromium, records video and a
   trace the whole time. The pod can reach only the hosts you allow.
5. **They hand work to each other.** A story can hand off to another role,
   or start on an email or a calendar event, the way real users pass work
   along.
6. **When one gets stuck, you get a bug.** The bug carries the video cued to
   the moment it went wrong, the page as it was, and the agent's notes.
7. **Good runs become journeys.** A finished run can be replayed on a
   schedule without the AI: cheap, repeatable checks.
8. **Mark a bug fixed and it checks.** The story replays; the bug passes or
   comes back.
9. **The lead keeps watch.** Each day the lead reads runs, tidies bugs and
   adds personas, inside a daily budget and run cap it cannot raise itself.
   It asks you when it wants more.
10. **One email when something happened.** A daily digest on days with
    news: new bugs, fix checks, broken journeys, asks. Quiet days send
    nothing.

Closing block: it runs on your cluster, run data stays in your namespace,
nothing is exposed to the internet.

## Constraints

- Served by the existing cloud app (boardingparty-cloud, Go `html/template`,
  files embedded). `GET /{$}` today requires sign-in and shows projects.
  New rule: signed out, `/` renders the explainer; signed in, `/` stays the
  projects page. The explainer has a small "Sign in" link.
- CSP is `default-src 'self'` with Google Fonts allowed: all JS and CSS are
  files under `/static/`, no inline script, no CDN.
- Reduced motion: every scene is readable with animation off (final state
  shown).
- Phone width: stage sits above its text and still animates; no horizontal
  scroll; 16px gutters.
- Copy: GB English, humanised (owner's rule for user-facing prose), short
  sentences (owner and many readers are non-native English speakers).
- Frontend-design skill governs the visual work.

## Approaches

1. **Scroll-driven stage in HTML/SVG/CSS** (picked). Sharp, searchable,
   cheap to change, reader sets the pace. Not a postable file.
2. Rendered video (Remotion or screen recordings). Shareable, but every
   product change means a re-render, text is not searchable, heavy page.
3. Looping hero animation plus static sections. Quickest, but too short to
   carry the persona → bug → fix check → digest chain.

Picked 1 because it explains the most and stays true as the product
changes; a short video can be cut from it later.

## Builder's calls (marked as such)

- **Look:** a boarding metaphor drawn from the name: each persona is a
  boarding pass (role, device, goal); runs report on a departures-style
  board (done / stuck / failed). Builder's call, open to the owner on the
  first screenshot.
- **Stage drawings** are stylised versions of the real board screens (run
  studio, bug page, lead page, digest email), not screenshots, so they stay
  crisp and need no real customer data.
- **Example site** in the scenes: an invented one (a booking site for a
  climbing gym or similar), never a real customer or the owner's sites.
- Scroll engine: IntersectionObserver plus CSS transitions, no library.
- Tests: a Go handler test (signed out → explainer, signed in → projects);
  screenshots at 1440 and 390 wide checked before push.
- Ship like any cloud change: push main, flux rolls it out, check live.
- **All ten steps are live.** The README's "has not yet run on a real
  cluster ... handoffs, email, limits come next" is out of date: handoffs
  (internal/launcher), journeys with schedules and fix checks, lead budgets
  and asks (v0.1.5-0.1.7) and the daily digest all run on
  boardingparty-test today. Refreshing the README is a separate change.
- **Link previews:** Open Graph and Twitter tags with a title, a one-line
  description and a static PNG of one stage frame under `/static/`. The
  page is indexed (no noindex): it is meant to be found and shared.
- **Where a convinced reader goes:** the public repo,
  github.com/boarding-party/boarding-party (MIT), linked in the header and
  in the closing block ("Read the code" / install from the README). "Sign
  in" stays small in the header for existing users.
