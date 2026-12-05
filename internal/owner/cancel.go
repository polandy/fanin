package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// DefaultCancelReason is the reason of a cancel that gives none.
const DefaultCancelReason = "cancelled by the owner"

// cancelAnswer closes the open question of a cancelled task.
const cancelAnswer = "task cancelled: "

// ReplacedDetail follows the reason in the task_cancelled detail of a cancel with a replacement; the replacement
// and, after " for ", the tasks whose waits moved to it follow (see SCENARIOS OA-22).
const ReplacedDetail = "; replaced by "

// replacedFor introduces the tasks whose waits moved to the replacement.
const replacedFor = " for "

// Cancel ends a task for good with reason: its open run and question close, the task becomes canceled and
// task_cancelled is appended last. A done, merged or canceled task is ErrNotCancellable (see SCENARIOS OA-8).
// A non-empty replacement takes over the waits of the queued tasks that waited on it; without one each of them
// is asked at once (see SCENARIOS OA-22), unless one other open task has its title (OA-47).
func (s *Service) Cancel(ctx context.Context, id, replacement model.TaskID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = DefaultCancelReason
	}
	replacement = model.TaskID(strings.TrimSpace(string(replacement)))
	var asked []askedQuestion
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		asked, err = cancelTx(ctx, tx, id, replacement, reason)
		return err
	})
	if err != nil {
		return fmt.Errorf("owner: cancel task %q: %w", id, err)
	}
	s.notifyAll(ctx, asked)
	return nil
}

// cancelTx is Cancel inside tx; it returns the questions it asked the dependents.
func cancelTx(ctx context.Context, tx *store.Tx, id, replacement model.TaskID, reason string) ([]askedQuestion,
	error) {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return nil, err
	}
	if task.State.Terminal() || task.State == model.TaskPostMerge {
		return nil, fmt.Errorf("%w: task %q is %s; only an open task that is not merged can be cancelled",
			ErrNotCancellable, id, task.State)
	}
	deps, err := dependents(ctx, tx, task)
	if err != nil {
		return nil, err
	}
	if replacement != "" {
		if err := checkReplacement(ctx, tx, task, replacement, deps); err != nil {
			return nil, err
		}
	} else if len(deps) > 0 {
		if replacement, err = findReplacement(ctx, tx, task, deps); err != nil {
			return nil, err
		}
	}
	if err := cancelRun(ctx, tx, id, reason); err != nil {
		return nil, err
	}
	if err := closeQuestions(ctx, tx, id, cancelAnswer+reason); err != nil {
		return nil, err
	}
	if err := tx.SetTaskState(ctx, id, model.TaskCanceled, reason); err != nil {
		return nil, err
	}
	detail := reason
	var asked []askedQuestion
	if replacement != "" {
		detail, err = rewire(ctx, tx, deps, id, replacement, reason)
	} else {
		asked, err = askDependents(ctx, tx, deps)
	}
	if err != nil {
		return nil, err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventTaskCancelled, Project: task.Project, TaskID: id,
		Detail: detail})
	return asked, err
}

// findReplacement returns the one other open task of task's project with its title when it is a valid replacement
// for deps, else empty (see SCENARIOS OA-47).
func findReplacement(ctx context.Context, tx *store.Tx, task model.Task, deps []model.Task) (model.TaskID, error) {
	all, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return "", err
	}
	var twins []model.TaskID
	for _, t := range all {
		if t.ID != task.ID && t.Title == task.Title && !t.State.Terminal() && t.State != model.TaskPostMerge {
			twins = append(twins, t.ID)
		}
	}
	if len(twins) != 1 {
		return "", nil
	}
	if err := checkReplacement(ctx, tx, task, twins[0], deps); err != nil {
		if errors.Is(err, ErrBadReplacement) {
			return "", nil
		}
		return "", err
	}
	return twins[0], nil
}

