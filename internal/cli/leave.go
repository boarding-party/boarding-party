package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/boarding-party/boardingparty/pkg/install"
)

type leaveOpts struct {
	install.LeaveOptions
	yes         bool
	interactive bool
	in          io.Reader
}

func confirm(in io.Reader, out io.Writer, q string) bool {
	fmt.Fprintf(out, "%s [y/N] ", q)
	line, _ := bufio.NewReader(in).ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes"
}

// runLeave removes everything boardingparty installed (install.Leave), after
// showing the plan and asking.
func runLeave(ctx context.Context, d install.LeaveDeps, o leaveOpts, out io.Writer) error {
	p, err := install.PlanLeave(ctx, d, o.LeaveOptions)
	if err != nil {
		return err
	}
	if p.Empty() {
		fmt.Fprintln(out, "nothing to remove")
		return nil
	}
	p.Describe(out, o.Namespace)
	if !o.yes {
		if !o.interactive {
			return errors.New("refusing to delete without confirmation: pass --yes")
		}
		if !confirm(o.in, out, "Delete these?") {
			fmt.Fprintln(out, "nothing deleted")
			return nil
		}
	}
	return install.RemoveDirector(ctx, d, o.LeaveOptions, p, out)
}

func newLeave(g *globals) *cobra.Command {
	var o leaveOpts
	cmd := &cobra.Command{
		Use:   "leave",
		Short: "Remove everything boardingparty installed",
		Long: "Stops any active run, waits for its Session and pods to go, then deletes the director\n" +
			"(Deployment, Service, RoleBinding, Role, ServiceAccount, admin Secret, LimitRange,\n" +
			"ResourceQuota) and its data volume.\n" +
			"Nothing tiny owns is touched.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := g.chooseTarget(cmd.Context()); err != nil {
				return err
			}
			cfg, ns, err := g.kubeConfig()
			if err != nil {
				return err
			}
			d, err := install.NewLeaveDeps(cfg)
			if err != nil {
				return err
			}
			o.Namespace, o.Timeout, o.in, o.interactive = ns, 3*time.Minute, os.Stdin, isTerminal()
			return runLeave(cmd.Context(), d, o, cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&o.KeepData, "keep-data", false, "keep the director's data volume")
	cmd.Flags().BoolVar(&o.yes, "yes", false, "don't ask for confirmation (required without a terminal)")
	return cmd
}
