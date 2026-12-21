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

// runTaskEvents prints the newest --limit events of one task, oldest first (SCENARIOS AC-17). It reads the pages
// of wire.ListPageSize to the end and keeps only the last --limit events.
func runTaskEvents(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("task "+taskEvents, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	limit := fs.Int("limit", wire.ListPageSize, "newest events to print")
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
		return cli.Usagef("task events: --limit %d is no event count; pass 1 or more", *limit)
	}
	c, err := daemonClient(g, "task events")
	if err != nil {
		return err
	}
	var tail []wire.Event
	pruned := 0
	total := 0
	cursor := ""
	for {
		p, err := c.TaskEvents(ctx, id, wire.ListPageSize, cursor)
		if err != nil {
			return taskError("task events "+id, err)
		}
		if p.EventsPruned > 0 {
			pruned = p.EventsPruned
		}
		total += len(p.Events)
		tail = append(tail, p.Events...)
		if len(tail) > *limit {
			tail = tail[len(tail)-*limit:]
		}
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}
	if pruned > 0 && total <= *limit {
		out.Println(fmt.Sprintf("older events pruned: %d", pruned))
	}
	for _, ev := range tail {
		out.Println(fmt.Sprintf("%d\t%s\t%s\t%s", ev.Seq, ev.At.Format(time.RFC3339), ev.Type, ev.Detail))
	}
	return nil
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
