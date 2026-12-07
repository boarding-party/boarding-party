package runs

import (
	"context"
	"errors"
	"github.com/boarding-party/boardingparty/internal/agentkey"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentsv1 "github.com/tiny-systems/tiny/api/v1alpha1"

	"github.com/boarding-party/boardingparty/internal/artifacts"
	"github.com/boarding-party/boardingparty/internal/launcher"
	"github.com/boarding-party/boardingparty/internal/project"
	"github.com/boarding-party/boardingparty/internal/store"
)

type fakeLauncher struct {
	mu               sync.Mutex
	started, stopped []string
	startErr         error
	onStart          func(store.Run)
	phases           map[string]phaseInfo // by session; missing = session gone
	sessions         map[string]string    // session -> run ID, as listed by Sessions
	pods             int                  // run pods LivePods reports
	podsErr          error
	podNames         map[string]string // session -> its current pod, as Pod reports
}

func (f *fakeLauncher) Pod(_ context.Context, session string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.podNames[session], nil
}

func (f *fakeLauncher) LivePods(context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pods, f.podsErr
}

func (f *fakeLauncher) Stage(context.Context, string) (string, string, error) {
	return "running", "", nil
}

func (f *fakeLauncher) Sessions(context.Context) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions, nil
}

type phaseInfo struct{ phase, msg string }

func (f *fakeLauncher) Phase(_ context.Context, session string) (string, bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.phases[session]
	return p.phase, ok, p.msg, nil
}

func (f *fakeLauncher) Start(_ context.Context, r store.Run, _ project.Project) (string, error) {
	if f.startErr != nil {
		return "", f.startErr
	}
	if f.onStart != nil {
		f.onStart(r)
	}
	f.started = append(f.started, r.ID)
	return "sess-" + r.ID, nil
}

func (f *fakeLauncher) SessionName(id string) string { return "sess-" + id }

func (f *fakeLauncher) Stop(_ context.Context, session string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, session)
	return nil
}

func newSvc(t *testing.T) (*Service, *fakeLauncher) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "bp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p := project.Project{Name: "p", Sites: []string{"https://x.test"}, Roles: []project.Role{{
		Name:     "buyer",
		Personas: []project.Persona{{Name: "ann"}},
		Stories:  []project.Story{{Name: "checkout", Goal: "buy a thing"}},
	}}}
	if err := st.PutProject(p); err != nil {
		t.Fatal(err)
	}
	fl := &fakeLauncher{}
	return &Service{Store: st, Artifacts: artifacts.NewFS(t.TempDir(), 1024), Launcher: fl}, fl
}

func TestStartUnknownPersonaOrStory(t *testing.T) {
	svc, fl := newSvc(t)
	if _, err := svc.Start(context.Background(), "nobody", "checkout"); err == nil {
		t.Error("unknown persona: expected error")
	}
	if _, err := svc.Start(context.Background(), "ann", "nope"); err == nil {
		t.Error("unknown story: expected error")
	}
	if len(fl.started) != 0 {
		t.Errorf("launcher started: %v", fl.started)
	}
}

func TestStartCreatesRunningRun(t *testing.T) {
	svc, _ := newSvc(t)
	r, err := svc.Start(context.Background(), "ann", "checkout")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Token) != 64 || r.State != store.RunRunning || r.Session != "sess-"+r.ID || r.Role != "buyer" || r.Started.IsZero() {
		t.Fatalf("bad run: %+v", r)
	}
	got, err := svc.Active(r.Token)
	if err != nil || got.ID != r.ID {
		t.Fatalf("active: %+v %v", got, err)
	}
}

func TestRunKeepsTheProfileItRanWith(t *testing.T) {
	svc, _ := newSvc(t)
	p, _ := svc.Store.Project()
	ran := project.Profile{Device: "pixel-7", Assistive: "keyboard-only", Vision: "tritanopia"}
	p.Roles[0].Personas[0].Profile = ran
	if err := svc.Store.PutProject(p); err != nil {
		t.Fatal(err)
	}
	r, err := svc.Start(context.Background(), "ann", "checkout")
	if err != nil {
		t.Fatal(err)
	}
	p.Roles[0].Personas[0].Profile = project.Profile{Device: "ipad"}
	if err := svc.Store.PutProject(p); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.Store.RunByID(r.ID); got.Profile != ran {
		t.Fatalf("profile %+v, want %+v", got.Profile, ran)
	}
}

