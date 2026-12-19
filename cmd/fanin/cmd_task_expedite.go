package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
)

// runTaskExpedite runs fanin task expedite <task> [--reason TEXT] [--force] [--now]; --force enters the fix lane
// although an open lane task fixes the same cause, --now starts the task at the next dispatch pass (SCENARIOS OA-32,
// CH-39, OA-95).
func runTaskExpedite(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "task expedite needs exactly one task: fanin task expedite <task> [--reason TEXT] [--force] [--now]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := flag.NewFlagSet("task expedite", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	reason := fs.String("reason", "", "why the task starts now")
	force := fs.Bool("force", false, "enter the fix lane although an open lane task fixes the same cause")
	now := fs.Bool("now", false, "start the task at the next dispatch pass, past the serial rule and a full fix lane")
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", usage)
	}
	c, err := daemonClient(g, "task expedite")
	if err != nil {
		return err
	}
	ack, err := c.ExpediteTask(ctx, id, *reason, *force, *now)
	if err != nil {
		return fmt.Errorf("task expedite %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}

// runTaskPriority sets the priority of a queued task (SCENARIOS OA-20).
// runTaskLane runs fanin task lane <task> <lane>: it re-tags a queued task into a lane of its project (SCENARIOS CH-66).
func runTaskLane(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) != 2 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("task lane needs a task and a lane: fanin task lane <task> <lane>")
	}
	id := args[0]
	c, err := daemonClient(g, "task lane")
	if err != nil {
		return err
	}
	ack, err := c.SetLane(ctx, id, args[1])
	if err != nil {
		return taskError("task lane "+id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}

func runTaskPriority(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) != 2 {
		return cli.Usagef("task priority needs a task and a priority: fanin task priority <task> %s|%s|%s",
			model.PriorityHigh, model.PriorityNormal, model.PriorityLow)
	}
	id := args[0]
	p, err := model.ParsePriority(args[1])
	if err != nil {
		return cli.Usagef("task priority %s: %v; use %s, %s or %s", id, err, model.PriorityHigh, model.PriorityNormal,
			model.PriorityLow)
	}
	c, err := daemonClient(g, "task priority")
	if err != nil {
		return err
	}
	ack, err := c.SetPriority(ctx, id, string(p))
	if err != nil {
		return fmt.Errorf("task priority %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}
