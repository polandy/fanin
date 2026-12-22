package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// refuseGate records that a gating task has no stored PR and starts no gate read: it asks the owner instead of
// gating an unknown PR (SCENARIOS GH-80).
func (s *Scheduler) refuseGate(ctx context.Context, p config.Project, run model.Run, ref string) error {
	s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: gating task has no pr; the gate read is refused",
		"pr", ref)
	detail := GateNoStoredPRDetail + ref
	delete(s.gates, run.TaskID)
	return s.askOwnerWith(ctx, p, run, model.StopOther, func(ctx context.Context, tx *store.Tx) (string, error) {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateRefused, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: detail})
		return BlockedDetail + run.Worker.Agent + ": " + detail, err
	})
}
