package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
)

// runTaskCancel runs fanin task cancel <task> [--replacement ID | --cascade] [--reason TEXT] [--confirm]: it requests
// the cancel and prints the pending confirmation, or approves it at once with --confirm (SCENARIOS OA-8, OA-22, OA-76).
func runTaskCancel(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "task cancel needs exactly one task: fanin task cancel <task> [--replacement ID | --cascade] [--reason TEXT] [--confirm]"
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef("%s", usage)
	}
	id := args[0]
	fs := flag.NewFlagSet("task cancel", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repl := fs.String("replacement", "", "task that takes over the waits on the canceled one")
	reason := fs.String("reason", "", "why the task ends")
	cascade := fs.Bool("cascade", false, "also cancel the tasks that wait on it, recursively")
	confirm := fs.Bool("confirm", false, "approve the request at once with $"+envConfirmToken)
	if err := parseTaskFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", usage)
	}
	var approver *client.Client
	var err error
	if *confirm {
		if approver, err = confirmClient(g, "task cancel --confirm"); err != nil {
			return err
		}
	}
	c, err := daemonClient(g, "task cancel")
	if err != nil {
		return err
	}
	conf, err := c.RequestCancelAs(ctx, id, wire.CancelRequest{Reason: *reason, Replacement: *repl, Cascade: *cascade,
		Origin: client.OriginCLI, ApprovesNow: approver != nil})
	if err != nil {
		return fmt.Errorf("task cancel %s: %w", id, err)
	}
	if approver != nil {
		return approveNow(ctx, approver, out, conf)
	}
	printPending(out, conf)
	return nil
}
