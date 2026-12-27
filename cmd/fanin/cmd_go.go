package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
)

func init() {
	register(Command{
		Name:    "go",
		Summary: "ask to release a ready task for merge: go <task> [--confirm]; it waits for fanin confirm",
		Run:     runGo,
	})
}

// runGo requests a go and prints the pending confirmation; --confirm approves it at once (SCENARIOS OA-76, OA-77).
func runGo(ctx context.Context, g Globals, out cli.Output, args []string) error {
	usage := "go needs exactly one task: fanin go <task> [--confirm]"
	fs := flag.NewFlagSet("go", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	confirm := fs.Bool("confirm", false, "approve the request at once with $"+envConfirmToken)
	task, err := oneTaskArg(fs, args, usage)
	if err != nil {
		return err
	}
	var approver *client.Client
	if *confirm {
		if approver, err = confirmClient(g, "go --confirm"); err != nil {
			return err
		}
	}
	c, err := daemonClient(g, "go")
	if err != nil {
		return err
	}
	conf, err := c.RequestGoAs(ctx, task, wire.GoRequest{Origin: client.OriginCLI, ApprovesNow: approver != nil})
	if err != nil {
		return fmt.Errorf("go %s: %w", task, err)
	}
	if approver != nil {
		return approveNow(ctx, approver, out, conf)
	}
	printPending(out, conf)
	return nil
}

// oneTaskArg parses fs from args, the task before or after the flags, and returns the one task.
func oneTaskArg(fs *flag.FlagSet, args []string, usage string) (string, error) {
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		args = append(args[1:], args[0])
	}
	if err := parseTaskFlags(fs, args); err != nil {
		return "", err
	}
	if fs.NArg() != 1 {
		return "", cli.Usagef("%s", usage)
	}
	return fs.Arg(0), nil
}
