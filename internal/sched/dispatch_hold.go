package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// consumePause clears a pending pause before the project's next worker and stops the project (FP-2).
func (s *Scheduler) consumePause(ctx context.Context, p config.Project) (bool, error) {
	paused := false
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		paused, err = tx.ConsumePause(ctx, p.Name)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("sched: consume the pause of %s: %w", p.Name, err)
	}
	if paused {
		s.stopped[p.Name] = true
		s.logFor(p.Name, "", "").InfoContext(ctx, "sched: paused before the next worker")
	}
	return paused, nil
}

// heldDetail is the log line of a task hold h keeps from a fresh worker.
func heldDetail(h model.Hold) string {
	if h.Kind == model.HoldStop {
		return StopHeldDetail
	}
	return CIHeldDetail
}

// hookHold is the kind of hold p's post-merge hook keeps and what it stops, for the failed detail (SCENARIOS MG-9).
func hookHold(p config.Project) (model.HoldKind, string) {
	if p.PostMergeFail == config.PostMergeFailStopAll {
		return model.HoldStop, "merging and new workers"
	}
	return model.HoldMerge, "merging"
}
