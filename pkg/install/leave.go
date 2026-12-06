package install

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	agentsv1 "github.com/tiny-systems/tiny/api/v1alpha1"
)

const (
	managedSelector   = managedByLabel + "=" + managedByValue + ",app.kubernetes.io/name=bp-director"
	runSessionLabel   = "boardingparty.io/run"
	sessionPodLabel   = "tinysystems.io/session"
	runPodPrefix      = "bp-run-"
	directorDataClaim = "bp-director-data"
)

// NewLeaveDeps builds Leave's clients from kube credentials.
func NewLeaveDeps(cfg *rest.Config) (LeaveDeps, error) {
	d := LeaveDeps{Poll: 2 * time.Second}
	var err error
	if d.Kube, err = kubernetes.NewForConfig(cfg); err != nil {
		return d, err
	}
	sc := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(sc); err != nil {
		return d, err
	}
	if err := agentsv1.AddToScheme(sc); err != nil {
		return d, err
	}
	d.Ctrl, err = ctrlclient.New(cfg, ctrlclient.Options{Scheme: sc})
	return d, err
}

// LeavePlan is what Leave would remove from a namespace: run Sessions and
// leftover run pods, then the director's objects (its data volume unless
// KeepData). Nothing tiny owns, and never the namespace.
type LeavePlan struct {
	Sessions []string
	RunPods  int
	Objects  []LeaveObject
	keepData bool
}

// PlanLeave lists what Leave would remove.
func PlanLeave(ctx context.Context, d LeaveDeps, o LeaveOptions) (*LeavePlan, error) {
	sessions, err := runSessionNames(ctx, d, o.Namespace)
	if err != nil {
		return nil, err
	}
	pods, err := runPodCount(ctx, d, o.Namespace)
	if err != nil {
		return nil, err
	}
	objs, err := collectObjects(ctx, d, o)
	if err != nil {
		return nil, err
	}
	return &LeavePlan{Sessions: sessions, RunPods: pods, Objects: objs, keepData: o.KeepData}, nil
}

// Empty reports whether there is nothing to remove.
func (p *LeavePlan) Empty() bool {
	return len(p.Sessions) == 0 && p.RunPods == 0 && len(p.Objects) == 0
}

// Describe writes the plan, one line per thing removed.
func (p *LeavePlan) Describe(out io.Writer, ns string) {
	fmt.Fprintf(out, "this will delete, in namespace %s:\n", clean(ns))
	for _, s := range p.Sessions {
		fmt.Fprintf(out, "  session %s (run)\n", clean(s))
	}
	if p.RunPods > 0 && len(p.Sessions) == 0 {
		fmt.Fprintf(out, "  %d leftover run pod(s) (waited for)\n", p.RunPods)
	}
	for _, ob := range p.Objects {
		fmt.Fprintf(out, "  %s %s\n", ob.Kind, clean(ob.Name))
	}
	if p.keepData {
		fmt.Fprintf(out, "keeping %s\n", directorDataClaim)
	}
}

// RemoveDirector carries out a plan: it scales the director to zero, deletes
// run Sessions (and any that started meanwhile), waits for their pods, then
// deletes the director's objects. Progress goes to out. It can be run again
// after a failure.
func RemoveDirector(ctx context.Context, d LeaveDeps, o LeaveOptions, p *LeavePlan, out io.Writer) error {
	deadline := time.Now().Add(o.Timeout)
	if err := stopDirector(ctx, d, o, deadline, out); err != nil {
		return err
	}
	// A run may have started since the plan was made (from an open board
	// while a prompt waited, or while the director shut down), so list again.
	deleted := map[string]bool{}
	if err := deleteRunSessions(ctx, d, o, deleted, out); err != nil {
		return err
	}
	if err := waitRunsGone(ctx, d, o, deadline, deleted, out); err != nil {
		return err
	}
	for _, ob := range p.Objects {
		if err := ob.del(ctx); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete %s %s: %w", ob.Kind, ob.Name, err)
		}
		fmt.Fprintf(out, "deleted %s %s\n", ob.Kind, clean(ob.Name))
	}
	return nil
}

