package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/boarding-party/boardingparty/pkg/install"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/client-go/rest"

	"github.com/boarding-party/boardingparty/internal/board"
	"github.com/boarding-party/boardingparty/internal/devdirector"
)

// kubeForwarder is board.Forwarder over a kube port-forward to the director pod.
type kubeForwarder struct {
	cfg *rest.Config
	ns  string

	mu   sync.Mutex
	stop func()
}

func (f *kubeForwarder) Open(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stop != nil {
		f.stop()
		f.stop = nil
	}
	base, stop, err := forward(ctx, f.cfg, f.ns, directorSelector, adminPort)
	if err != nil {
		return "", err
	}
	f.stop = stop
	return base, nil
}

func (f *kubeForwarder) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stop != nil {
		f.stop()
		f.stop = nil
	}
}

// openBrowser opens url in the default browser; a variable so tests don't.
var openBrowser = func(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

type boardOpts struct {
	port       int
	noOpen     bool
	adminToken string
	// target is where this CLI reached the director, for the board's
	// "AI assistants" lines. Nil for the dev director.
	target *board.Target
	// remove deletes the project from the cluster, for the board's Delete
	// project button. Nil for the dev director.
	remove func(ctx context.Context, out io.Writer) error
	router *stdinRouter // terminal lines for remove's confirmation
	// in, when set (stdin on a terminal), gives a fresh link on each Enter.
	in io.Reader
}

// runBoard serves the UI until ctx is done, then shuts the server and the
// forward down. The director must already be installed.
func runBoard(ctx context.Context, fw board.Forwarder, o boardOpts, out io.Writer) error {
	p := board.NewProxy(fw, o.adminToken)
	if err := p.Start(ctx); err != nil {
		return fmt.Errorf("connect to the director: %w", err)
	}
	defer p.Close()
	fmt.Fprintln(out, "✓ director ready")

	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(o.port)))
	if err != nil {
		return fmt.Errorf("listen on 127.0.0.1:%d: %w", o.port, err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	h, err := board.NewHandler(board.Config{Port: port, Proxy: p, Target: o.target, Remove: o.remove})
	if err != nil {
		l.Close()
		return err
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(l) }()

	// The launch key is printed here and nowhere else; it works once.
	link := func() (string, error) {
		key, err := h.NewLink()
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("http://127.0.0.1:%d/?key=%s", port, key), nil
	}
	url, err := link()
	if err != nil {
		srv.Close()
		return err
	}
	fmt.Fprintf(out, "→ %s\n", url)
	if !o.noOpen {
		if err := openBrowser(url); err != nil {
			fmt.Fprintln(out, "couldn't open a browser; open the link above")
		}
	}
	if o.in != nil {
		fmt.Fprintln(out, "the link works once; press Enter for a new link")
		go func() {
			sc := bufio.NewScanner(o.in)
			for sc.Scan() {
				if ctx.Err() != nil {
					return
				}
				if o.router != nil && o.router.take(sc.Text()) {
					continue
				}
				if u, err := link(); err == nil {
					fmt.Fprintf(out, "→ %s\n", u)
				}
			}
		}()
	}

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close() // a video stream still open; cut it
	}
	if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// serveBoard installs or upgrades the director if needed, then serves the
// board until ctx is done.
func (g *globals) serveBoard(ctx context.Context, cfg *rest.Config, ns string, o boardOpts, out io.Writer) error {
	if err := g.ensure(ctx, cfg, ns); err != nil {
		return err
	}
	var err error
	if o.adminToken, err = g.token(ctx, cfg, ns); err != nil {
		return err
	}
	if isTerminal() {
		o.in = os.Stdin
	}
	o.target = &board.Target{Context: g.kubeContext, Namespace: ns}
	if o.target.Context == "" {
		if _, cur, err := kubeContexts(); err == nil {
			o.target.Context = cur
		}
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	// Deleting needs this terminal too: anything the board's origin serves
	// (artifacts, the trace viewer) could post the board's request, but
	// only the person at the terminal can type here.
	if o.in != nil {
		o.router = &stdinRouter{}
		o.remove = confirmedRemove(o.router, ns, out, func(rctx context.Context, w io.Writer) error {
			d, err := install.NewLeaveDeps(cfg)
			if err != nil {
				return err
			}
			if err := install.Leave(rctx, d, install.LeaveOptions{Namespace: ns, Timeout: 3 * time.Minute}, io.MultiWriter(w, out)); err != nil {
				return err
			}
			// The director is gone, so is the board: stop once the page
			// has had the last line.
			time.AfterFunc(3*time.Second, stop)
			return nil
		})
	}
	return runBoard(ctx, &kubeForwarder{cfg: cfg, ns: ns}, o, out)
}

// stdinRouter hands the next terminal line to whoever asks for one (the
// board's delete confirmation); with nobody asking, Enter gives a new link.
type stdinRouter struct {
	mu     sync.Mutex
	waiter chan string
}

// take gives line to the asker, if there is one.
func (r *stdinRouter) take(line string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.waiter == nil {
		return false
	}
	r.waiter <- line
	r.waiter = nil
	return true
}

// ask waits for the next line, up to timeout.
func (r *stdinRouter) ask(ctx context.Context, timeout time.Duration) (string, error) {
	ch := make(chan string, 1)
	r.mu.Lock()
	if r.waiter != nil {
		r.mu.Unlock()
		return "", errors.New("the terminal is already asking")
	}
	r.waiter = ch
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.waiter == ch {
			r.waiter = nil
		}
		r.mu.Unlock()
	}()
	select {
	case line := <-ch:
		return line, nil
	case <-time.After(timeout):
		return "", errors.New("no answer in the terminal")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// confirmedRemove runs remove once the namespace is typed in the terminal.
func confirmedRemove(r *stdinRouter, ns string, term io.Writer, remove func(context.Context, io.Writer) error) func(context.Context, io.Writer) error {
	return func(ctx context.Context, w io.Writer) error {
		fmt.Fprintln(w, "Confirm in the terminal running boardingparty board: type the namespace there and press Enter.")
		fmt.Fprintf(term, "\nThe board asks to DELETE the project in %s: the director and all its data. Type %s and press Enter to delete it, anything else to keep it: ", clean(ns), clean(ns))
		line, err := r.ask(ctx, 2*time.Minute)
		if err != nil || strings.TrimSpace(line) != ns {
			fmt.Fprintln(term, "not deleted")
			return errors.New("not confirmed in the terminal, so nothing was deleted")
		}
		fmt.Fprintf(term, "deleting the project in %s\n", clean(ns))
		return remove(ctx, w)
	}
}

func newBoard(g *globals) *cobra.Command {
	var o boardOpts
	var dev, devEmpty bool
	cmd := &cobra.Command{
		Use:   "board",
		Short: "Open the boardingparty UI in your browser",
		Long: "Serves the UI on 127.0.0.1 and connects it to the director. The printed link\n" +
			"carries a single-use key (valid 10 minutes); press Enter for another. Ctrl-C stops it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if dev {
				if g.namespace != "" || g.kubeContext != "" {
					return errors.New("--dev-director runs without a cluster; drop -n/--context")
				}
				return runDevBoard(ctx, o, devEmpty, cmd.OutOrStdout())
			}
			if err := g.chooseTarget(ctx); err != nil {
				return err
			}
			cfg, ns, err := g.kubeConfig()
			if err != nil {
				return err
			}
			return g.serveBoard(ctx, cfg, ns, o, cmd.OutOrStdout())
		},
	}
	cmd.Flags().IntVar(&o.port, "port", 0, "local port (0 = any free port)")
	cmd.Flags().BoolVar(&o.noOpen, "no-open", false, "don't open a browser")
	cmd.Flags().BoolVar(&dev, "dev-director", false, "serve a fake in-process director (no cluster) for checking the UI")
	_ = cmd.Flags().MarkHidden("dev-director")
	cmd.Flags().BoolVar(&devEmpty, "dev-empty", false, "with --dev-director: start with no project, as a new project does")
	_ = cmd.Flags().MarkHidden("dev-empty")
	return cmd
}

// runDevBoard serves the UI over an in-process director with fake runs and a
// sample project. It never touches kube.
func runDevBoard(ctx context.Context, o boardOpts, empty bool, out io.Writer) error {
	sample := devdirector.SampleProject()
	if empty {
		sample = nil
	}
	d, err := devdirector.Start(ctx, sample, devdirector.RunDuration)
	if err != nil {
		return err
	}
	defer d.Close()
	fmt.Fprintln(out, "dev director: no cluster, fake runs")
	o.adminToken = d.Token
	if isTerminal() {
		o.in = os.Stdin
	}
	return runBoard(ctx, devdirector.Forwarder{Base: d.Base}, o, out)
}
