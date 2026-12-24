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
	// UpdateBranch merges the base into the branch of PR pr of p, whose head is head; merge is the merge commit, ""
	// when the forge does not name it (SCENARIOS MG-43).
	UpdateBranch(ctx context.Context, p config.Project, pr int, head string) (merge string, err error)
}

// preMerge runs the clash and the stale-head backstops before the merge of head.
func (s *Scheduler) preMerge(ctx context.Context, j mergeJob, head string) (mergeEnd, bool) {
	if end, stop := s.clashBackstop(ctx, j, head); stop {
		return end, true
	}
	return s.staleBackstop(ctx, j, head)
}

// staleBackstop never merges a head that lacks the current base: it updates the branch instead, once while an update
// is still landing (MG-37), and the new head is gated again with CI and a fresh review (SCENARIOS MG-29).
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
	switch {
	case j.sync.head == head && !j.sync.lapsed:
		return mergeEnd{sync: &j.sync}, true
	case j.sync.head != "" && j.sync.head != head:
		// The gate went past the sync before the loop judged it; unreadable counts as a worker's commit.
		if own, err := s.onlyMerges(ctx, j.p, j.run, j.sync.head, head); err != nil || !own {
			return mergeEnd{moved: true}, true
		}
	}
	s.logFor(j.p.Name, j.run.TaskID, j.run.ID).Info("head behind the base, updating the branch",
		"pr", j.pr, "head", head, "behind", n)
	merge, err := s.d.BaseSync.UpdateBranch(ctx, j.p, j.pr, head)
	switch {
	case err == nil:
		end := s.syncEnd(ctx, j, head, ownSync{head: head, at: s.d.Clock.Now()})
		end.made = merge
		return end, true
	case errors.Is(err, forge.ErrHeadMoved) && j.sync.head == head:
		return s.syncEnd(ctx, j, head, ownSync{head: head, at: s.d.Clock.Now()}), true
	case errors.Is(err, forge.ErrHeadMoved):
		return s.syncEnd(ctx, j, head, ownSync{}), true
	case errors.Is(err, forge.ErrNotMergeable):
		return mergeEnd{conflict: true, owner: mergeFailDetail(j, err)}, true
	default:
		return mergeEnd{owner: mergeFailDetail(j, err)}, true
	}
}