// Leave plans and removes the director from a namespace without asking:
// callers confirm first. It says "nothing to remove" when there is none.
func Leave(ctx context.Context, d LeaveDeps, o LeaveOptions, out io.Writer) error {
	p, err := PlanLeave(ctx, d, o)
	if err != nil {
		return err
	}
	if p.Empty() {
		fmt.Fprintln(out, "nothing to remove")
		return nil
	}
	p.Describe(out, o.Namespace)
	return RemoveDirector(ctx, d, o, p, out)
}

// LeaveDeps is everything leave touches, so it can be tested with fakes.
type LeaveDeps struct {
	Kube kubernetes.Interface
	Ctrl ctrlclient.Client // knows agentsv1
	Poll time.Duration
}

type LeaveOptions struct {
	Namespace string
	KeepData  bool // keep the director's data volume
	Timeout   time.Duration
}

// LeaveObject is one director object to delete.
type LeaveObject struct {
	Kind, Name string
	del        func(ctx context.Context) error
}

// collectObjects finds what boardingparty installed, in deletion order: the
// labelled objects plus, for installs made before the labels existed, the six
// by name. It never selects anything tiny owns.
func collectObjects(ctx context.Context, d LeaveDeps, o LeaveOptions) ([]LeaveObject, error) {
	ns := o.Namespace
	sel := metav1.ListOptions{LabelSelector: managedSelector}
	var out []LeaveObject
	add := func(kind string, list func() ([]string, error), names []string, del func(ctx context.Context, name string) error) error {
		found, err := list()
		if err != nil {
			return fmt.Errorf("list %s: %w", kind, err)
		}
		seen := map[string]bool{}
		for _, n := range append(found, names...) {
			if seen[n] {
				continue
			}
			seen[n] = true
			n := n
			out = append(out, LeaveObject{Kind: kind, Name: n, del: func(ctx context.Context) error { return del(ctx, n) }})
		}
		return nil
	}
	type spec struct {
		kind   string
		legacy string
		list   func() ([]string, error)
		get    func(ctx context.Context, name string) error
		del    func(ctx context.Context, name string) error
	}
	names := func(n int, f func(i int) string) []string {
		r := make([]string, n)
		for i := range r {
			r[i] = f(i)
		}
		return r
	}
	specs := []spec{
		{"deployment", directorDeploy, func() ([]string, error) {
			l, err := d.Kube.AppsV1().Deployments(ns).List(ctx, sel)
			if err != nil {
				return nil, err
			}
			return names(len(l.Items), func(i int) string { return l.Items[i].Name }), nil
		}, func(ctx context.Context, n string) error {
			_, err := d.Kube.AppsV1().Deployments(ns).Get(ctx, n, metav1.GetOptions{})
			return err
		}, func(ctx context.Context, n string) error {
			return d.Kube.AppsV1().Deployments(ns).Delete(ctx, n, metav1.DeleteOptions{})
		}},
		{"service", directorDeploy, func() ([]string, error) {
			l, err := d.Kube.CoreV1().Services(ns).List(ctx, sel)
			if err != nil {
				return nil, err
			}
			return names(len(l.Items), func(i int) string { return l.Items[i].Name }), nil
		}, func(ctx context.Context, n string) error {
			_, err := d.Kube.CoreV1().Services(ns).Get(ctx, n, metav1.GetOptions{})
			return err
		}, func(ctx context.Context, n string) error {
			return d.Kube.CoreV1().Services(ns).Delete(ctx, n, metav1.DeleteOptions{})
		}},
		{"rolebinding", directorDeploy, func() ([]string, error) {
			l, err := d.Kube.RbacV1().RoleBindings(ns).List(ctx, sel)
			if err != nil {
				return nil, err
			}
			return names(len(l.Items), func(i int) string { return l.Items[i].Name }), nil
		}, func(ctx context.Context, n string) error {
			_, err := d.Kube.RbacV1().RoleBindings(ns).Get(ctx, n, metav1.GetOptions{})
			return err
		}, func(ctx context.Context, n string) error {
			return d.Kube.RbacV1().RoleBindings(ns).Delete(ctx, n, metav1.DeleteOptions{})
		}},
		{"role", directorDeploy, func() ([]string, error) {
			l, err := d.Kube.RbacV1().Roles(ns).List(ctx, sel)
			if err != nil {
				return nil, err
			}
			return names(len(l.Items), func(i int) string { return l.Items[i].Name }), nil
		}, func(ctx context.Context, n string) error {
			_, err := d.Kube.RbacV1().Roles(ns).Get(ctx, n, metav1.GetOptions{})
			return err
		}, func(ctx context.Context, n string) error {
			return d.Kube.RbacV1().Roles(ns).Delete(ctx, n, metav1.DeleteOptions{})
		}},
		{"serviceaccount", directorDeploy, func() ([]string, error) {
			l, err := d.Kube.CoreV1().ServiceAccounts(ns).List(ctx, sel)
			if err != nil {
				return nil, err
			}
			return names(len(l.Items), func(i int) string { return l.Items[i].Name }), nil
		}, func(ctx context.Context, n string) error {
			_, err := d.Kube.CoreV1().ServiceAccounts(ns).Get(ctx, n, metav1.GetOptions{})
			return err
		}, func(ctx context.Context, n string) error {
			return d.Kube.CoreV1().ServiceAccounts(ns).Delete(ctx, n, metav1.DeleteOptions{})
		}},
		{"secret", adminSecret, func() ([]string, error) {
			l, err := d.Kube.CoreV1().Secrets(ns).List(ctx, sel)
			if err != nil {
				return nil, err
			}
			return names(len(l.Items), func(i int) string { return l.Items[i].Name }), nil
		}, func(ctx context.Context, n string) error {
			_, err := d.Kube.CoreV1().Secrets(ns).Get(ctx, n, metav1.GetOptions{})
			return err
		}, func(ctx context.Context, n string) error {
			return d.Kube.CoreV1().Secrets(ns).Delete(ctx, n, metav1.DeleteOptions{})
		}},
	}
	if !o.KeepData {
		specs = append(specs, spec{"persistentvolumeclaim", directorDataClaim, func() ([]string, error) {
			l, err := d.Kube.CoreV1().PersistentVolumeClaims(ns).List(ctx, sel)
			if err != nil {
				return nil, err
			}
			return names(len(l.Items), func(i int) string { return l.Items[i].Name }), nil
		}, func(ctx context.Context, n string) error {
			_, err := d.Kube.CoreV1().PersistentVolumeClaims(ns).Get(ctx, n, metav1.GetOptions{})
			return err
		}, func(ctx context.Context, n string) error {
			return d.Kube.CoreV1().PersistentVolumeClaims(ns).Delete(ctx, n, metav1.DeleteOptions{})
		}})
	}
	// The namespace guard rails are labelled from their first release, so
	// there is no unlabelled legacy name to look for.
	specs = append(specs,
		spec{"limitrange", "", func() ([]string, error) {
			l, err := d.Kube.CoreV1().LimitRanges(ns).List(ctx, sel)
			if err != nil {
				return nil, err
			}
			return names(len(l.Items), func(i int) string { return l.Items[i].Name }), nil
		}, nil, func(ctx context.Context, n string) error {
			return d.Kube.CoreV1().LimitRanges(ns).Delete(ctx, n, metav1.DeleteOptions{})
		}},
		spec{"resourcequota", "", func() ([]string, error) {
			l, err := d.Kube.CoreV1().ResourceQuotas(ns).List(ctx, sel)
			if err != nil {
				return nil, err
			}
			return names(len(l.Items), func(i int) string { return l.Items[i].Name }), nil
		}, nil, func(ctx context.Context, n string) error {
			return d.Kube.CoreV1().ResourceQuotas(ns).Delete(ctx, n, metav1.DeleteOptions{})
		}},
	)
	for _, s := range specs {
		var legacy []string
		if s.get == nil {
			// labelled-only kind
		} else if err := s.get(ctx, s.legacy); err == nil {
			legacy = []string{s.legacy}
		} else if !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("get %s %s: %w", s.kind, s.legacy, err)
		}
		if err := add(s.kind, s.list, legacy, s.del); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func runSessionNames(ctx context.Context, d LeaveDeps, ns string) ([]string, error) {
	l := &agentsv1.SessionList{}
	if err := d.Ctrl.List(ctx, l, ctrlclient.InNamespace(ns), ctrlclient.HasLabels{runSessionLabel}); err != nil {
		if meta.IsNoMatchError(err) {
			return nil, nil // tiny's Session CRD is gone, so there are no runs
		}
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	r := make([]string, 0, len(l.Items))
	for _, s := range l.Items {
		r = append(r, s.Name)
	}
	return r, nil
}

func runPodCount(ctx context.Context, d LeaveDeps, ns string) (int, error) {
	l, err := d.Kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: "app=tiny-session," + sessionPodLabel})
	if err != nil {
		return 0, fmt.Errorf("list pods: %w", err)
	}
	n := 0
	for _, p := range l.Items {
		if strings.HasPrefix(p.Labels[sessionPodLabel], runPodPrefix) {
			n++
		}
	}
	return n, nil
}

