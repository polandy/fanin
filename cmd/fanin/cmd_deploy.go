package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/runtime/quota"
)

// deployCommand is the name of the deploy command.
const deployCommand = "deploy"

// The deploy actions (see SCENARIOS DP-1, DP-3 and DP-5); idle is the former name of ready.
const (
	deployMerged   = "merged"
	deployDeployed = "deployed"
	deployReady    = "ready"
	deployIdle     = "idle"
	deployDrain    = "drain"
)

// ErrNotReady is `fanin deploy ready` while a phase that does not survive a restart is in flight.
var ErrNotReady = errors.New("fanind is not ready for a restart")

func init() {
	register(Command{
		Name:    deployCommand,
		Summary: "self-deploy: deploy merged|deployed <state dir> <commit>, deploy ready, deploy drain --for DURATION",
		Run:     runDeploy,
	})
}

func runDeploy(ctx context.Context, g Globals, out cli.Output, args []string) error {
	const usage = "deploy needs an action: fanin deploy merged|deployed <state dir> <commit>, fanin deploy ready, or fanin deploy drain --for DURATION"
	if len(args) == 0 {
		return cli.Usagef("%s", usage)
	}
	switch args[0] {
	case deployMerged, deployDeployed:
		if len(args) != 3 && len(args) != 4 {
			return cli.Usagef("deploy %s needs the state dir and the commit: fanin deploy %s <state dir> <commit>"+
				" (merged takes the merged task's id, deployed the repository path as a last argument)", args[0], args[0])
		}
		var err error
		switch {
		case args[0] == deployMerged:
			err = deploy.MarkMerged(args[1], args[2], strings.Join(args[3:], ""))
		case len(args) == 4:
			err = deploy.MarkDeployed(args[1], args[2], deployClock.Now(), deploy.GitCovered(ctx, deployRunner, args[3], args[2]))
		default:
			err = deploy.Mark(args[1], args[2], true, deployClock.Now())
		}
		if err != nil {
			return fmt.Errorf("deploy %s: %w", args[0], err)
		}
		out.Println("recorded " + args[0] + " " + args[2])
		return nil
	case deployDrain:
		return runDeployDrain(ctx, g, out, args[1:])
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

// deployClock stamps the deploy time; tests replace it.
var deployClock clock.Clock = clock.Real{}

// deployRunner runs git for the covered check; tests replace it.
var deployRunner runtime.Runner = exec.Runner{}

// phases reads the phases a restart would cut off from the snapshot; a stale lock is left out.
func phases(snap wire.Snapshot) deploy.Phases {
	var p deploy.Phases
	for _, l := range snap.Leases {
		p.Leases = append(p.Leases, deploy.Lease{Kind: model.LeaseKind(l.Kind), TaskID: l.TaskID})
	}
	p.Verifying = snap.Drain.Verifying
	for _, t := range snap.Tasks {
		switch t.State {
		case string(model.TaskPostMerge):
			p.PostMerge = append(p.PostMerge, t.ID)
		case string(model.TaskGating):
			p.Gating = append(p.Gating, t.ID)
		}
	}
	for _, l := range snap.Locks {
		if !l.Stale {
			p.Locks = append(p.Locks, deploy.Lock{Project: l.Project, Holder: l.Holder})
		}
	}
	for _, r := range snap.Runs {
		if r.State == string(model.RunStarting) {
			p.Starting = append(p.Starting, deploy.Run{ID: r.ID, TaskID: r.TaskID})
		}
	}
	if snap.Deploy != nil {
		for _, t := range snap.Deploy.Pending {
			for _, r := range t.LiveRuns {
				p.Undeployed = append(p.Undeployed, deploy.Run{ID: r, TaskID: t.Task})
			}
		}
	}
	return p
}

// notRestartSafe names every phase in flight that a restart would cut off or redo (SCENARIOS DP-3, DP-5, DP-6): a
// task in post-merge, a live project lock (a merge is in flight), a run whose spawn is in flight, every daemon-owned
// activity under a lease and every verify run. Working, idle, asking, gating and reviewing runs survive a restart
// (RP-1 to RP-7) and are not named.
func notRestartSafe(snap wire.Snapshot) []string {
	return deploy.Texts(deploy.Blockers(phases(snap)))
}

// limitLines renders one line per forge account that waits out a rate limit.
func limitLines(limits []wire.ForgeLimit) []string {
	var out []string
	for _, l := range limits {
		out = append(out, fmt.Sprintf("forge %s rate limited until %s", l.Forge, l.Until.UTC().Format(forge.RateLimitClockFormat)))
	}
	return out
}

// quotaLines renders one line per model quota that waits out a usage limit (SCENARIOS GH-69).
func quotaLines(limits []wire.ModelLimit) []string {
	var out []string
	for _, l := range limits {
		out = append(out, quota.Describe(l.Kind, l.Until))
	}
	return out
}

// deployLine renders the running commit next to the merged one; "" when the daemon keeps no record.
func deployLine(d *wire.Deploy) string {
	if d == nil || d.Merged == "" {
		return ""
	}
	line := "deploy: running " + d.Running + " is the merged head"
	if d.Behind {
		line = "deploy: BEHIND head: running " + d.Running + ", merged " + d.Merged
	}
	if d.Wait != nil {
		line += "\ndeploy: waiting (" + d.Wait.Reason + "): " + d.Wait.Detail
	}
	return line
}
