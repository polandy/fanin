package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/store"
)

// pickUsageWhat labels the picker's token_usage event.
const pickUsageWhat = "pick"

// recordUsage books a headless run's tokens in the ledger as phase, labelled what, with the model that ran it. A
// run without a usage reading is booked as one missing reading; a failed run, with no usage at all, books nothing.
func (s *Scheduler) recordUsage(ctx context.Context, p config.Project, id model.TaskID, phase model.Phase,
	what, mdl string, u headless.Usage) error {
	if u.Total() == 0 && !u.Missing {
		return nil
	}
	rec := model.TokenUsage{Project: p.Name, TaskID: id, Model: mdl, Phase: phase, Label: what,
		TokenCount: model.TokenCount{Input: int64(u.Input), CacheCreation: int64(u.CacheCreation),
			CacheRead: int64(u.CacheRead), Output: int64(u.Output)}}
	if u.Missing {
		rec.Missing = 1
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.AddTokenUsage(ctx, rec)
	})
	if err != nil {
		return fmt.Errorf("sched: record the %s usage of task %s: %w", what, id, err)
	}
	return nil
}
