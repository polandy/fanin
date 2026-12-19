package api

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// hookOutcomes reads the post-merge hook outcome of the tasks of ids in three reads (SCENARIOS CH-65).
func (s *Server) hookOutcomes(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.HookOutcome, error) {
	out := make(map[model.TaskID]model.HookOutcome, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	evs := make(map[model.EventType]map[model.TaskID]model.Event, 3)
	for _, typ := range []model.EventType{model.EventMerged, model.EventHookFinished, model.EventHookFailed} {
		m, err := s.Source().LatestEventsOf(ctx, typ, ids)
		if err != nil {
			return nil, fmt.Errorf("read the %s events of the verified after-tasks: %w", typ, err)
		}
		evs[typ] = m
	}
	for _, id := range ids {
		out[id] = model.HookOutcomeOf(id, evs[model.EventMerged], evs[model.EventHookFinished], evs[model.EventHookFailed])
	}
	return out, nil
}

// verifiedDone lists the done tasks that an open task of tasks waits on at the verified level.
func verifiedDone(tasks []model.Task, done map[model.TaskID]bool) []model.TaskID {
	var ids []model.TaskID
	for _, t := range tasks {
		for _, id := range t.AfterVerified {
			if done[id] {
				ids = append(ids, id)
			}
		}
	}
	return ids
}
