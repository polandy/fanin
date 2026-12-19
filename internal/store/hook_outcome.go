package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// HookOutcomesOf returns the post-merge hook outcome of each task of ids: the newest hook_finished or hook_failed
// event after the task's newest merged event decides; none, or a read that finds no merge, is HookUnknown
// (SCENARIOS CH-65, CH-66).
func (s *Store) HookOutcomesOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.HookOutcome, error) {
	out := make(map[model.TaskID]model.HookOutcome, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	merged, err := s.LatestEventsOf(ctx, model.EventMerged, ids)
	if err != nil {
		return nil, fmt.Errorf("store: read the merges for the hook outcomes: %w", err)
	}
	finished, err := s.LatestEventsOf(ctx, model.EventHookFinished, ids)
	if err != nil {
		return nil, fmt.Errorf("store: read the finished hooks: %w", err)
	}
	failed, err := s.LatestEventsOf(ctx, model.EventHookFailed, ids)
	if err != nil {
		return nil, fmt.Errorf("store: read the failed hooks: %w", err)
	}
	for _, id := range ids {
		out[id] = model.HookOutcomeOf(id, merged, finished, failed)
	}
	return out, nil
}
