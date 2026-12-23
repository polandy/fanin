package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/reserve"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
)

var _ sched.ClashChecks = (*forges)(nil)

// AddedFiles lists the paths PR pr of p adds (SCENARIOS CH-33).
func (f *forges) AddedFiles(ctx context.Context, p config.Project, pr int) ([]string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, err
	}
	af, ok := client.(forge.AddedFiles)
	if !ok {
		return nil, fmt.Errorf("%w: the forge of %s cannot list the files a PR adds", forge.ErrInvalidRequest, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, err
	}
	return af.AddedFiles(ctx, repo, pr)
}

// BaseFiles lists the paths of origin/<base> in p's checkout.
func (f *forges) BaseFiles(ctx context.Context, p config.Project) ([]string, error) {
	p, err := f.control(p)
	if err != nil {
		return nil, err
	}
	res, err := f.runner.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "-C", p.Path, "ls-tree", "-r", "--name-only",
		"origin/" + p.Base}, Timeout: runtime.GitTimeout})
	if err != nil {
		return nil, fmt.Errorf("list the files of origin/%s of %s at %s: %w", p.Base, p.Name, p.Path, err)
	}
	return strings.Split(strings.TrimSpace(string(res.Stdout)), "\n"), nil
}

// freshBase lists the files of origin/<base> after fetching it, so a reservation counts what merged a moment ago.
type freshBase struct{ f *forges }

var _ reserve.Base = freshBase{}

// BaseFiles fetches origin/<base> into p's checkout and lists its paths (SCENARIOS CH-48).
func (b freshBase) BaseFiles(ctx context.Context, p config.Project) ([]string, error) {
	p, err := b.f.control(p)
	if err != nil {
		return nil, err
	}
	argv := []string{gitProgram, "-C", p.Path, gitFetch, "--quiet", mirrorRemote, p.Base}
	if _, err := b.f.runner.Run(ctx, runtime.Cmd{Argv: argv, Timeout: runtime.GitNetTimeout}); err != nil {
		return nil, fmt.Errorf("fetch origin/%s of %s at %s: %w", p.Base, p.Name, p.Path, err)
	}
	return b.f.BaseFiles(ctx, p)
}

// freshClashes is the clash check of the scheduler: it reads origin/<base> after a fetch, so a partner PR that merged
// a moment ago counts as taken (SCENARIOS CH-57).
type freshClashes struct{ *forges }

var _ sched.ClashChecks = freshClashes{}

// BaseFiles fetches origin/<base> into p's checkout and lists its paths.
func (c freshClashes) BaseFiles(ctx context.Context, p config.Project) ([]string, error) {
	return freshBase{f: c.forges}.BaseFiles(ctx, p)
}

// PostClash posts fanin/clash on head of PR pr of p (SCENARIOS CH-37).
func (f *forges) PostClash(ctx context.Context, p config.Project, pr int, head string, state forge.StatusState,
	desc string) error {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return err
	}
	return client.PostStatus(ctx, forge.Status{Repo: repo, SHA: head, Context: sched.ClashContext, State: state,
		Description: desc})
}
