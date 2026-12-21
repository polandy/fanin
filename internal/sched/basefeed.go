package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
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
		return fmt.Errorf("sched: feed the base of %s to host %s: %w; fix the host's ssh access or the mirror, the task retries", p.Name,
			p.Host, err)
	}
	return nil
}
