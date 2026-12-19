package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
)

// printTaskHistory prints every task of q's ended state, newest first, following next_cursor (SCENARIOS AC-17).
func printTaskHistory(ctx context.Context, c *client.Client, out cli.Output, q client.TaskHistoryQuery) error {
	for {
		p, err := c.TaskHistory(ctx, q)
		if err != nil {
			return taskError("task list", err)
		}
		printTasks(out, p.Tasks)
		if p.NextCursor == "" {
			return nil
		}
		q.Cursor = p.NextCursor
	}
}

// runTaskEvents prints every event of one task, oldest first, a page of --limit at a time (SCENARIOS AC-17).
func runTaskEvents(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("task "+taskEvents, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	limit := fs.Int("limit", wire.ListPageSize, "events per page")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("task events needs a task id: fanin task events <id> [--limit N]")
	}
	id := args[0]
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("task events takes one task id: fanin task events <id> [--limit N]")
	}
	if *limit < 1 {
		return cli.Usagef("task events: --limit %d is no page size; pass 1 to %d", *limit, wire.ListPageMax)
	}
	c, err := daemonClient(g, "task events")
	if err != nil {
		return err
	}
	cursor := ""
	for {
		p, err := c.TaskEvents(ctx, id, *limit, cursor)
		if err != nil {
			return taskError("task events "+id, err)
		}
		if p.EventsPruned > 0 {
			out.Println(fmt.Sprintf("older events pruned: %d", p.EventsPruned))
		}
		for _, ev := range p.Events {
			out.Println(fmt.Sprintf("%d\t%s\t%s\t%s", ev.Seq, ev.At.Format(time.RFC3339), ev.Type, ev.Detail))
		}
		if p.NextCursor == "" {
			return nil
		}
		cursor = p.NextCursor
	}
}

// printTasks prints one line per task: id, project, state, title and what else is set.
func printTasks(out cli.Output, tasks []wire.Task) {
	for _, t := range tasks {
		line := fmt.Sprintf("%s\t%s\t%s\t%s", t.ID, t.Project, t.State, t.Title)
		if len(t.After) > 0 {
			line += "\tafter " + strings.Join(t.After, ",")
		}
		if t.AfterError != "" {
			line += "\tafter unresolved: " + t.AfterError
		}
		if t.Priority != "" && t.Priority != string(model.PriorityNormal) {
			line += "\tpriority " + t.Priority
		}
		if t.ModelRule != "" {
			line += fmt.Sprintf("\tmodel %s (%s)", t.Model, t.ModelRule)
		}
		if t.Milestone != "" {
			line += "\tmilestone " + t.Milestone
		}
		if t.Lane != "" {
			line += "\tlane " + t.Lane
		}
		out.Println(line)
	}
}
