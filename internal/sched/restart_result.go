package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// readCutOff reports whether task id's gate was not read since its latest result or retry (SCENARIOS SP-18).
func (s *Scheduler) readCutOff(ctx context.Context, id model.TaskID) (bool, error) {
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return false, fmt.Errorf("read the facts: %w", err)
	}
	return f.AskedSeq > f.VerdictSeq, nil
}

// resumeResult takes again a latest result that a stop kept the loop from taking (SCENARIOS SP-18).
func (s *Scheduler) resumeResult(ctx context.Context, p config.Project, t model.Task) error {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the runs: %w", err)
	}
	if len(runs) == 0 {
		return nil
	}
	run := runs[len(runs)-1]
	if run.Result == nil || run.State.Terminal() {
		return nil
	}
	f, err := s.d.Store.RunDecisionFacts(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("read the run facts: %w", err)
	}
	result, state := f.ResultSeq, f.StateSeq
	// A result after the project's cursor is replayed by the first step (SCENARIOS FP-10).
	if result > s.cursors[p.Name] || run.State != model.RunReported && result <= state {
		return nil
	}
	return s.onStoreEvent(ctx, model.Event{Type: model.EventResultReported, Project: p.Name, TaskID: t.ID,
		RunID: run.ID})
}

// goWhileDown applies a go the owner gave after the task's last gate verdict while no loop read it (SCENARIOS
// SP-18, MG-12); a go after the project's cursor is replayed by the first step instead (SCENARIOS FP-10).
func (s *Scheduler) goWhileDown(ctx context.Context, p config.Project, t model.Task) error {
	f, err := s.d.Store.DecisionFacts(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the facts: %w", err)
	}
	if f.GoSeq <= f.VerdictSeq || f.GoSeq > s.cursors[p.Name] {
		return nil
	}
	evs, err := s.d.Store.EventsAfter(ctx, f.GoSeq-1, 1)
	if err != nil {
		return fmt.Errorf("read the go event: %w", err)
	}
	var head string
	if len(evs) == 1 && evs[0].Seq == f.GoSeq {
		head = evs[0].Attrs[model.AttrHead]
	}
	return s.ownerGo(ctx, p, t.ID, head)
}