// checkReplacement refuses a replacement for task that is task itself, unknown, of another project, failed or
// canceled, or that would wait on itself once deps wait on it.
func checkReplacement(ctx context.Context, tx *store.Tx, task model.Task, repl model.TaskID, deps []model.Task) error {
	if repl == task.ID {
		return fmt.Errorf("%w: task %q cannot replace itself; name another task of project %s", ErrBadReplacement,
			repl, task.Project)
	}
	r, err := tx.Task(ctx, repl)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return fmt.Errorf("%w: replacement %q is no task; list the tasks with 'fanin task list'", ErrBadReplacement,
			repl)
	case err != nil:
		return err
	case r.Project != task.Project:
		return fmt.Errorf("%w: replacement %q belongs to project %s, not %s", ErrBadReplacement, repl, r.Project,
			task.Project)
	case r.State == model.TaskFailed || r.State == model.TaskCanceled:
		return fmt.Errorf("%w: replacement %q is %s; name a task that can still get done", ErrBadReplacement, repl,
			r.State)
	}
	all, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return err
	}
	if path := cyclePath(all, task.ID, repl, deps); path != nil {
		return fmt.Errorf("%w: replacement %q would wait on itself: %s; name a task that does not wait on %s",
			ErrBadReplacement, repl, joinIDs(path, " -> "), task.ID)
	}
	return nil
}

// cyclePath returns the waits from repl back to repl once each of deps waits on repl instead of id, or nil.
func cyclePath(all []model.Task, id, repl model.TaskID, deps []model.Task) []model.TaskID {
	after := make(map[model.TaskID][]model.TaskID, len(all))
	for _, t := range all {
		after[t.ID] = t.After
	}
	isDep := make(map[model.TaskID]bool, len(deps))
	for _, d := range deps {
		isDep[d.ID] = true
		after[d.ID] = rewired(d.After, id, repl)
	}
	seen := map[model.TaskID]bool{}
	var walk func(n model.TaskID, path []model.TaskID) []model.TaskID
	walk = func(n model.TaskID, path []model.TaskID) []model.TaskID {
		path = append(slices.Clone(path), n)
		if isDep[n] {
			return append(path, repl)
		}
		if seen[n] {
			return nil
		}
		seen[n] = true
		for _, a := range after[n] {
			if p := walk(a, path); p != nil {
				return p
			}
		}
		return nil
	}
	return walk(repl, nil)
}

// rewired returns after with id replaced by repl, each task once.
func rewired(after []model.TaskID, id, repl model.TaskID) []model.TaskID {
	out := make([]model.TaskID, 0, len(after))
	for _, a := range after {
		if a == id {
			a = repl
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// rewire moves the waits of deps from id to repl and returns the task_cancelled detail that records it.
func rewire(ctx context.Context, tx *store.Tx, deps []model.Task, id, repl model.TaskID, reason string) (string,
	error) {
	ids := make([]model.TaskID, 0, len(deps))
	for _, d := range deps {
		if err := tx.SetTaskAfter(ctx, d.ID, rewired(d.After, id, repl)); err != nil {
			return "", err
		}
		ids = append(ids, d.ID)
	}
	detail := reason + ReplacedDetail + string(repl)
	if len(ids) > 0 {
		detail += replacedFor + joinIDs(ids, ", ")
	}
	return detail, nil
}

// askDependents asks the stuck question of each dependent that has no open question.
func askDependents(ctx context.Context, tx *store.Tx, deps []model.Task) ([]askedQuestion, error) {
	var out []askedQuestion
	for _, d := range deps {
		a, ok, err := askStuckTx(ctx, tx, d)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, a)
		}
	}
	return out, nil
}

// joinIDs joins ids with sep.
func joinIDs(ids []model.TaskID, sep string) string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}
	return strings.Join(out, sep)
}

// askedQuestion is a question stored in a transaction; its note goes out once the transaction commits.
type askedQuestion struct {
	project, id string
	q           model.OwnerQuestion
}

// askStuckTx stores the stuck question of task unless it has an open question or is not stuck.
func askStuckTx(ctx context.Context, tx *store.Tx, task model.Task) (askedQuestion, bool, error) {
	if _, err := tx.OpenTaskQuestion(ctx, task.ID); !errors.Is(err, store.ErrNotFound) {
		return askedQuestion{}, false, err
	}
	q, ok, err := stuckQuestion(ctx, tx, task)
	if err != nil || !ok {
		return askedQuestion{}, false, err
	}
	id, err := tx.AskQuestion(ctx, q)
	if err != nil {
		return askedQuestion{}, false, err
	}
	return askedQuestion{project: task.Project, id: id, q: q}, true, nil
}

// notifyAll pushes a note about each asked question.
func (s *Service) notifyAll(ctx context.Context, asked []askedQuestion) {
	for _, a := range asked {
		s.notifyQuestion(ctx, a.project, a.id, a.q)
	}
}
