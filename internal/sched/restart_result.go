package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// readCutOff reports whether task id's gate was not read since its latest result or retry (SCENARIOS SP-18).
func (s *Scheduler) readCutOff(ctx context.Context, id model.TaskID) (bool, error) {
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return false, fmt.Errorf("read the events: %w", err)
	}
	var asked, read int64
	for _, ev := range evs {
		switch ev.Type {
		case model.EventResultReported, model.EventGateRetried:
			asked = ev.Seq
		case model.EventGateVerdict:
			read = ev.Seq
		}
	}
	return asked > read, nil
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
	evs, err := s.d.Store.Events(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the events: %w", err)
	}
	var result, state int64
	for _, ev := range evs {
		switch {
		case ev.RunID != run.ID:
		case ev.Type == model.EventResultReported:
			result = ev.Seq
		case ev.Type == model.EventRunState:
			state = ev.Seq
		}
	}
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
	evs, err := s.d.Store.Events(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the events: %w", err)
	}
	var goSeq, verdictSeq int64
	for _, ev := range evs {
		switch ev.Type {
		case model.EventOwnerGo:
			goSeq = ev.Seq
		case model.EventGateVerdict:
			verdictSeq = ev.Seq
		}
	}
	if goSeq <= verdictSeq || goSeq > s.cursors[p.Name] {
		return nil
	}
	return s.ownerGo(ctx, p, t.ID)
}