func TestStartRefusesWithoutFence(t *testing.T) {
	svc, fl := newSvc(t)
	svc.Fence = func(context.Context) error { return errors.New("proxy is off") }
	_, err := svc.Start(context.Background(), "ann", "checkout")
	if !errors.Is(err, ErrNoFence) || !strings.Contains(err.Error(), "proxy is off") {
		t.Fatalf("Start = %v, want ErrNoFence with the reason", err)
	}
	if runs, _ := svc.Store.Runs(10); len(runs) != 0 {
		t.Fatalf("unfenced start stored runs: %+v", runs)
	}
	if len(fl.started) != 0 {
		t.Fatalf("unfenced start launched: %v", fl.started)
	}
}

func TestStartLauncherErrorFailsRun(t *testing.T) {
	svc, fl := newSvc(t)
	fl.startErr = errors.New("boom")
	if _, err := svc.Start(context.Background(), "ann", "checkout"); err == nil {
		t.Fatal("expected error")
	}
	rs, _ := svc.Store.Runs(10)
	if len(rs) != 1 || rs[0].State != store.RunFailed || !strings.Contains(rs[0].Outcome, "boom") {
		t.Fatalf("runs: %+v", rs)
	}
}

func TestFinishTwiceIsNotActive(t *testing.T) {
	svc, _ := newSvc(t)
	r, _ := svc.Start(context.Background(), "ann", "checkout")
	if err := svc.Finish(context.Background(), r.Token, store.RunDone, "ok"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Finish(context.Background(), r.Token, store.RunDone, "ok"); !errors.Is(err, ErrNotActive) {
		t.Fatalf("want ErrNotActive, got %v", err)
	}
	if _, err := svc.Active(r.Token); !errors.Is(err, ErrNotActive) {
		t.Fatalf("active after finish: %v", err)
	}
	if err := svc.Finish(context.Background(), "unknown", store.RunDone, ""); !errors.Is(err, ErrNotActive) {
		t.Fatalf("unknown token: %v", err)
	}
}

func TestFinishStopsSession(t *testing.T) {
	svc, fl := newSvc(t)
	r, _ := svc.Start(context.Background(), "ann", "checkout")
	if err := svc.Finish(context.Background(), r.Token, store.RunStuck, "stuck at pay"); err != nil {
		t.Fatal(err)
	}
	if len(fl.stopped) != 1 || fl.stopped[0] != r.Session {
		t.Fatalf("stopped: %v", fl.stopped)
	}
	got, _ := svc.Store.RunByToken(r.Token)
	if got.State != store.RunStuck || got.Outcome != "stuck at pay" || got.Finished.IsZero() {
		t.Fatalf("run: %+v", got)
	}
}

func TestFinishRejectsNonTerminalState(t *testing.T) {
	svc, fl := newSvc(t)
	r, _ := svc.Start(context.Background(), "ann", "checkout")
	for _, st := range []store.RunState{store.RunPending, store.RunRunning, "bogus"} {
		err := svc.Finish(context.Background(), r.Token, st, "x")
		if err == nil || errors.Is(err, ErrNotActive) {
			t.Errorf("state %q: want ErrBadState-like error, got %v", st, err)
		}
		if !errors.Is(err, ErrBadState) {
			t.Errorf("state %q: want ErrBadState, got %v", st, err)
		}
	}
	if _, err := svc.Active(r.Token); err != nil || len(fl.stopped) != 0 {
		t.Fatalf("run must still be active: %v %v", err, fl.stopped)
	}
}

func TestFinishConcurrentOnlyOneWins(t *testing.T) {
	svc, fl := newSvc(t)
	r, _ := svc.Start(context.Background(), "ann", "checkout")
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- svc.Finish(context.Background(), r.Token, store.RunDone, "ok") }()
	}
	var nils, notActive int
	for i := 0; i < 2; i++ {
		switch err := <-errs; {
		case err == nil:
			nils++
		case errors.Is(err, ErrNotActive):
			notActive++
		default:
			t.Fatalf("unexpected: %v", err)
		}
	}
	if nils != 1 || notActive != 1 || len(fl.stopped) != 1 {
		t.Fatalf("nils=%d notActive=%d stopped=%v", nils, notActive, fl.stopped)
	}
}

