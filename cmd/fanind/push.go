package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/sched"
)

// gitSSHCommand is GIT_SSH_COMMAND for a git that reaches a worker host: sshexec.Runner's own options.
const gitSSHCommand = sshexec.Program + " -o BatchMode=yes -o ConnectTimeout=" + sshexec.ConnectTimeoutSeconds

// errNoPushHost is a remote project whose host hosts.yaml does not name as an ssh worker host.
var errNoPushHost = errors.New("fanind: no worker host for the push")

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
		Worktree: sched.WorktreeOf(st),
	}
}

// pushHosts resolves a worker host of hosts.yaml to its address and ssh options; base runs the local ssh.
func pushHosts(live config.Source, base runtime.Runner) func(name string) (mirror.Host, error) {
	return func(name string) (mirror.Host, error) {
		h, ok := live.Current().Hosts[name]
		if !ok || h.Local || h.Address == "" {
			return mirror.Host{}, fmt.Errorf("%w: %q is no ssh worker host in hosts.yaml; give it an address", errNoPushHost, name)
		}
		r := sshexec.New(base, sshexec.Config{Name: h.Name, Address: h.Address})
		return mirror.Host{Name: h.Name, Address: h.Address, Runner: r, SSHCommand: gitSSHCommand}, nil
	}
}

// prForge is the forge client of p that lists and opens PRs.
func (f *forges) prForge(_ context.Context, p config.Project) (sched.OCForge, error) {
	client, kind, err := f.res.For(p.Name)
	if err != nil {
		return nil, fmt.Errorf("fanind: forge of project %s: %w", p.Name, err)
	}
	pf, ok := client.(sched.OCForge)
	if !ok {
		return nil, fmt.Errorf("fanind: project %s is on a %s forge that cannot open PRs; push by hand", p.Name, kind)
	}
	return pf, nil
}
