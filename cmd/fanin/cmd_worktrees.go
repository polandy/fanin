package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/sweep"
)

// worktreesPad is the column padding of the worktree list.
const worktreesPad = 2

// worktreesRunner runs git for the list; tests replace it.
var worktreesRunner runtime.Runner = exec.Runner{}

func init() {
	register(Command{
		Name:    "worktrees",
		Summary: "list the linked worktrees of each project: path, branch, task state, pushed; deletes nothing",
		Run:     runWorktrees,
	})
}

func runWorktrees(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if g.Config == "" {
		return cli.Usagef("worktrees needs the config directory; set --config or $%s", envConfig)
	}
	cfg, err := config.Load(g.Config)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.Store, clock.Real{}, store.ReadOnly())
	if err != nil {
		return fmt.Errorf("worktrees: open the store %s: %w", cfg.Store, err)
	}
	defer func() { _ = st.Close() }()
	b := sweep.Backlog{Runner: worktreesRunner, StateOf: sweep.StateFromStore(st, sched.WorktreeOf(st))}
	var rows, sb strings.Builder
	rows.WriteString("PROJECT\tPATH\tBRANCH\tSTATE\tPUSHED\n")
	for _, p := range cfg.Projects {
		if len(args) > 0 && !slices.Contains(args, p.Name) {
			continue
		}
		entries, err := b.List(ctx, p)
		if err != nil {
			return fmt.Errorf("worktrees: list project %s: %w", p.Name, err)
		}
		for _, e := range entries {
			fmt.Fprintf(&rows, "%s\t%s\t%s\t%s\t%s\n", e.Project, e.Path, e.Branch, e.State, e.Pushed)
		}
	}
	tw := tabwriter.NewWriter(&sb, 0, 0, worktreesPad, ' ', 0)
	if _, err := tw.Write([]byte(rows.String())); err != nil {
		return fmt.Errorf("worktrees: render the table: %w", err)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("worktrees: render the table: %w", err)
	}
	out.Printf("%s", sb.String())
	return nil
}
