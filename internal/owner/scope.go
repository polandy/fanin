package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// Errors of WidenScope; the API maps them to status codes.
var (
	// ErrNoGlobs is a scope widening without a glob.
	ErrNoGlobs = errors.New("owner: no globs to add")
	// ErrScopeClosed is a scope widening of a task that is done, merged or canceled.
	ErrScopeClosed = errors.New("owner: task scope is closed")
)

const (
	// ScopeWidenedDetail starts the scope_widened detail; the added globs follow (see SCENARIOS SC-3).
	ScopeWidenedDetail = "allowed_paths widened by the owner: "
	// noNewGlobs is the scope_widened detail of a widening whose globs the task already had.
	noNewGlobs = "no new globs"
)

// WidenScope adds globs to the allowed_paths of the live task id, checked by scope.Validate, and logs
// scope_widened; the scheduler then posts fanin/scope again on the task's PR head (see SCENARIOS SC-3).
func (s *Service) WidenScope(ctx context.Context, id model.TaskID, globs []string, reason string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := widenScopeTx(ctx, tx, id, globs, strings.TrimSpace(reason)); err != nil {
			return err
		}
		return interveneTask(ctx, tx, id, model.InterventionTaskScopeAdd)
	}); err != nil {
		return fmt.Errorf("owner: widen the scope of task %q: %w", id, err)
	}
	return nil
}

func widenScopeTx(ctx context.Context, tx *store.Tx, id model.TaskID, globs []string, reason string) error {
	return widenTx(ctx, tx, id, globs, ScopeWidenedDetail, reason, "")
}

// widenTx is the widening of widenScopeTx with the detail's lead and the event's actor; an empty actor is the
// context's.
func widenTx(ctx context.Context, tx *store.Tx, id model.TaskID, globs []string, lead, reason, actor string) error {
	if len(globs) == 0 {
		return fmt.Errorf("%w: pass --add with a repo-relative path or glob such as docs/dev/", ErrNoGlobs)
	}
	if err := scope.Validate(globs); err != nil {
		return err
	}
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	if task.State.Terminal() {
		return fmt.Errorf("%w: task %q is %s; only a live task takes a wider scope", ErrScopeClosed, id, task.State)
	}
	var added []string
	widened := slices.Clone(task.AllowedPaths)
	for _, g := range globs {
		if !slices.Contains(widened, g) {
			widened = append(widened, g)
			added = append(added, g)
		}
	}
	if err := scope.Validate(widened); err != nil {
		return err
	}
	if len(added) > 0 {
		if err := tx.SetTaskAllowedPaths(ctx, id, widened); err != nil {
			return err
		}
	}
	detail := lead + noNewGlobs
	if len(added) > 0 {
		detail = lead + strings.Join(added, ", ")
	}
	if reason != "" {
		detail += ": " + reason
	}
	ev := model.Event{Type: model.EventScopeWidened, Project: task.Project, TaskID: id, Detail: detail, Actor: actor}
	if run, err := tx.LatestRun(ctx, id); err == nil {
		ev.RunID = run.ID
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	_, err = tx.AppendEvent(ctx, ev)
	return err
}

// scopeQuestionPaths refuses a scope question whose paths scope.Validate would refuse on the widening.
func scopeQuestionPaths(q model.OwnerQuestion) error {
	if q.Kind != model.QuestionScope {
		return nil
	}
	if err := scope.Validate(q.WidenPaths); err != nil {
		return fmt.Errorf("%w: %w; name valid globs for the widen option", model.ErrInvalidQuestion, err)
	}
	return nil
}
