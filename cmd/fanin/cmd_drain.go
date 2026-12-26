package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/drain"
)

// The lines of fanin drain after api.DrainNotice (SCENARIOS DP-7); --cancel prints the API detail (DP-14).
const (
	drainedWord   = "drained"
	waitingHeader = "waiting for:"
	goesOnHeader  = "gates and merges continue:"
	// holdHeader is the one header of the verify hold (SCENARIOS RP-53).
	holdHeader = api.HoldNotice + " Waiting for:"
)

func init() {
	register(Command{
		Name:    "drain",
		Summary: "drain fanind for a restart: start no new work, list what is still in flight",
		Run:     runDrain,
	})
}

func runDrain(ctx context.Context, g Globals, out cli.Output, args []string) error {
	fs := flag.NewFlagSet("drain", flag.ContinueOnError)
	fs.SetOutput(out.Err)
	cancel := fs.Bool("cancel", false, "end a drain: fanind starts new work again (no-op when it does not drain)")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("drain: %v; usage: fanin drain [--cancel]", err)
	}
	if fs.NArg() != 0 {
		return cli.Usagef("drain takes no arguments besides --cancel: fanin drain [--cancel]")
	}
	c, err := daemonClient(g, "drain")
	if err != nil {
		return err
	}
	if *cancel {
		ack, err := c.DrainCancel(ctx)
		if err != nil {
			return fmt.Errorf("drain --cancel: %w", err)
		}
		out.Println(ack.Detail)
		return nil
	}
	if _, err := c.Drain(ctx); err != nil {
		return fmt.Errorf("drain: %w", err)
	}
	snap, err := c.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("drain: read the snapshot: %w", err)
	}
	if snap.Drain.Stage == string(drain.StageVerifyHold) {
		verifies, _ := deploy.Drain(deploy.Phases{Verifying: snap.Drain.Verifying})
		printList(out, holdHeader, verifies)
		return nil
	}
	waits, goesOn := deploy.Drain(phases(snap))
	out.Println(api.DrainNotice)
	if len(waits) == 0 {
		out.Println(drainedWord)
	} else {
		printList(out, waitingHeader, waits)
	}
	if len(goesOn) > 0 {
		printList(out, goesOnHeader, goesOn)
	}
	return nil
}

// printList prints header and one indented line per item.
func printList(out cli.Output, header string, items []string) {
	out.Println(header)
	for _, it := range items {
		out.Println("  " + it)
	}
}
