package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	// conflictGo is why a go for a PR that conflicts with its base ends.
	conflictGo goEnd = "the PR conflicts with its base"
	// conflictClosedAnswer closes the gated question of a PR that began to conflict while it waited.
	conflictClosedAnswer = "the PR conflicts with its base; fanin asks again for the new head"
	// conflictSummary is the verdict of a PR that left ready for go for a conflict.
	conflictSummary = "CONFLICTING: the PR conflicts with its base; the worker merges the base before the go is asked again"
)

// readyConflict judges the mergeable state head has while its PR waits for the owner's go: a conflict is read again
// off the loop and goes to conflictFound once confirmed, any other state changes nothing (SCENARIOS CF-7).
func (s *Scheduler) readyConflict(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR) error {
	if head.State != forge.StateOpen || head.Mergeable == forge.MergeableYes {
		return nil
	}
	if _, waits, err := s.waitsForGo(ctx, run, head.HeadSHA); err != nil || !waits {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if head.Mergeable != forge.MergeableConflicted {
		log.InfoContext(ctx, "sched: mergeable state of the PR that waits for the go is unknown; the next read decides",
			"pr", pr, "mergeable", head.Mergeable)
		return nil
	}
	s.goCounted(ctx, log, func(ctx context.Context) {
		fresh, stale, err := s.rereadConflict(ctx, p, run, pr)
		s.post(ctx, func(ctx context.Context) {
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				log.WarnContext(ctx, "sched: conflict of the PR that waits for the go not confirmed; the next read decides",
					"pr", pr, "err", err)
				return
			case stale:
				log.InfoContext(ctx, "sched: conflict of the PR that waits for the go is stale; its question stays", "pr", pr,
					"mergeable", fresh.Mergeable)
				return
			}
			if err := s.conflictFound(ctx, p, run, pr, fresh); err != nil {
				s.fail(ctx, fmt.Errorf("sched: send #%d of %s back for its conflict: %w", pr, run.TaskID, err))
			}
		})
	})
	return nil
}

// waitsForGo returns the ready verdict of run's gating task; waits is false when it is not for head sha or when a
// newer run, a merge, a hold or a gate step moves the task on its own.
func (s *Scheduler) waitsForGo(ctx context.Context, run model.Run, sha string) (v model.GateVerdict, waits bool,
	err error) {
	if stale, err := s.staleGate(ctx, run); err != nil || stale {
		return v, false, err
	}
	if moves, err := s.movesOnItsOwn(ctx, run.TaskID, nil); err != nil || moves {
		return v, false, err
	}
	v, ok, err := s.latestVerdict(ctx, run.TaskID)
	return v, err == nil && ok && v.Ready && (v.Head == "" || v.Head == sha), err
}

// conflictFound takes the PR of run out of ready for go for the confirmed conflict of head: one transaction replaces
// the ready verdict, closes the gated question and stores a fresh gate state, from which a restart reads the gate; then
// the gate answers the conflict as any red (SCENARIOS CF-3, CF-7).
func (s *Scheduler) conflictFound(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR) error {
	id := run.TaskID
	v, waits, err := s.waitsForGo(ctx, run, head.HeadSHA)
	if err != nil || !waits {
		return err
	}
	if err := s.endGo(ctx, p, run, "", conflictGo); err != nil {
		return err
	}
	v.State, v.Ready, v.Reason, v.Head = model.VerdictPending, false, model.ReasonConflict, head.HeadSHA
	v.BaseConflict, v.Summary = true, conflictSummary
	detail, attrs, err := v.Record()
	if err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	undo := s.leaveForGate(id)
	err = s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: p.Name, TaskID: id,
			RunID: run.ID, Detail: detail, Attrs: attrs}); err != nil {
			return err
		}
		return tx.CloseTaskQuestions(ctx, id, model.QuestionGated, conflictClosedAnswer)
	})
	if err != nil {
		undo()
		return fmt.Errorf("sched: take %s out of ready for go: %w", id, err)
	}
	s.logFor(p.Name, id, run.ID).WarnContext(ctx, "sched: the PR that waited for the go conflicts with its base",
		"pr", pr, "head", head.HeadSHA)
	return s.gateRead(ctx, p, run, pr, &head)
}

// leaveForGate drops the ready and asked heads of task id, whose go endGo ended, and sets a fresh gate state; undo
// restores all of it when the write that stores it failed.
func (s *Scheduler) leaveForGate(id model.TaskID) (undo func()) {
	undos := []func(){entryUndo(s.readyHead, id), entryUndo(s.askedHead, id), entryUndo(s.covers, id), entryUndo(s.gates, id)}
	s.forgetGo(id)
	delete(s.readyHead, id)
	s.gates[id] = gate.State{}
	return func() {
		for _, u := range undos {
			u()
		}
	}
}

// entryUndo returns the call that gives task id its present entry of m back, or none when it has none now.
func entryUndo[V any](m map[model.TaskID]V, id model.TaskID) func() {
	v, ok := m[id]
	return func() {
		if !ok {
			delete(m, id)
			return
		}
		m[id] = v
	}
}

// goOvertaken reports whether the newest go of task id came before the verdict that its PR conflicts with the base.
func (s *MergeQueue) goOvertaken(ctx context.Context, id model.TaskID) (bool, error) {
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read the facts of %s for its go: %w", id, err)
	}
	return f.GoSeq > 0 && f.GoSeq < f.VerdictSeq &&
		f.VerdictAttrs[model.AttrBaseConflict] == model.AttrTrue, nil
}

// refuseGo records that the go of task id for head merges nothing because of why.
func (s *Scheduler) refuseGo(ctx context.Context, p config.Project, id model.TaskID, head string, why goEnd) error {
	return s.goEvent(ctx, p, model.Run{TaskID: id}, model.EventGoEnded, head, "",
		fmt.Sprintf("go for %s ended: %s", head, why))
}

// readWaiting reads the PR of each task of p that waits for the owner's go, as a merge into the base may have made it
// conflict (SCENARIOS CF-7).
func (s *Scheduler) readWaiting(ctx context.Context, p config.Project) error {
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return fmt.Errorf("sched: read the tasks of %s that wait for the go: %w", p.Name, err)
	}
	for _, t := range tasks {
		if t.State != model.TaskGating {
			continue
		}
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
		}
		run, pr, ok := headTarget(t, runs, false)
		if !ok {
			continue
		}
		if _, waits, err := s.waitsForGo(ctx, run, s.heads.gated[t.ID]); err != nil {
			return err
		} else if waits {
			s.readHead(ctx, p, t.ID, run, pr)
		}
	}
	return nil
}
