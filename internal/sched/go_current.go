package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// asideEnd applies on the loop what work off the loop brought; live is false when the task moved on meanwhile, so only
// facts are kept and no step is taken.
type asideEnd func(ctx context.Context, live bool) error

// aside runs work for the green gate answer of run off the loop, then its end on the loop. A later one of the task, a
// new gate read, a merge or a task that left gating makes the end not live: that step decides instead. The task's
// stored phase is reading until the end is done, so a restart reads the gate again; a failed end leaves a gate wait.
func (s *Scheduler) aside(ctx context.Context, p config.Project, run model.Run,
	work func(context.Context) asideEnd) error {
	id := run.TaskID
	s.asideSeq++
	n := s.asideSeq
	s.asides[id] = n
	s.goCounted(ctx, s.logFor(p.Name, id, run.ID), func(ctx context.Context) {
		end := work(ctx)
		s.post(ctx, func(ctx context.Context) { s.asideDone(ctx, run, n, end) })
	})
	return nil
}

// asideDone applies end, what step n off the loop of run's task brought.
func (s *Scheduler) asideDone(ctx context.Context, run model.Run, n uint64, end asideEnd) {
	id := run.TaskID
	if ctx.Err() != nil {
		return
	}
	latest := s.asides[id] == n
	defer func() {
		if s.asides[id] == n {
			delete(s.asides, id)
		}
	}()
	if s.gone(ctx, id) {
		return
	}
	stale, err := s.staleGate(ctx, run)
	if err == nil {
		err = end(ctx, latest && !stale && !s.movedOn(id))
	}
	if err == nil {
		return
	}
	if _, waits := s.gates[id]; latest && !waits {
		s.gates[id] = gate.State{}
	}
	s.fail(ctx, fmt.Errorf("sched: settle the go of %s: %w", id, err))
}

// movedOn reports whether a gate read, a gate wait or a merge of task id decides instead of a step off the loop.
func (s *Scheduler) movedOn(id model.TaskID) bool {
	_, waits := s.gates[id]
	_, held := s.held[id]
	return waits || held || s.busy[id] != turnIdle || s.inFlight(id, model.LeaseMerge) || s.waiting(id, model.LeaseMerge)
}

// verdictTx is the transaction verdict v is written in: a ready one takes the loop state along, so the head it is for
// and the end of the step that led to it are stored with it.
func (s *Scheduler) verdictTx(v model.GateVerdict) func(context.Context,
	func(context.Context, *store.Tx) error) error {
	if v.Ready {
		return s.transition
	}
	return s.d.Store.Transition
}

// askCurrent runs ask, which puts green PR pr up for the owner's go, once head holds the base: a head behind it is
// updated first and its new head gated, so the go is asked for that one (SCENARIOS MG-43). A head that this very
// catch-up made is asked for even when the base moved again, so a busy base never keeps the question back.
// With a standing go nothing is asked and ask runs at once.
func (s *Scheduler) askCurrent(ctx context.Context, p config.Project, run model.Run, pr int, head string,
	ask func(context.Context) error) error {
	if head == "" {
		return ask(ctx)
	}
	id := run.TaskID
	put := func(ctx context.Context) error {
		// The Go names this head, so it is the gated one before the head poll sees it (SCENARIOS MG-34).
		s.heads.gated[id] = head
		delete(s.asides, id)
		delete(s.caughtUp, id)
		return ask(ctx)
	}
	if s.d.BaseSync == nil || s.goAgain[id] {
		return put(ctx)
	}
	last := s.caughtUp[id]
	return s.aside(ctx, p, run, func(ctx context.Context) asideEnd {
		updated, merge, err := s.updateForGo(ctx, p, pr, head, last)
		if updated {
			s.noteOwnMerge(ctx, p, run, head, merge)
		}
		return func(ctx context.Context, live bool) error {
			if updated {
				s.madeMerge(id, merge)
			}
			log := s.logFor(p.Name, id, run.ID)
			switch {
			case !live:
				return nil
			case updated:
				log.InfoContext(ctx, "sched: head behind the base, updating the branch before the go is asked", "pr", pr,
					"head", head)
				s.caughtUp[id] = head
				return s.awaitSync(ctx, p, run, ownSync{head: head, at: s.d.Clock.Now()})
			case errors.Is(err, forge.ErrHeadMoved):
				return s.armRegate(ctx, p, id, s.d.Clock.Now().Add(syncReread))
			case errors.Is(err, forge.ErrNotMergeable):
				j := mergeJob{p: p, run: run, pr: pr}
				return s.conflictRun(ctx, j, mergeFailDetail(j, err))
			case err != nil:
				// The merge compares the head again, so asking on an unknown state merges nothing stale (MG-29).
				log.WarnContext(ctx, "sched: branch not caught up before the go is asked", "pr", pr, "head", head, "err", err)
			}
			return put(ctx)
		}
	})
}

// updateForGo has the forge merge the base into the branch when head lacks it and returns the merge commit; updated is
// false for a head that is current or that the last catch-up before the question, made on last, already gave.
func (s *Scheduler) updateForGo(ctx context.Context, p config.Project, pr int, head, last string) (updated bool,
	merge string, err error) {
	n, err := s.d.BaseSync.Behind(ctx, p, pr, head)
	if err != nil || n == 0 {
		return false, "", err
	}
	if last != "" && (last == head || s.catchUpOf(ctx, p, pr, last, head)) {
		return false, "", nil
	}
	merge, err = s.d.BaseSync.UpdateBranch(ctx, p, pr, head)
	return err == nil, merge, err
}

// catchUpOf reports whether head of PR pr is a pure merge of the base onto last. It only saves a second catch-up before a
// question, so it does not ask who made the merge.
func (s *Scheduler) catchUpOf(ctx context.Context, p config.Project, pr int, last, head string) bool {
	pm, ok := s.d.Branches.(PureMerges)
	if !ok {
		return false
	}
	parent, err := pm.PureMerge(ctx, p, head)
	if err != nil && !errors.Is(err, ErrNotPure) {
		s.d.Log.WarnContext(ctx, "sched: catch-up not checked, updating the branch again", "project", p.Name, "pr", pr,
			"head", head, "err", err)
	}
	return err == nil && parent == last
}
