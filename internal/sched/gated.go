package sched

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// The options of a gated question.
const (
	gatedGo     = "Go"
	gatedGoHint = "run fanin go for the task; the PR merges"
	gatedLeave  = "Leave it"
	gatedLeaveH = "no change; the PR stays in ready for go"
	// DraftNote ends the verdict and the question of a green PR that is still a draft.
	DraftNote = "the PR is a draft; mark it ready on the forge, then fanin go"
)

// needsGo records the green verdict of a PR whose merge needs the owner's go because its diff loosens a guarded
// file, lands it in ready for go and asks the owner once (SCENARIOS MG-15, QL-6).
func (s *Scheduler) needsGo(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
	res gate.Result) error {
	return s.awaitGo(ctx, p, run, v, res, res.String())
}

// awaitGo lands the green PR of v in ready for go with why as the verdict summary and asks the owner once.
func (s *Scheduler) awaitGo(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
	res gate.Result, why string) error {
	delete(s.slotWaits, run.TaskID)
	delete(s.goAgain, run.TaskID)
	v.State, v.Head, v.Summary = model.VerdictGreen, res.Head, why
	s.bindReady(run.TaskID, res.Head)
	if err := s.ready(ctx, p, run, v); err != nil {
		return err
	}
	return s.askGated(ctx, p, run.TaskID, fmt.Sprintf("PR #%d is green and waits for your go: %s", v.PR, why))
}

// askGated asks the owner about task once while no gated question of it is open.
func (s *Scheduler) askGated(ctx context.Context, p config.Project, id model.TaskID, text string) error {
	if s.d.Owner == nil {
		return nil
	}
	qs, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the open questions for the gated task %s: %w", id, err)
	}
	for _, q := range qs {
		if q.TaskID == id && q.Kind == model.QuestionGated {
			return nil
		}
	}
	q := model.OwnerQuestion{ID: rand.Text(), TaskID: id, Project: p.Name, Kind: model.QuestionGated, Question: text,
		Options: []model.Option{{Label: gatedGo, Description: gatedGoHint},
			{Label: gatedLeave, Description: gatedLeaveH}},
		Recommended: 0}
	if _, err := s.d.Owner.AskNote(ctx, q); err != nil {
		return fmt.Errorf("sched: ask the owner about the gated task %s: %w", id, err)
	}
	return nil
}

// closeGated closes the gated questions of a task whose PR got the go or merged.
func (s *Scheduler) closeGated(ctx context.Context, id model.TaskID) error {
	if s.d.Owner == nil {
		return nil
	}
	if err := s.d.Owner.CloseGated(ctx, id); err != nil {
		return fmt.Errorf("sched: close the gated question of %s: %w", id, err)
	}
	return nil
}

// watchGated raises each gating task of p whose latest verdict is green but not ready, with no merge, hold, timer,
// lease or owner item to wait on, for loop_stall_after: such a task would sit forever (SCENARIOS MG-16).
func (s *Scheduler) watchGated(ctx context.Context, p config.Project) error {
	grace := p.LoopStallAfter.Std()
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	timers, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the armed timers: %w", err)
	}
	armed := map[model.TaskID]bool{}
	for _, t := range timers {
		armed[t.TaskID] = true
	}
	for _, t := range tasks {
		if t.State != model.TaskGating || s.waitsOnSomething(ctx, t.ID, armed) {
			continue
		}
		v, ok, err := s.latestVerdict(ctx, t.ID)
		if errors.Is(err, model.ErrMalformedVerdict) {
			if err := s.regateUnparsed(ctx, p, t); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !ok || v.State != model.VerdictGreen || v.Ready || s.headMovedOn(t.ID, v) {
			continue
		}
		due := v.At.Add(grace)
		if now := s.d.Clock.Now(); now.Before(due) {
			s.stallWake = earliest(s.stallWake, due)
			continue
		}
		s.logFor(p.Name, t.ID, "").ErrorContext(ctx, "sched: gating task is green but neither merges nor waits for the owner",
			"pr", v.PR)
		text := fmt.Sprintf("Task %s: PR #%d is green but neither merges nor waits for your go: no merge runs and "+
			"nothing is held. Read fanind's log, or run fanin go.", t.ID, v.PR)
		if err := s.askGated(ctx, p, t.ID, text); err != nil {
			return err
		}
	}
	return nil
}

// regateUnparsed reads the gate again for gating task t whose latest verdict cannot be parsed; the new verdict
// replaces it (SCENARIOS GH-51).
func (s *Scheduler) regateUnparsed(ctx context.Context, p config.Project, t model.Task) error {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
	}
	run, pr, ok := gatedPR(runs)
	if !ok {
		return nil
	}
	s.logFor(p.Name, t.ID, run.ID).WarnContext(ctx, "sched: gate verdict unparsed, reading the gate again", "pr", pr)
	return s.gateTurn(ctx, p, run, pr)
}

// waitsOnSomething says whether gating task id has a worker turn, held merge, lease, gate wait, timer or slot wait that will
// move it on its own.
func (s *Scheduler) waitsOnSomething(ctx context.Context, id model.TaskID, armed map[model.TaskID]bool) bool {
	if s.busy[id] != turnIdle || armed[id] || s.slotWaits[id] != nil {
		return true
	}
	if _, gating := s.gates[id]; gating {
		return true
	}
	if _, held := s.held[id]; held {
		return true
	}
	for _, k := range []model.LeaseKind{model.LeaseMerge, model.LeasePreGo, model.LeaseVerify, model.LeaseReview} {
		if has, err := s.hasLease(ctx, id, k); err != nil || has {
			return true
		}
	}
	return false
}

// headMovedOn says whether the PR head of task id is no longer the one v is for: v is stale and the gate of the
// newer head, not v, decides what waits.
func (s *Scheduler) headMovedOn(id model.TaskID, v model.GateVerdict) bool {
	cur := s.heads.gated[id]
	return cur != "" && v.Head != "" && cur != v.Head
}

// latestVerdict returns the newest gate verdict of task id; ok is false when it has none.
func (s *Scheduler) latestVerdict(ctx context.Context, id model.TaskID) (v model.GateVerdict, ok bool, err error) {
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return v, false, fmt.Errorf("sched: read the events of %s: %w", id, err)
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type != model.EventGateVerdict {
			continue
		}
		v, err = model.ParseGateVerdict(evs[i].Detail, evs[i].At)
		if err != nil {
			return v, false, fmt.Errorf("sched: read the gate verdict of %s: %w", id, err)
		}
		return v, true, nil
	}
	return v, false, nil
}

// retryFixHeld starts again the held merge of task id, the fix task a ci hold now names, with a re-gate: its own
// hold no longer holds it (SCENARIOS MG-14).
func (s *Scheduler) retryFixHeld(ctx context.Context, id model.TaskID) error {
	if j, ok := s.held[id]; ok {
		return s.startMerge(ctx, j.p, id, true)
	}
	return nil
}
