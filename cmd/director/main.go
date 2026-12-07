// Command director runs the boardingparty control plane: it launches runs as
// tiny Sessions, serves the worker surface and the loopback-only admin API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // zone data for project time zones in a minimal image

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentsv1 "github.com/tiny-systems/tiny/api/v1alpha1"
	"github.com/tiny-systems/tiny/pkg/session"

	"github.com/boarding-party/boardingparty/internal/agentkey"
	"github.com/boarding-party/boardingparty/internal/api"
	"github.com/boarding-party/boardingparty/internal/artifacts"
	"github.com/boarding-party/boardingparty/internal/board"
	"github.com/boarding-party/boardingparty/internal/egress"
	"github.com/boarding-party/boardingparty/internal/files"
	"github.com/boarding-party/boardingparty/internal/health"
	"github.com/boarding-party/boardingparty/internal/inbox"
	"github.com/boarding-party/boardingparty/internal/launcher"
	"github.com/boarding-party/boardingparty/internal/live"
	"github.com/boarding-party/boardingparty/internal/mcpserver"
	"github.com/boarding-party/boardingparty/internal/ownermcp"
	"github.com/boarding-party/boardingparty/internal/rewind"
	"github.com/boarding-party/boardingparty/internal/runs"
	"github.com/boarding-party/boardingparty/internal/sched"
	"github.com/boarding-party/boardingparty/internal/store"
	"github.com/boarding-party/boardingparty/internal/triage"
)

type config struct {
	Data             string
	Namespace        string
	WorkerImage      string
	DirectorURL      string
	Model            string
	AdminAddr        string
	WorkerAddr       string
	RunTimeout       time.Duration
	MaxArtifactBytes int64
	TinyImageTag     string
	NoEgressFence    bool
	AdminToken       string // from $BP_ADMIN_TOKEN, never a flag (flags show in ps)
	// Frame says who may frame the board (ConfigMap bp-project, key
	// frameAncestors); nil means nobody.
	Frame func(ctx context.Context) string
}

// adminTokenEnv carries the admin API bearer secret (Secret bp-director-admin).
const adminTokenEnv = "BP_ADMIN_TOKEN"

const tinyModule = "github.com/tiny-systems/tiny"

// maxRewindBytes caps one run's kept screen frames: about ten minutes at one
// frame a second.
const maxRewindBytes = 48 << 20

// tinyVersion returns the version of the tiny module this binary was built
// against, from build info ("v0.11.0"); "" when unknown or not a release
// (a "(devel)" or replaced module).
func tinyVersion(bi *debug.BuildInfo) string {
	if bi == nil {
		return ""
	}
	for _, d := range bi.Deps {
		if d.Path != tinyModule {
			continue
		}
		if d.Replace != nil || d.Version == "(devel)" {
			return ""
		}
		return d.Version
	}
	return ""
}

// imageTag picks the tiny image tag: the build-info version of the tiny
// module (matching the agent and sidecar images published for that release),
// else the flag. tiny's SetImageTag accepts "v0.11.0" or "0.11.0" and ignores
// anything that is not a plain release.
func imageTag(bi *debug.BuildInfo, flagValue string) string {
	if v := tinyVersion(bi); v != "" {
		return v
	}
	return flagValue
}

func newScheme() (*runtime.Scheme, error) {
	sc := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(sc); err != nil {
		return nil, err
	}
	if err := agentsv1.AddToScheme(sc); err != nil {
		return nil, err
	}
	return sc, nil
}

// newServers builds the two handlers. The admin one (/api/*) must only be
// served on loopback; the worker one is reachable by worker pods and carries
// artifact upload, health and the per-run MCP endpoint, nothing from /api/*.
func newServers(cfg config, svc *runs.Service, st *store.Store, hub *live.Hub, mail *inbox.Service) (admin, worker http.Handler) {
	ui, err := board.UI()
	if err != nil {
		panic(err) // the UI is embedded; this can't fail at run time
	}
	routes := api.AdminRoutes(svc, cfg.MaxArtifactBytes, hub, mail)
	static := board.Static(ui)
	top := http.NewServeMux()
	top.Handle("/api", routes)
	top.Handle("/api/", routes)
	top.Handle("/mcp", ownermcp.Handler(routes))
	top.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		frame := "'none'"
		if cfg.Frame != nil {
			frame = cfg.Frame(r.Context())
		}
		board.PageHeaders(w.Header(), r.URL.Path, frame)
		static.ServeHTTP(w, r)
	}))
	admin = api.Guard(cfg.AdminToken, top)
	mux := http.NewServeMux()
	mux.Handle("/mcp/run/", mcpserver.Handler(svc, st, cfg.DirectorURL, mail))
	mux.Handle("/", api.Worker(svc, cfg.MaxArtifactBytes, hub))
	return admin, mux
}

