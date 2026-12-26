package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/guard"
	"github.com/polandy/fanin/internal/mergecheck"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// gitSSHCommand is GIT_SSH_COMMAND for a git that reaches a worker host: sshexec.Runner's own options.
const gitSSHCommand = sshexec.Program + " -o BatchMode=yes -o ConnectTimeout=" + sshexec.ConnectTimeoutSeconds

// errNoPushHost is a remote project whose host hosts.yaml does not name as an ssh worker host.
var errNoPushHost = errors.New("fanind: no worker host for the push")

// pushAgain ends every refusal of pushGuard.
const pushAgain = "fix it and call fanin_push again"

// pushVerifier runs a run's verify tier; *verify.Service is the real one.
type pushVerifier interface {
	Run(ctx context.Context, id model.RunID, token string) (faninmcp.VerifyResult, error)
	OwnerHint(ctx context.Context, id model.RunID, token string) string
}

// pushGuard is fanin_push's sched.PushGuard: the checks of a worker's git push (RH-22).
type pushGuard struct {
	live   config.Source
	runner runtime.Runner
	verify pushVerifier
}

// Check runs the test-first order check and the merge check where the worktree is, then the verify tier, which checks
// the scope first; it returns the tier's note and the files that need the owner's go (SCENARIOS SC-57, GD-17).
func (g pushGuard) Check(ctx context.Context, p config.Project, id model.RunID, token, tree string) (string, error) {
	if err := (guard.Order{Runner: g.runner, Config: g.live}).PushTool(ctx, p, id, tree); err != nil {
		return "", fmt.Errorf("%w: %w\n%s", faninmcp.ErrPushRefused, err, pushAgain)
	}
	if err := mergecheck.Check(ctx, g.runner, tree, mergecheck.All); err != nil {
		return "", fmt.Errorf("%w: %w\n%s", faninmcp.ErrPushRefused, err, pushAgain)
	}
	res, err := g.verify.Run(ctx, id, token)
	switch {
	case errors.Is(err, verify.ErrNotConfigured):
		return faninmcp.JoinNotes(res.Note, g.verify.OwnerHint(ctx, id, token)), nil
	case err != nil:
		return "", fmt.Errorf("%w: the verify tier could not run: %w; %s", faninmcp.ErrPushRefused, err, pushAgain)
	case res.Outcome != faninmcp.OutcomePass:
		return "", fmt.Errorf("%w: %s\n%s", faninmcp.ErrPushRefused, res.Text(), pushAgain)
	}
	return faninmcp.JoinNotes(res.Note, g.verify.OwnerHint(ctx, id, token)), nil
}

// pushDeliverer is fanin_push's Deliverer: pushDelivery, or sched.NoDeliverer when fanind runs without forges.
func pushDeliverer(live config.Source, st sched.OpenSource, fg *forges) sched.Deliverer {
	if fg == nil {
		return sched.NoDeliverer{}
	}
	return pushDelivery(live, st, fg)
}

// pushDelivery is fanin_push's Deliverer: sched.BranchDelivery on the control host's runner, the project's forge and
// its mirror (RH-23, RH-25).
func pushDelivery(live config.Source, st sched.OpenSource, fg *forges) sched.BranchDelivery {
	links := prLinks(live)
	return sched.BranchDelivery{
		Local: fg.runner,
		Forge: fg.prForge,
		Repo:  fg.repo,
		PRURL: func(p config.Project, repo string, n int) string { return links(p.Name, repo, n) },
		Mirror: func(p config.Project) string {
			if fg.mirrorDir == nil {
				return ""
			}
			return fg.mirrorDir(p)
		},
		Host:     pushHosts(live, fg.runner),
		Feed:     fg.feed,
		Worktree: sched.WorktreeOf(st),
	}
}

// pushHeads reads a worktree on a worker host, for sched.PusherDeps HostHeads.
func pushHeads(live config.Source, base runtime.Runner) func(name string) (sched.PushHeads, error) {
	hosts := pushHosts(live, base)
	return func(name string) (sched.PushHeads, error) {
		h, err := hosts(name)
		if err != nil {
			return nil, err
		}
		return sched.GitBranchWork{Runner: h.Runner}, nil
	}
}

// controlPath is h's control socket under the state dir, empty without control_master (RH-3).
func controlPath(cfg config.Config, h config.Host) string {
	if !h.ControlMaster {
		return ""
	}
	return sshexec.ControlPath(filepath.Join(filepath.Dir(cfg.Store), StateDir), h.Name)
}

// pushHosts resolves a worker host of hosts.yaml to its address and ssh options; base runs the local ssh.
func pushHosts(live config.Source, base runtime.Runner) func(name string) (mirror.Host, error) {
	return func(name string) (mirror.Host, error) {
		h, ok := live.Current().Hosts[name]
		if !ok || h.Local || h.Address == "" {
			return mirror.Host{}, fmt.Errorf("%w: %q is no ssh worker host in hosts.yaml; give it an address", errNoPushHost, name)
		}
		r := sshexec.New(base, sshexec.Config{Name: h.Name, Address: h.Address, ControlPath: controlPath(live.Current(), h)})
		return mirror.Host{Name: h.Name, Address: h.Address, Runner: r, SSHCommand: gitSSHCommand}, nil
	}
}

// prForge is the forge client of p that lists and opens PRs.
func (f *forges) prForge(_ context.Context, p config.Project) (sched.PushForge, error) {
	client, kind, err := f.res.For(p.Name)
	if err != nil {
		return nil, fmt.Errorf("fanind: forge of project %s: %w", p.Name, err)
	}
	pf, ok := client.(sched.PushForge)
	if !ok {
		return nil, fmt.Errorf("fanind: project %s is on a %s forge that cannot open PRs; push by hand", p.Name, kind)
	}
	return pf, nil
}
