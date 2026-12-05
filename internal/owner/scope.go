package owner

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// ScopeDetail starts the task_scope_widened detail; the added paths follow, comma separated (see SCENARIOS OA-50).
const ScopeDetail = "scope widened by the owner: "

// WidenScope appends the paths not yet in the allowed_paths of task id and logs task_scope_widened; it returns the
// paths it added. The next head the scheduler reads posts fanin/scope from the new scope (see SCENARIOS OA-50).
func (s *Service) WidenScope(ctx context.Context, id model.TaskID, paths []string) ([]string, error) {
	var added []string
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		added, err = widenTx(ctx, tx, id, paths)
		return err
	}); err != nil {
		return nil, fmt.Errorf("owner: widen the scope of task %q: %w", id, err)
	}
	return added, nil
}

func widenTx(ctx context.Context, tx *store.Tx, id model.TaskID, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("%w: no path given; pass at least one --allow", scope.ErrInvalid)
	}
	task, err := tx.Task(ctx, id)
	if err != nil {
		return nil, err
	}
	if task.State.Terminal() {
		return nil, fmt.Errorf("%w: task %q is %s; queue a new task for the paths", ErrScopeClosed, id, task.State)
	}
	if len(task.AllowedPaths) == 0 {
		return nil, fmt.Errorf("%w: task %q has no allowed_paths, so nothing is out of scope", ErrNoScope, id)
	}
	next := slices.Clone(task.AllowedPaths)
	var added []string
	for _, p := range paths {
		if !slices.Contains(next, p) {
			next = append(next, p)
			added = append(added, p)
		}
	}
	if err := scope.Validate(next); err != nil {
		return nil, err
	}
	if len(added) == 0 {
		return nil, nil
	}
	if err := tx.SetTaskAllowedPaths(ctx, id, next); err != nil {
		return nil, err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskScopeWidened, Project: task.Project, TaskID: id,
		Detail: ScopeDetail + strings.Join(added, ", ")})
	return added, err
}