// triageLoop gives new issues a first opinion every so often; a failure is
// logged and the next pass tries again.
func triageLoop(ctx context.Context, svc *runs.Service, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := svc.TriageNew(ctx, time.Now().UTC()); err != nil {
			log.Printf("triage: %v", err)
		} else if n > 0 {
			log.Printf("triage: judged %d issues", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// defaultDirectorURL is the in-cluster URL workers use. It must be a .svc
// name: tiny's egress proxy only bypasses .svc and .cluster.local hosts, so a
// bare service name would be proxied and refused.
func defaultDirectorURL(namespace string) string {
	return "http://bp-director." + namespace + ".svc:8080"
}

// checkConfig refuses to start without what the director can't run safely without.
func checkConfig(cfg config) error {
	if cfg.AdminToken == "" {
		return errors.New(adminTokenEnv + " is empty: the admin API needs its secret (Secret bp-director-admin, key token)")
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run() error {
	var cfg config
	flag.StringVar(&cfg.Data, "data", "/data", "data directory (SQLite + artifacts)")
	flag.StringVar(&cfg.Namespace, "namespace", os.Getenv("POD_NAMESPACE"), "namespace for run Sessions (default $POD_NAMESPACE)")
	flag.StringVar(&cfg.WorkerImage, "worker-image", "", "worker image for run Sessions")
	flag.StringVar(&cfg.DirectorURL, "director-url", "", "in-cluster URL workers use to reach the director (default http://bp-director.<namespace>.svc:8080)")
	flag.StringVar(&cfg.Model, "model", "", "default model for runs")
	flag.StringVar(&cfg.AdminAddr, "admin-addr", "127.0.0.1:8081", "admin API listen address (keep on loopback)")
	flag.StringVar(&cfg.WorkerAddr, "worker-addr", ":8080", "worker listen address")
	flag.DurationVar(&cfg.RunTimeout, "run-timeout", runs.DefaultRunTimeout, "maximum run duration")
	flag.Int64Var(&cfg.MaxArtifactBytes, "max-artifact-bytes", 500<<20, "maximum artifact size in bytes")
	flag.BoolVar(&cfg.NoEgressFence, "no-egress-fence", false, "start runs even when tiny's egress proxy is off or its allow-list admits whole domains (agents can then reach any host)")
	flag.StringVar(&cfg.TinyImageTag, "tiny-image-tag", "", "tiny agent/sidecar image tag, used only when build info has no tiny version (e.g. 0.11.0)")
	flag.Parse()

	cfg.AdminToken = os.Getenv(adminTokenEnv)
	if err := checkConfig(cfg); err != nil {
		return err
	}
	if cfg.Namespace == "" {
		return errors.New("namespace unknown: set --namespace or POD_NAMESPACE")
	}
	if cfg.WorkerImage == "" {
		return errors.New("--worker-image is required")
	}
	if cfg.DirectorURL == "" {
		cfg.DirectorURL = defaultDirectorURL(cfg.Namespace)
	}

	// The root filesystem is read-only: temporary files (uploads being
	// scrubbed of secrets) go on the data volume. Each is unlinked as soon
	// as it is made, so emptying the folder at start only clears a crash's.
	if !filepath.IsAbs(cfg.Data) {
		return fmt.Errorf("-data must be an absolute path, got %q", cfg.Data)
	}
	tmp := filepath.Join(cfg.Data, "tmp")
	os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return fmt.Errorf("temp dir: %w", err)
	}
	os.Setenv("TMPDIR", tmp)

	st, err := store.Open(filepath.Join(cfg.Data, "boardingparty.db"))
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}
	defer st.Close()

	bi, _ := debug.ReadBuildInfo()
	session.SetImageTag(imageTag(bi, cfg.TinyImageTag))

	// Plain (uncached) client: Sessions and pods must be read live.
	restCfg, err := ctrl.GetConfig()
	if err != nil {
		return fmt.Errorf("kubernetes config: %w", err)
	}
	scheme, err := newScheme()
	if err != nil {
		return fmt.Errorf("scheme: %w", err)
	}
	kc, err := client.New(restCfg, client.Options{Scheme: scheme})
	var projectConfig *frameSource
	if err == nil {
		projectConfig = &frameSource{c: kc, ns: cfg.Namespace, ttl: frameTTL, now: time.Now}
		cfg.Frame = projectConfig.Get
	}
	if err != nil {
		return fmt.Errorf("kubernetes client: %w", err)
	}
	tl := &launcher.Tiny{
		Client: kc, Namespace: cfg.Namespace, WorkerImage: cfg.WorkerImage,
		DirectorURL: strings.TrimRight(cfg.DirectorURL, "/"), Model: cfg.Model,
	}
	// Run Sessions are owned by this Deployment so removing the director
	// removes them too. Without the reference runs still work.
	octx, ocancel := context.WithTimeout(context.Background(), 10*time.Second)
	if tl.Owner, err = launcher.DirectorOwner(octx, kc, cfg.Namespace); err != nil {
		log.Printf("warning: run sessions will not be garbage-collected with the director: %v", err)
	}
	ocancel()
	svc := &runs.Service{
		Store:     st,
		Artifacts: artifacts.NewFS(filepath.Join(cfg.Data, "artifacts"), cfg.MaxArtifactBytes),
		Files:     files.New(filepath.Join(cfg.Data, "files")),
		Launcher:  tl,
		Rewind:    rewind.New(filepath.Join(cfg.Data, "rewind"), maxRewindBytes),
	}
	svc.StagingURL = projectConfig.StagingURL
	svc.DefaultRuntimeClass = projectConfig.RuntimeClass
	kube, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return fmt.Errorf("kubernetes clientset: %w", err)
	}
	fence := &egress.Fence{Client: kc, Pods: kube.CoreV1(), Namespace: cfg.Namespace}
	svc.Fence, svc.Egress = fence.Check, fence
	// The health report opens each site through the fence's proxy, as runs do.
	svc.Probe = health.Prober{Proxy: &url.URL{Scheme: "http", Host: "tiny-egress." + cfg.Namespace + ".svc:3128"}}.Probe
	if cfg.NoEgressFence {
		log.Print("warning: --no-egress-fence: runs start without the egress fence, agents can reach any host")
		svc.Fence = nil
		svc.Probe = health.Prober{}.Probe // no fence to go through
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	if p, err := st.Project(); err == nil {
		if err := svc.SyncHosts(ctx, p); err != nil {
			log.Printf("warning: %v", err)
		}
	}

	hub := live.NewHub()
	svc.LastFrame = hub.Latest

	// Re-adopt runs that were active before a restart.
	if err := svc.Reconcile(ctx, time.Now(), cfg.RunTimeout); err != nil {
		log.Printf("startup reconcile: %v", err)
	}
	// OnFinish is set before Watch starts so the goroutines never race on it.
	sch := &sched.Scheduler{Store: st, Runs: svc}
	sch.Sources = sched.Triggers(st, nil)
	svc.OnFinish = sch.Poke
	go svc.Watch(ctx, runs.DefaultPollInterval, cfg.RunTimeout)
	go sch.Run(ctx)

	go sweepLive(ctx, hub, 10*time.Second)
	mail := &inbox.Service{Store: st, Secrets: inbox.NewSecretStore(kc, cfg.Namespace)}
	svc.AgentKey = agentkey.NewSecretStore(kc, cfg.Namespace)
	// New issues get a first opinion with the project's own API key.
	svc.Triage = triage.Claude{Key: svc.AgentKey.APIKey}
	go triageLoop(ctx, svc, 2*time.Minute)
	go mail.Run(ctx)
	admin, worker := newServers(cfg, svc, st, hub, mail)
	return serve(ctx, []*http.Server{
		{Addr: cfg.AdminAddr, Handler: admin, ReadHeaderTimeout: 10 * time.Second},
		{Addr: cfg.WorkerAddr, Handler: worker, ReadHeaderTimeout: 10 * time.Second},
	})
}

// sweepLive drops idle runs' frames from the hub until ctx ends.
func sweepLive(ctx context.Context, hub *live.Hub, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			hub.Sweep(now)
		}
	}
}

// serve runs the servers until ctx ends or one fails to listen/serve, then
// shuts all of them down. It returns the first listener error, if any.
func serve(ctx context.Context, servers []*http.Server) error {
	errc := make(chan error, len(servers))
	for _, s := range servers {
		ln, err := net.Listen("tcp", s.Addr)
		if err != nil {
			errc <- fmt.Errorf("listen %s: %w", s.Addr, err)
			continue
		}
		go func(s *http.Server) {
			log.Printf("listening on %s", s.Addr)
			if err := s.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("serve %s: %w", s.Addr, err)
			}
		}(s)
	}
	var result error
	select {
	case <-ctx.Done():
	case result = <-errc:
	}
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, s := range servers {
		s.Shutdown(sctx)
	}
	return result
}
