package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/polandy/fanin/internal/cli"
)

// The lines of fanin drain (SCENARIOS DP-7); --cancel prints the API detail (DP-14).
const (
	drainedWord    = "drained"
	drainingHeader = "draining; in flight:"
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
	why := inFlight(snap)
	if len(why) == 0 {
		out.Println(drainedWord)
		return nil
	}
	out.Println(drainingHeader)
	for _, w := range why {
		out.Println("  " + w)
	}
	return nil
}
