package main

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/sweep"
)

// The lines of fanin sweep (SCENARIOS SW-14, SW-16).
const (
	sweepNothing = "nothing is stuck: no open resource carries a last_error"
	sweepAsked   = "reaper pass requested; fanin sweep lists what it could not remove"
)

func init() {
	register(Command{
		Name:    "sweep",
		Summary: "list the resources the reaper could not remove (last_error); --now asks for a reaper pass",
		Run:     runSweep,
	})
}

func runSweep(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("sweep", flag.ContinueOnError)
	fs.SetOutput(out.Err)
	now := fs.Bool("now", false, "ask fanind for one reaper pass instead of listing")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("sweep: %v; usage: fanin sweep [--now]", err)
	}
	if fs.NArg() > 0 {
		return cli.Usagef("sweep takes flags only; got extra %q", fs.Args())
	}
	if *now {
		c, err := daemonClient(g, "sweep")
		if err != nil {
			return err
		}
		if _, err := c.Reap(ctx); err != nil {
			return fmt.Errorf("sweep: %w", err)
		}
		out.Println(sweepAsked)
		return nil
	}
	return listStuck(ctx, g, out)
}

// listStuck prints the open resources with a last_error, read-only from the store.
func listStuck(ctx context.Context, g Globals, out cli.Output) error {
	if g.Config == "" {
		return cli.Usagef("sweep needs the config directory; set --config or $%s", envConfig)
	}
	cfg, err := config.Load(g.Config)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.Store, clock.Real{}, store.ReadOnly())
	if err != nil {
		return fmt.Errorf("sweep: open the store %s: %w", cfg.Store, err)
	}
	defer func() { _ = st.Close() }()
	names := make([]string, 0, len(cfg.Projects))
	for _, p := range cfg.Projects {
		names = append(names, p.Name)
	}
	stuck, err := sweep.Stuck(ctx, st, names)
	if err != nil {
		return err
	}
	if len(stuck) == 0 {
		out.Println(sweepNothing)
		return nil
	}
	var rows, sb strings.Builder
	rows.WriteString("PROJECT\tKIND\tLOCATOR\tTASK\tERROR\n")
	for _, r := range stuck {
		fmt.Fprintf(&rows, "%s\t%s\t%s\t%s\t%s\n", r.Project, r.Kind, r.Locator, r.TaskID, r.LastError)
	}
	tw := tabwriter.NewWriter(&sb, 0, 0, worktreesPad, ' ', 0)
	if _, err := tw.Write([]byte(rows.String())); err != nil {
		return fmt.Errorf("sweep: render the table: %w", err)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("sweep: render the table: %w", err)
	}
	out.Printf("%s", sb.String())
	return nil
}