// stopDirector scales the director to zero and waits for its pods to go, so it
// can't start a new run while leave removes the old ones. A missing
// Deployment is skipped.
func stopDirector(ctx context.Context, d LeaveDeps, o LeaveOptions, deadline time.Time, out io.Writer) error {
	deps := d.Kube.AppsV1().Deployments(o.Namespace)
	dep, err := deps.Get(ctx, directorDeploy, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get deployment %s: %w", directorDeploy, err)
	}
	zero := int32(0)
	if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 0 {
		dep.Spec.Replicas = &zero
		if _, err := deps.Update(ctx, dep, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("scale deployment %s to 0: %w", directorDeploy, err)
		}
		fmt.Fprintf(out, "scaled deployment %s to 0\n", directorDeploy)
	}
	for {
		l, err := d.Kube.CoreV1().Pods(o.Namespace).List(ctx, metav1.ListOptions{LabelSelector: directorSelector})
		if err != nil {
			return fmt.Errorf("list pods: %w", err)
		}
		if len(l.Items) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %d director pod(s) to go; the director is scaled to 0 and still installed, remove it again", len(l.Items))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.Poll):
		}
	}
}

// deleteRunSessions deletes every run Session currently listed that is not in
// done, and records it there.
func deleteRunSessions(ctx context.Context, d LeaveDeps, o LeaveOptions, done map[string]bool, out io.Writer) error {
	names, err := runSessionNames(ctx, d, o.Namespace)
	if err != nil {
		return err
	}
	prop := metav1.DeletePropagationForeground
	for _, name := range names {
		if done[name] {
			continue
		}
		s := &agentsv1.Session{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: o.Namespace}}
		if err := d.Ctrl.Delete(ctx, s, ctrlclient.PropagationPolicy(prop)); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete session %s: %w", name, err)
		}
		done[name] = true
		fmt.Fprintf(out, "deleted session %s\n", clean(name))
	}
	return nil
}

func waitRunsGone(ctx context.Context, d LeaveDeps, o LeaveOptions, deadline time.Time, done map[string]bool, out io.Writer) error {
	for {
		if err := deleteRunSessions(ctx, d, o, done, out); err != nil {
			return err
		}
		s, err := runSessionNames(ctx, d, o.Namespace)
		if err != nil {
			return err
		}
		p, err := runPodCount(ctx, d, o.Namespace)
		if err != nil {
			return err
		}
		if len(s) == 0 && p == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %d run session(s) and %d run pod(s) to go; the director is scaled to 0 and still installed, remove it again", len(s), p)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.Poll):
		}
	}
}
