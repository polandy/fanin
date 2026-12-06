package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/model"
)

// The deploy actions (see SCENARIOS DP-1, DP-3 and DP-5); idle is the former name of ready.
const (
	deployMerged   = "merged"
	deployDeployed = "deployed"
	deployReady    = "ready"
	deployIdle     = "idle"
)

// ErrNotReady is `fanin deploy ready` while a phase that does not survive a restart is in flight.
var ErrNotReady = errors.New("fanind is not ready for a restart")

func init() {
	register(Command{
		Name:    "deploy",
		Summary: "self-deploy record: deploy merged|deployed <state dir> <commit>, deploy ready",
		Run:     runDeploy,
	})
}

func runDeploy(ctx context.Context, g Globals, out cli.Output, args []string) error {
	const usage = "deploy needs an action: fanin deploy merged|deployed <state dir> <commit>, or fanin deploy ready"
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
	case deployReady, deployIdle:
		c, err := daemonClient(g, "deploy")
		if err != nil {
			return err
		}
		snap, err := c.Snapshot(ctx)
		if err != nil {
			return fmt.Errorf("deploy ready: read the snapshot: %w", err)
		}
		if why := notRestartSafe(snap); len(why) > 0 {
			return fmt.Errorf("deploy ready: %w: %s; retry when these have passed", ErrNotReady, strings.Join(why, "; "))
		}
		out.Println(deployReady)
		return nil
	}
	return cli.Usagef("unknown deploy action %q; %s", args[0], usage)
}

// leaseLabels names each lease kind in a deploy ready or drain reason (SCENARIOS DP-6).
var leaseLabels = map[model.LeaseKind]string{
	model.LeaseGate: "gate read", model.LeaseReview: "review", model.LeasePreGo: "pre-go check",
	model.LeasePick: "picker", model.LeasePlan: "plan", model.LeaseMerge: "post-merge hook",
}

// notRestartSafe names every phase in flight that a restart would cut off or redo (SCENARIOS DP-3, DP-5, DP-6): a
// task in post-merge, a live project lock (a merge is in flight), a run whose spawn is in flight, every daemon-owned
// activity under a lease and every verify run. Working, idle, asking, gating and reviewing runs survive a restart
// (RP-1 to RP-7) and are not named.
func notRestartSafe(snap wire.Snapshot) []string {
	why := inFlight(snap)
	for _, t := range snap.Tasks {
		if t.State == string(model.TaskPostMerge) {
			why = append(why, "task "+t.ID+" is in post-merge")
		}
	}
	for _, l := range snap.Locks {
		if !l.Stale {
			why = append(why, "project "+l.Project+" is locked by "+l.Holder)
		}
	}
	for _, r := range snap.Runs {
		if r.State == string(model.RunStarting) {
			why = append(why, "run "+r.ID+" of task "+r.TaskID+" is starting")
		}
	}
	return why
}

// inFlight names the daemon-owned activities in flight, one reason each: the leased ones and the verify runs.
func inFlight(snap wire.Snapshot) []string {
	var why []string
	for _, l := range snap.Leases {
		label, ok := leaseLabels[model.LeaseKind(l.Kind)]
		if !ok {
			label = l.Kind
		}
		why = append(why, label+" of task "+l.TaskID+" is in flight")
	}
	for _, run := range snap.Drain.Verifying {
		why = append(why, "verify of run "+run+" is in flight")
	}
	return why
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
