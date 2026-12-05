package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/polandy/fanin/internal/cli"
)

// runTaskScope adds paths to the allowed_paths of a task: fanin task scope <task> --allow PATH [--allow PATH]
// (SCENARIOS OA-50).
func runTaskScope(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "task scope needs one task and at least one path: fanin task scope <task> --allow PATH [--allow PATH]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := flag.NewFlagSet("task scope", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var allow listFlag
	fs.Var(&allow, "allow", "repo-relative path or glob to add to the task's scope (repeatable)")
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || len(allow) == 0 {
		return cli.Usagef("%s", usage)
	}
	c, err := daemonClient(g, "task scope")
	if err != nil {
		return err
	}
	ack, err := c.WidenScope(ctx, id, allow)
	if err != nil {
		return fmt.Errorf("task scope %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}
