package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/polandy/fanin/internal/cli"
)

// The lines of fanin deploy drain (SCENARIOS DP-19).
const (
	deployDrainLine  = "deploy drain until "
	deployDrainEmpty = "nothing in flight; fanin deploy ready decides the restart"
	deployDrainBusy  = "in flight:"
)

// runDeployDrain runs fanin deploy drain --for DURATION: fanind starts no worker and answers or resumes nothing by
// itself until the drain expires; it prints the deadline and what is in flight.
func runDeployDrain(ctx context.Context, g Globals, out cli.Output, args []string) error {
	const usage = "deploy drain needs a duration: fanin deploy drain --for DURATION, e.g. --for 2h"
	fs := flag.NewFlagSet("deploy drain", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	span := fs.Duration("for", 0, "how long fanind starts no new work")
	if err := fs.Parse(args); err != nil {
		return cli.Usagef("%v; %s", err, usage)
	}
	if fs.NArg() != 0 {
		return cli.Usagef("%s", usage)
	}
	if *span <= 0 {
		return cli.Usagef("deploy drain --for %s is no duration above zero; use e.g. --for 2h or --for 90m", *span)
	}
	c, err := daemonClient(g, "deploy drain")
	if err != nil {
		return err
	}
	if _, err := c.DeployDrain(ctx, *span); err != nil {
		return fmt.Errorf("deploy drain: %w", err)
	}
	snap, err := c.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("deploy drain: read the snapshot: %w", err)
	}
	if snap.Drain.Deploy == nil {
		return fmt.Errorf("deploy drain: fanind started the drain but the snapshot shows none; check `fanin status` and retry")
	}
	out.Println(deployDrainLine + snap.Drain.Deploy.Until.UTC().Format(time.RFC3339))
	why := notRestartSafe(snap)
	if len(why) == 0 {
		out.Println(deployDrainEmpty)
		return nil
	}
	out.Println(deployDrainBusy)
	for _, w := range why {
		out.Println("  " + w)
	}
	return nil
}