func TestStartWhenFinishedDuringLaunchStopsSession(t *testing.T) {
	svc, fl := newSvc(t)
	fl.onStart = func(r store.Run) {
		if won, err := svc.Store.FinishRun(r.ID, store.RunFailed, "watchdog", time.Now()); err != nil || !won {
			t.Error(won, err)
		}
	}
	r, err := svc.Start(context.Background(), "ann", "checkout")
	if !errors.Is(err, ErrNotActive) {
		t.Fatalf("err = %v", err)
	}
	got, _ := svc.Store.RunByID(r.ID)
	if got.State != store.RunFailed || got.Outcome != "watchdog" || got.Session != "" {
		t.Errorf("run overwritten: %+v", got)
	}
	if len(fl.stopped) != 1 || fl.stopped[0] != "sess-"+r.ID {
		t.Errorf("stopped = %v", fl.stopped)
	}
}

func TestStartRefusesWhileAnotherRunActive(t *testing.T) {
	svc, fl := newSvc(t)
	first, err := svc.Start(context.Background(), "ann", "checkout")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Start(context.Background(), "ann", "checkout"); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v, want ErrBusy", err)
	}
	if len(fl.started) != 1 {
		t.Errorf("launcher started %v", fl.started)
	}
	// Finishing the first run frees the slot.
	if err := svc.Finish(context.Background(), first.Token, store.RunDone, "ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Start(context.Background(), "ann", "checkout"); err != nil {
		t.Fatalf("start after finish: %v", err)
	}
}

func TestStartBusyWhileFinishedRunSessionLingers(t *testing.T) {
	svc, fl := newSvc(t)
	seed(t, svc, "old1", store.RunDone, "s-old", time.Hour)
	fl.sessions = map[string]string{"s-old": "old1"}
	if _, err := svc.Start(context.Background(), "ann", "checkout"); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	if len(fl.started) != 0 {
		t.Errorf("launcher started %v", fl.started)
	}
	fl.sessions = nil
	if _, err := svc.Start(context.Background(), "ann", "checkout"); err != nil {
		t.Fatalf("start with no sessions: %v", err)
	}
}

func TestStartBusyWhileRunPodStillTerminating(t *testing.T) {
	svc, fl := newSvc(t)
	seed(t, svc, "old1", store.RunDone, "s-old", time.Hour)
	fl.pods = 1 // session object gone, pod not yet
	if _, err := svc.Start(context.Background(), "ann", "checkout"); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	if len(fl.started) != 0 {
		t.Errorf("launcher started %v", fl.started)
	}
	if rs, _ := svc.Store.Runs(10); len(rs) != 1 {
		t.Errorf("busy start must not create a run: %+v", rs)
	}
	fl.pods = 0
	if _, err := svc.Start(context.Background(), "ann", "checkout"); err != nil {
		t.Fatalf("start with no pods: %v", err)
	}
}

func TestStartPodListErrorIsNotBusy(t *testing.T) {
	svc, fl := newSvc(t)
	fl.podsErr = errors.New("forbidden")
	_, err := svc.Start(context.Background(), "ann", "checkout")
	if err == nil || errors.Is(err, ErrBusy) || len(fl.started) != 0 {
		t.Fatalf("err = %v started = %v", err, fl.started)
	}
}

// A Session being deleted (deletionTimestamp set, foreground finalizer) is
// still listed, so the gate must keep refusing a new run.
func TestStartBusyWhileSessionIsDeleting(t *testing.T) {
	svc, _ := newSvc(t)
	sc := runtime.NewScheme()
	if err := agentsv1.AddToScheme(sc); err != nil {
		t.Fatal(err)
	}
	now := metav1.Now()
	deleting := &agentsv1.Session{ObjectMeta: metav1.ObjectMeta{Namespace: "bp", Name: "bp-run-old",
		Labels: map[string]string{"boardingparty.io/run": "old1"}, DeletionTimestamp: &now,
		Finalizers: []string{"foregroundDeletion"}}}
	svc.Launcher = &launcher.Tiny{Namespace: "bp",
		Client: fake.NewClientBuilder().WithScheme(sc).WithObjects(deleting).Build()}
	if _, err := svc.Start(context.Background(), "ann", "checkout"); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
}

func TestFinishKeepsLastFrame(t *testing.T) {
	svc, _ := newSvc(t)
	svc.LastFrame = func(id string) []byte { return []byte("jpeg-" + id) }
	r, _ := svc.Start(context.Background(), "ann", "checkout")
	if err := svc.Finish(context.Background(), r.Token, store.RunDone, "ok"); err != nil {
		t.Fatal(err)
	}
	f, err := svc.Artifacts.Open(r.ID, LastFrameName)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, _ := io.ReadAll(f)
	if string(b) != "jpeg-"+r.ID {
		t.Fatalf("frame: %q", b)
	}
}

