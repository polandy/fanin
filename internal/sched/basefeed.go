package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/worktree"
)

// ErrNoBaseFeed is a remote project spawned without Deps.BaseFeed; it fails closed instead of using a stale base.
var ErrNoBaseFeed = errors.New("sched: no base feed")

// BaseFeed makes origin/<base> and each branch current in a remote project's clone; *mirror.Feeder is the real one
// (RH-8). A failure blocks the start of the run.
type BaseFeed interface {
	Feed(ctx context.Context, p config.Project, base string, branches ...string) error
}

// feedBase feeds the base of a remote project, and the adopted branch, before its worktree is prepared (RH-8). A
// failed feed fails the spawn, so no worktree is prepared on a stale base (RH-10).
func (s *Scheduler) feedBase(ctx context.Context, p config.Project, spec runtime.RunSpec) error {
	if p.Host == "" || p.Host == config.HostLocal {
		return nil
	}
	if s.d.BaseFeed == nil {
		return fmt.Errorf("%w: project %s on host %s; wire Deps.BaseFeed", ErrNoBaseFeed, p.Name, p.Host)
	}
	var branches []string
	if spec.Adopt {
		branches = []string{spec.Branch}
	}
	if err := s.d.BaseFeed.Feed(ctx, p, p.Base, branches...); err != nil {
		if !errors.Is(err, sshexec.ErrHostUnreachable) {
			err = fmt.Errorf("%w: %w", worktree.ErrGit, err)
		}
		return fmt.Errorf("sched: feed the base of %s to host %s: %w; fix the host's ssh access or the mirror, the task retries", p.Name,
			p.Host, err)
	}
	return nil
}

// prepareTree creates or reuses the worktree of a spec with a branch (SCENARIOS SP-12); a branch checked out in
// a clean worktree no task owns moves the spec there (SP-35).
func (s *Scheduler) prepareTree(ctx context.Context, p config.Project, spec *runtime.RunSpec) error {
	if spec.Branch == "" {
		return nil
	}
	if s.d.Worktrees == nil {
		return fmt.Errorf("%w: %s on %s for project %s; wire Deps.Worktrees", ErrNoWorktrees, spec.Worktree,
			spec.Branch, p.Name)
	}
	if err := s.feedBase(ctx, p, *spec); err != nil {
		return err
	}
	tree := worktree.Tree{Path: spec.Worktree, Branch: spec.Branch, Adopt: spec.Adopt,
		From: spec.From, FromBranch: spec.FromBranch}
	err := s.d.Worktrees.Prepare(ctx, p, tree)
	var held *worktree.HeldError
	if errors.As(err, &held) {
		var released bool
		if released, err = s.releaseHeld(ctx, p, *spec, held, err); released {
			err = s.d.Worktrees.Prepare(ctx, p, tree)
		} else if errors.Is(err, errUnowned) {
			err = s.adoptHeld(ctx, p, spec, held)
		}
	}
	if err != nil {
		return fmt.Errorf("sched: prepare worktree %s on %s: %w", spec.Worktree, spec.Branch, err)
	}
	return nil
}
