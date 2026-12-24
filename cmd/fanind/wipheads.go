package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
)

var _ sched.WipForge = (*forges)(nil)

// errWipList is a branch or PR list that cannot be trusted to be whole.
var errWipList = errors.New("fanind: unreadable branch or PR list")

// originDir is the checkout whose origin is p's forge: its mirror for a remote project (RH-8).
func (f *forges) originDir(p config.Project) (string, error) {
	p = f.home(p)
	if p.Host == "" || p.Host == config.HostLocal {
		return p.Path, nil
	}
	if f.mirrorDir == nil {
		return "", fmt.Errorf("%w: %s on host %s; wire the mirror directory", errNoMirror, p.Name, p.Host)
	}
	return f.mirrorDir(p), nil
}

// WipHeads lists the wip/ branches on p's origin.
func (f *forges) WipHeads(ctx context.Context, p config.Project) ([]string, error) {
	dir, err := f.originDir(p)
	if err != nil {
		return nil, err
	}
	argv := []string{gitProgram, "-C", dir, "ls-remote", "--heads", mirrorRemote, headsPrefix + sched.WipBranchPrefix + "*"}
	res, err := f.runner.Run(ctx, runtime.Cmd{Argv: argv, Timeout: runtime.ForgeTimeout})
	if err != nil {
		return nil, fmt.Errorf("list the wip branches of %s at %s: %w; check the origin remote", p.Name, dir, err)
	}
	var names []string
	for line := range strings.Lines(string(res.Stdout)) {
		_, ref, ok := strings.Cut(strings.TrimSpace(line), "\t")
		name, isHead := strings.CutPrefix(ref, headsPrefix)
		if !ok || !isHead {
			return nil, fmt.Errorf("%w: ls-remote line %q of %s; check the origin remote", errWipList, line, dir)
		}
		names = append(names, name)
	}
	return names, nil
}

// OpenHeads lists the head branches of the open PRs of p.
func (f *forges) OpenHeads(ctx context.Context, p config.Project) ([]string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, err
	}
	prs, err := client.ListOpen(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("list the open PRs of %s: %w", repo, err)
	}
	if len(prs) >= github.ListLimit {
		return nil, fmt.Errorf("%w: %s has %d or more open PRs; close some", errWipList, repo, github.ListLimit)
	}
	heads := make([]string, 0, len(prs))
	for _, pr := range prs {
		heads = append(heads, pr.HeadBranch)
	}
	return heads, nil
}
