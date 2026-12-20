package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// BaseSync compares a PR head with its base and merges the base into the branch; nil merges a head without that
// check (SCENARIOS MG-29).
type BaseSync interface {
	// Behind counts the base commits head of PR pr of p lacks; 0 means head contains the base.
	Behind(ctx context.Context, p config.Project, pr int, head string) (int, error)
	// UpdateBranch merges the base into the branch of PR pr of p, whose head is head.
	UpdateBranch(ctx context.Context, p config.Project, pr int, head string) error
}

// preMerge runs the clash and the stale-head backstops before the merge of head.
func (s *Scheduler) preMerge(ctx context.Context, j mergeJob, head string) (mergeEnd, bool) {
	if end, stop := s.clashBackstop(ctx, j, head); stop {
		return end, true
	}
	return s.staleBackstop(ctx, j, head)
}

// staleBackstop never merges a head that lacks the current base: it updates the branch instead, and the new head is
// gated again with CI and a fresh review (SCENARIOS MG-29).
func (s *Scheduler) staleBackstop(ctx context.Context, j mergeJob, head string) (mergeEnd, bool) {
	if s.d.BaseSync == nil {
		return mergeEnd{}, false
	}
	n, err := s.d.BaseSync.Behind(ctx, j.p, j.pr, head)
	if err != nil {
		return mergeEnd{owner: fmt.Sprintf("%s%s: compare %s with %s: %v", MergeErrorDetail, j.ref(), head, j.p.Base,
			err)}, true
	}
	if n == 0 {
		return mergeEnd{}, false
	}
	s.logFor(j.p.Name, j.run.TaskID, j.run.ID).Info("head behind the base, updating the branch",
		"pr", j.pr, "head", head, "behind", n)
	err = s.d.BaseSync.UpdateBranch(ctx, j.p, j.pr, head)
	switch {
	case err == nil:
		end := s.movedEnd(ctx, j, head)
		end.carry = ""
		return end, true
	case errors.Is(err, forge.ErrHeadMoved):
		return mergeEnd{moved: true}, true
	case errors.Is(err, forge.ErrNotMergeable):
		return mergeEnd{conflict: true, owner: mergeFailDetail(j, err)}, true
	default:
		return mergeEnd{owner: mergeFailDetail(j, err)}, true
	}
}
