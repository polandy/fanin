package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/scope"
)

// runTaskScope runs fanin task scope <task> --add GLOB... [--reason TEXT] (SCENARIOS SC-3).
func runTaskScope(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "task scope needs a task and at least one --add: fanin task scope <task> --add GLOB [--add GLOB] [--reason TEXT]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := flag.NewFlagSet("task scope", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var add listFlag
	fs.Var(&add, "add", "repo-relative path or glob to add to allowed_paths; repeatable")
	reason := fs.String("reason", "", "why the scope widens")
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || len(add) == 0 {
		return cli.Usagef("%s", usage)
	}
	if err := scope.Validate(add); err != nil {
		return cli.Usagef("task scope %s: %v", id, err)
	}
	c, err := daemonClient(g, "task scope")
	if err != nil {
		return err
	}
	ack, err := c.WidenScope(ctx, id, add, *reason)
	if err != nil {
		return fmt.Errorf("task scope %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}
