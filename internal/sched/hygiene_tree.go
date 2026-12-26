package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// treeInUse handles a worktree PR hygiene left alone because of uncommitted work: while the task's worker works,
// hygiene waits behind a timer of kind; otherwise the owner is asked once, with the files (SCENARIOS PH-21, PH-22).
func (s *Scheduler) treeInUse(ctx context.Context, p config.Project, run model.Run, ref, kind string,
	use hygiene.InUse) error {
	delete(s.hygieneDown, run.TaskID)
	if s.watched[run.ID].worksInTree(s.d.Clock.Now()) {
		return s.deferTree(ctx, p, run, ref, kind)
	}
	detail := owner.DirtyTreeDetail(use.Dir, use.Files, use.Merging)
	return s.askOwner(ctx, p, run, model.StopGate, HygieneFailedDetail+ref+": "+detail)
}

// awaitTree defers a hygiene that waits for the worker again, without a look at the worktree, while the worker still
// works; it reports whether it did.
func (s *Scheduler) awaitTree(ctx context.Context, p config.Project, run model.Run, ref, kind string) (bool, error) {
	if !s.treeWaits[run.TaskID] || !s.watched[run.ID].worksInTree(s.d.Clock.Now()) {
		return false, nil
	}
	return true, s.deferTree(ctx, p, run, ref, kind)
}

// deferTree arms the timer that runs the hygiene of run's PR again and marks the wait.
func (s *Scheduler) deferTree(ctx context.Context, p config.Project, run model.Run, ref, kind string) error {
	due := s.d.Clock.Now().Add(gate.RetryInterval)
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: PR hygiene waits, the worker works in the worktree",
		"pr", ref, "until", due)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: kind, DueAt: due})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: arm %s of %s: %w", kind, run.TaskID, err)
	}
	s.treeWaits[run.TaskID] = true
	return nil
}

// worksInTree reports whether the watched worker works, by the runtime's newest event; an idle one does not.
// A status not read yet or lost counts as working: the owner is asked about that on its own (SCENARIOS WD-11).
func (w *watch) worksInTree(now time.Time) bool {
	switch {
	case w == nil:
		return false
	case !w.seen || w.unknown:
		return true
	}
	return w.last.Type == runtime.RunEventWorking || w.last.Type == runtime.RunEventAnsweredInPane ||
		w.heldInBackground(now)
}

// treeUnread retries a hygiene whose worktree status could not be read behind a timer of kind, and asks the owner once
// the outage bound is spent (SCENARIOS PH-24).
func (s *Scheduler) treeUnread(ctx context.Context, p config.Project, run model.Run, ref, kind string,
	cause error) error {
	retried, err := s.retryHygieneOutage(ctx, p, run, ref, kind, cause)
	if retried {
		return err
	}
	return s.askOwner(ctx, p, run, model.StopGate, HygieneFailedDetail+ref+": "+err.Error())
}

// hygieneRead reports whether the hygiene of id ended without an error and then forgets its outage.
func (s *Scheduler) hygieneRead(id model.TaskID, err error) bool {
	if err == nil {
		delete(s.hygieneDown, id)
	}
	return err == nil
}
