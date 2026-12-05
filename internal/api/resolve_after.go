package api

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// resolveAfter sets the waits of dto to the ends of their superseded_by chains, each once; a wait on a task the
// source does not hold stays as it is. A chain that cannot be resolved keeps the raw waits, marks dto with
// AfterError and is logged, so one bad chain never fails the whole answer (SCENARIOS CH-17).
func (s *Server) resolveAfter(ctx context.Context, t model.Task, dto *wire.Task) {
	after, err := s.chainEnds(ctx, t)
	if err != nil {
		s.Logger().WarnContext(ctx, "api: resolve waits", "task_id", t.ID, "project", t.Project, "err", err)
		dto.AfterError = err.Error()
		return
	}
	dto.After = after
}

// chainEnds returns the ends of the superseded_by chains of the waits of t, each once.
func (s *Server) chainEnds(ctx context.Context, t model.Task) ([]string, error) {
	after := make([]string, 0, len(t.After))
	for _, id := range t.After {
		lookup := func(next model.TaskID) (model.Task, error) {
			task, err := s.Source().Task(ctx, next)
			if next == id && errors.Is(err, store.ErrNotFound) {
				return model.Task{ID: id}, nil
			}
			return task, err
		}
		end, err := model.ResolveAfter(id, lookup)
		if err != nil {
			return nil, fmt.Errorf("resolve wait %s of task %s: %w", id, t.ID, err)
		}
		if !slices.Contains(after, string(end.ID)) {
			after = append(after, string(end.ID))
		}
	}
	return after, nil
}
