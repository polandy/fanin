package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/cli"
)

// The lines of fanin drain (SCENARIOS DP-7).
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
	if len(args) != 0 {
		return cli.Usagef("drain takes no arguments: fanin drain")
	}
	c, err := daemonClient(g, "drain")
	if err != nil {
		return err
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
