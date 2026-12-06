package report

import (
	"context"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// heartbeat writes a telemetry row of kind, which wakes nothing (SCENARIOS OB-15). A stalled run's heartbeat is a
// progress event with detail instead, so the scheduler moves the run back to working.
func (s *Service) heartbeat(ctx context.Context, id model.RunID, token string, kind model.TelemetryKind,
	detail string) error {
	stalled := false
	err := s.st.Quiet(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, project, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		if stalled = run.State == model.RunStalled; stalled {
			return nil
		}
		return tx.AddTelemetry(ctx, model.Telemetry{Project: project, TaskID: run.TaskID, RunID: id, Kind: kind})
	})
	if err != nil || !stalled {
		return err
	}
	return s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, project, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{
			Type: model.EventProgress, Project: project, TaskID: run.TaskID, RunID: id, Detail: detail,
		})
		return err
	})
}

// beatSince reports whether run's last tool-call heartbeat was recorded less than HookEvery before now.
func (s *Service) beatSince(id model.RunID, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	last, ok := s.beats[id]
	return ok && now.Sub(last) < HookEvery
}