func TestFinishWithoutFrameSavesNothing(t *testing.T) {
	svc, _ := newSvc(t)
	svc.LastFrame = func(string) []byte { return nil }
	r, _ := svc.Start(context.Background(), "ann", "checkout")
	if err := svc.Finish(context.Background(), r.Token, store.RunDone, "ok"); err != nil {
		t.Fatal(err)
	}
	if names, _ := svc.Artifacts.List(r.ID); len(names) != 0 {
		t.Fatalf("artifacts: %v", names)
	}
}

type fakeEgress struct {
	synced  []string
	syncErr error
	denied  []string
}

func (f *fakeEgress) Sync(_ context.Context, hosts []string) error {
	f.synced = hosts
	return f.syncErr
}

func (f *fakeEgress) Denied(context.Context, time.Time, time.Time) ([]string, error) {
	return f.denied, nil
}

func TestSaveProjectSyncsHosts(t *testing.T) {
	svc, _ := newSvc(t)
	eg := &fakeEgress{}
	svc.Egress = eg
	p := project.Project{Name: "p", Sites: []string{"https://Staging.Example.com/app"}, ExtraHosts: []string{"fonts.gstatic.com"}}
	if err := svc.SaveProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if want := []string{"fonts.gstatic.com", "staging.example.com"}; !reflect.DeepEqual(eg.synced, want) {
		t.Fatalf("synced %v, want %v", eg.synced, want)
	}
	eg.syncErr = errors.New("forbidden")
	if err := svc.SaveProject(context.Background(), p); !errors.Is(err, ErrAllowList) {
		t.Fatalf("SaveProject = %v, want ErrAllowList", err)
	}
	if got, err := svc.Store.Project(); err != nil || got.Sites[0] != p.Sites[0] {
		t.Fatalf("project not saved before the sync failed: %+v %v", got, err)
	}
}

func TestBlockedLiveThenSaved(t *testing.T) {
	svc, _ := newSvc(t)
	svc.Egress = &fakeEgress{denied: []string{"fonts.gstatic.com"}}
	ctx := context.Background()
	r, _ := svc.Start(ctx, "ann", "checkout")
	if got, _ := svc.Blocked(ctx, r); !reflect.DeepEqual(got, []string{"fonts.gstatic.com"}) {
		t.Fatalf("live blocked = %v", got)
	}
	if err := svc.Finish(ctx, r.Token, store.RunDone, "ok"); err != nil {
		t.Fatal(err)
	}
	// After the run, the saved list answers even once the proxy forgets.
	svc.Egress = &fakeEgress{}
	done, _ := svc.Store.RunByID(r.ID)
	if got, err := svc.Blocked(ctx, done); err != nil || !reflect.DeepEqual(got, []string{"fonts.gstatic.com"}) {
		t.Fatalf("saved blocked = %v, %v", got, err)
	}
}

func TestFinishWaitingStopsSession(t *testing.T) {
	svc, fl := newSvc(t)
	calls := 0
	svc.OnFinish = func() { calls++ }
	r, _ := svc.Start(context.Background(), "ann", "checkout")
	w := store.Wait{Kind: "email", From: "shop@x.test", Deadline: time.Now().Add(time.Hour)}
	if err := svc.FinishWaiting(context.Background(), r.Token, w, "waiting for the email"); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Store.RunByID(r.ID)
	if got.State != store.RunWaiting || got.Outcome != "waiting for the email" || got.Finished.IsZero() {
		t.Fatalf("run: %+v", got)
	}
	if len(fl.stopped) != 1 || fl.stopped[0] != r.Session {
		t.Fatalf("stopped: %v", fl.stopped)
	}
	if calls != 1 {
		t.Fatalf("OnFinish called %d times", calls)
	}
	if ws, _ := svc.Store.OpenWaits(); len(ws) != 1 || ws[0].RunID != r.ID {
		t.Fatalf("waits: %+v", ws)
	}
	if err := svc.FinishWaiting(context.Background(), r.Token, w, "again"); !errors.Is(err, ErrNotActive) {
		t.Fatalf("second FinishWaiting = %v", err)
	}
}

func TestFinishRejectsWaiting(t *testing.T) {
	svc, _ := newSvc(t)
	r, _ := svc.Start(context.Background(), "ann", "checkout")
	if err := svc.Finish(context.Background(), r.Token, store.RunWaiting, "x"); !errors.Is(err, ErrBadState) {
		t.Fatalf("Finish waiting = %v", err)
	}
}

