package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/model"
)

// The deploy actions (see SCENARIOS DP-1 and DP-3).
const (
	deployMerged   = "merged"
	deployDeployed = "deployed"
	deployIdle     = "idle"
)

// ErrNotIdle is `fanin deploy idle` with a merge in flight.
var ErrNotIdle = errors.New("a merge is in flight")

func init() {
	register(Command{
		Name:    "deploy",
		Summary: "self-deploy record: deploy merged|deployed <state dir> <commit>, deploy idle",
		Run:     runDeploy,
	})
}

func runDeploy(ctx context.Context, g Globals, out cli.Output, args []string) error {
	const usage = "deploy needs an action: fanin deploy merged|deployed <state dir> <commit>, or fanin deploy idle"
	if len(args) == 0 {
		return cli.Usagef("%s", usage)
	}
	switch args[0] {
	case deployMerged, deployDeployed:
		if len(args) != 3 {
			return cli.Usagef("deploy %s needs the state dir and the commit: fanin deploy %s <state dir> <commit>",
				args[0], args[0])
		}
		if err := deploy.Mark(args[1], args[2], args[0] == deployDeployed); err != nil {
			return fmt.Errorf("deploy %s: %w", args[0], err)
		}
		out.Println("recorded " + args[0] + " " + args[2])
		return nil
	case deployIdle:
		c, err := daemonClient(g, "deploy")
		if err != nil {
			return err
		}
		snap, err := c.Snapshot(ctx)
		if err != nil {
			return fmt.Errorf("deploy idle: read the snapshot: %w", err)
		}
		if why := mergeInFlight(snap); why != "" {
			return fmt.Errorf("deploy idle: %w: %s; retry when it has landed", ErrNotIdle, why)
		}
		out.Println("idle")
		return nil
	}
	return cli.Usagef("unknown deploy action %q; %s", args[0], usage)
}

// mergeInFlight names what keeps a deploy waiting: a task in post-merge or a live project lock; "" when none.
func mergeInFlight(snap wire.Snapshot) string {
	for _, t := range snap.Tasks {
		if t.State == string(model.TaskPostMerge) {
			return "task " + t.ID + " is in post-merge"
		}
	}
	for _, l := range snap.Locks {
		if !l.Stale {
			return "project " + l.Project + " is locked by " + l.Holder
		}
	}
	return ""
}

// deployLine renders the running commit next to the merged one; "" when the daemon keeps no record.
func deployLine(d *wire.Deploy) string {
	if d == nil || d.Merged == "" {
		return ""
	}
	if d.Behind {
		return "deploy: BEHIND head: running " + d.Running + ", merged " + d.Merged
	}
	return "deploy: running " + d.Running + " is the merged head"
}
