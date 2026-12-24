package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// readCutOff reports whether task id's gate was not read since its latest result or retry (SCENARIOS SP-18).
func (s *Reconciler) readCutOff(ctx context.Context, id model.TaskID) (bool, error) {
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return false, fmt.Errorf("read the facts: %w", err)
	}
	return f.AskedSeq > f.VerdictSeq, nil
}

// resumeResult takes again a latest result that a stop kept the loop from taking (SCENARIOS SP-18).
func (s *Reconciler) resumeResult(ctx context.Context, p config.Project, t model.Task) error {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the runs: %w", err)
	}
	if len(runs) == 0 {
		return nil
	}
	run := runs[len(runs)-1]
	if run.Result == nil && run.State == model.RunReported {
		return s.resumeRetry(ctx, p, run)
	}
	if run.Result == nil || run.State.Terminal() {
		return nil
	}
	f, err := s.d.Store.RunDecisionFacts(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("read the run facts: %w", err)
	}
	result, state := f.ResultSeq, f.StateSeq
	// A result after the project's cursor is replayed by the first step (SCENARIOS FP-10).
	if result > s.host.cursorOf(p.Name) || run.State != model.RunReported && result <= state {
		return nil
	}
	return s.host.onStoreEvent(ctx, model.Event{Type: model.EventResultReported, Project: p.Name, TaskID: t.ID,
		RunID: run.ID})
}

// resumeRetry reads again the head of run, reported without a result, whose read a stop cut off after a gate retry or a
// head move (SCENARIOS MG-41); a retry after the project's cursor is replayed by the first step.
func (s *Reconciler) resumeRetry(ctx context.Context, p config.Project, run model.Run) error {
	f, err := s.d.Store.DecisionFacts(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("read the facts: %w", err)
	}
	if f.AskedSeq > s.host.cursorOf(p.Name) {
		return nil
	}
	return s.host.onStoreEvent(ctx, model.Event{Type: model.EventGateRetried, Project: p.Name, TaskID: run.TaskID,
		RunID: run.ID})
}

// goWhileDown applies a go the owner gave after the task's last gate verdict while no loop read it, for the head
// its facts kept (SCENARIOS SP-18, MG-12, RP-51); a go after the project's cursor is replayed by the first step
// instead (SCENARIOS FP-10).
func (s *Reconciler) goWhileDown(ctx context.Context, p config.Project, t model.Task) error {
	f, err := s.d.Store.DecisionFacts(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the facts: %w", err)
	}
	if f.GoSeq <= f.VerdictSeq || f.GoSeq > s.host.cursorOf(p.Name) {
		return nil
	}
	return s.host.ownerGo(ctx, p, t.ID, f.OwnerGoHead)
}