func queueItem(t *testing.T, svc *Service) store.Queued {
	t.Helper()
	q := store.Queued{ID: "q1", Persona: "ann", Role: "buyer", Story: "checkout", Chain: "j1",
		Follows: "r0", Via: "continue", Context: []byte(`{"kind":"continue"}`), Created: time.Now().UTC()}
	if err := svc.Store.Enqueue(q); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestStartQueuedCarriesChain(t *testing.T) {
	svc, _ := newSvc(t)
	q := queueItem(t, svc)
	r, err := svc.StartQueued(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Store.RunByID(r.ID)
	if got.Chain != "j1" || got.Follows != "r0" || got.Via != "continue" || string(got.Context) != `{"kind":"continue"}` || got.State != store.RunRunning {
		t.Fatalf("run: %+v", got)
	}
	if left, _ := svc.Store.Queue(); len(left) != 0 {
		t.Fatalf("queue: %+v", left)
	}
	if _, err := svc.StartQueued(context.Background(), q); !errors.Is(err, store.ErrNotFound) && !errors.Is(err, ErrBusy) {
		t.Fatalf("taken item: %v", err)
	}
}

func TestStartQueuedTakenItem(t *testing.T) {
	svc, fl := newSvc(t)
	q := store.Queued{ID: "gone", Persona: "ann", Story: "checkout", Chain: "j1"}
	if _, err := svc.StartQueued(context.Background(), q); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
	if len(fl.started) != 0 {
		t.Fatalf("launched: %v", fl.started)
	}
}

func TestStartQueuedBusyKeepsItem(t *testing.T) {
	svc, _ := newSvc(t)
	if _, err := svc.Start(context.Background(), "ann", "checkout"); err != nil {
		t.Fatal(err)
	}
	q := queueItem(t, svc)
	if _, err := svc.StartQueued(context.Background(), q); !errors.Is(err, ErrBusy) {
		t.Fatalf("got %v, want ErrBusy", err)
	}
	if left, _ := svc.Store.Queue(); len(left) != 1 {
		t.Fatalf("queue: %+v", left)
	}
}

func TestStartQueuedFenceKeepsItem(t *testing.T) {
	svc, _ := newSvc(t)
	svc.Fence = func(context.Context) error { return errors.New("proxy is off") }
	q := queueItem(t, svc)
	if _, err := svc.StartQueued(context.Background(), q); !errors.Is(err, ErrNoFence) {
		t.Fatalf("got %v, want ErrNoFence", err)
	}
	if left, _ := svc.Store.Queue(); len(left) != 1 {
		t.Fatalf("queue: %+v", left)
	}
}

func TestManualStartNewChain(t *testing.T) {
	svc, _ := newSvc(t)
	r, err := svc.Start(context.Background(), "ann", "checkout")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Store.RunByID(r.ID)
	if got.Chain != r.ID || got.Via != "" || got.Follows != "" {
		t.Fatalf("run: %+v", got)
	}
}

func TestQueuedStartWithoutChainStartsOne(t *testing.T) {
	svc, _ := newSvc(t)
	q, err := svc.Enqueue("ann", "checkout", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	r, err := svc.StartQueued(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if r.Chain != r.ID || r.Follows != "" {
		t.Fatalf("run = %+v, want its own chain", r)
	}
	if _, err := svc.Enqueue("nobody", "checkout", time.Now().UTC()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown persona: %v, want ErrInvalid", err)
	}
}

type keyStatus struct{ set bool }

func (k keyStatus) Status(context.Context) (agentkey.Status, error) {
	return agentkey.Status{Set: k.set}, nil
}
func (keyStatus) SetAPIKey(context.Context, string) error { return nil }
func (keyStatus) APIKey(context.Context) (string, error)  { return "", nil }

func TestStartNeedsAgentKey(t *testing.T) {
	svc, _ := newSvc(t)
	svc.AgentKey = keyStatus{set: false}
	_, err := svc.Start(context.Background(), "ann", "checkout")
	if !errors.Is(err, ErrNoAgentKey) || errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "set the Anthropic key in Project → Agent key") {
		t.Fatalf("no key: %v", err)
	}
	svc.AgentKey = keyStatus{set: true}
	if _, err := svc.Start(context.Background(), "ann", "checkout"); err != nil {
		t.Fatalf("with key: %v", err)
	}
}
