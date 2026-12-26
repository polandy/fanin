package store

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// StartMetDetail is the task_released detail of a wait for a start that was met, with the task that started (CH-95).
const StartMetDetail = "fanin dropped the wait for the start of %s: it has started"

// SetTaskAfter replaces the tasks that task id waits on; the caller logs why (see SCENARIOS OA-12).
func (t *Tx) SetTaskAfter(ctx context.Context, id model.TaskID, after []model.TaskID) error {
	return t.SetTaskAfterLevels(ctx, id, after, nil)
}

// SetTaskAfterLevels is SetTaskAfter with the verified edges named: nil keeps those of the current waits that stay, a
// list replaces them (SCENARIOS CH-64). A current wait for a start that stays keeps its level (CH-98).
func (t *Tx) SetTaskAfterLevels(ctx context.Context, id model.TaskID, after, verified []model.TaskID) error {
	cur, err := readTask(ctx, t.tx, id)
	if err != nil {
		return err
	}
	if verified == nil {
		verified = cur.AfterVerified
	}
	return t.writeAfter(ctx, id, after, verified, cur.AfterStarted)
}

// MoveTaskWait moves the wait of task id on from to to at its level; a wait on to that is there already keeps the
// stronger of both levels (SCENARIOS CH-64, CH-98). A task that does not wait on from stays as it is.
func (t *Tx) MoveTaskWait(ctx context.Context, id, from, to model.TaskID) error {
	cur, err := readTask(ctx, t.tx, id)
	if err != nil || !slices.Contains(cur.After, from) {
		return err
	}
	levels := []model.AfterLevel{cur.LevelOf(from)}
	if slices.Contains(cur.After, to) {
		levels = append(levels, cur.LevelOf(to))
	}
	var after []model.TaskID
	for _, a := range cur.After {
		if a == from {
			a = to
		}
		if !slices.Contains(after, a) {
			after = append(after, a)
		}
	}
	other := func(a model.TaskID) bool { return a == from || a == to }
	verified, started := slices.DeleteFunc(cur.AfterVerified, other), slices.DeleteFunc(cur.AfterStarted, other)
	switch {
	case slices.Contains(levels, model.AfterVerified):
		verified = append(verified, to)
	case !slices.Contains(levels, model.AfterMerged):
		started = append(started, to)
	}
	return t.writeAfter(ctx, id, after, verified, started)
}

func (t *Tx) writeAfter(ctx context.Context, id model.TaskID, after, verified, started []model.TaskID) error {
	enc, err := encodeAfter(after, verified, started)
	if err != nil {
		return fmt.Errorf("store: encode after of task %q: %w", id, err)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET after_ids = ?, updated_at = ?, revision = revision + 1
		WHERE id = ?`, enc, toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: set after of task %q: %w", id, err)
	}
	return nil
}

// newAfter is the after_ids JSON of the new task, without the waits for a start that are met already.
func (t *Tx) newAfter(ctx context.Context, task model.Task) (string, error) {
	after, started, err := t.openStarts(ctx, task.After, task.AfterStarted)
	if err != nil {
		return "", err
	}
	return encodeAfter(after, task.AfterVerified, started)
}

// openStarts returns after and started without the waits for a start that are met: the task at the end of the
// superseded_by chain has started once. An unreadable one is an error, never a met wait (SCENARIOS CH-95, CH-101).
func (t *Tx) openStarts(ctx context.Context, after, started []model.TaskID) (open, openStarted []model.TaskID,
	err error) {
	var met []model.TaskID
	for _, dep := range started {
		if !slices.Contains(after, dep) {
			continue
		}
		end, err := t.ResolveAfter(ctx, dep)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve the wait for the start of %s: %w", dep, err)
		}
		once, err := t.startedOnce(ctx, end)
		if err != nil {
			return nil, nil, err
		}
		if once {
			met = append(met, dep)
		}
	}
	if len(met) == 0 {
		return after, started, nil
	}
	isMet := func(id model.TaskID) bool { return slices.Contains(met, id) }
	return slices.DeleteFunc(slices.Clone(after), isMet), slices.DeleteFunc(slices.Clone(started), isMet), nil
}

// startedOnce reports whether task ever left the queue for a run; a task queued again after a run has (CH-97).
func (t *Tx) startedOnce(ctx context.Context, task model.Task) (bool, error) {
	if !beforeStart(task.State) && task.State != model.TaskCanceled {
		return true, nil
	}
	var ran bool
	if err := t.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE task_id = ?1)
		OR EXISTS (SELECT 1 FROM plans WHERE task_id = ?1)`, string(task.ID)).Scan(&ran); err != nil {
		return false, fmt.Errorf("store: read whether task %q has run: %w", task.ID, err)
	}
	return ran, nil
}

// beforeStart reports whether a task that never ran can be in state s.
func beforeStart(s model.TaskState) bool {
	return s == model.TaskQueued || s == model.TaskBacklog || s == model.TaskPaused
}

// startLeft drops the waits for the start of task when its move to state to starts it.
func (t *Tx) startLeft(ctx context.Context, task model.Task, to model.TaskState) error {
	if !beforeStart(task.State) || beforeStart(to) || to == model.TaskCanceled {
		return nil
	}
	return t.dropMetStarts(ctx)
}

// dropMetStarts drops every met wait for a start of the open tasks of all projects and logs it, so a stored one is
// always open and an edge once met is never armed again (SCENARIOS CH-95, CH-97).
func (t *Tx) dropMetStarts(ctx context.Context) error {
	var ids []model.TaskID
	if err := t.eachPair(ctx, func(id, state string) error {
		if !model.TaskState(state).Terminal() {
			ids = append(ids, model.TaskID(id))
		}
		return nil
	}, `SELECT id, state FROM tasks WHERE after_ids LIKE ?`,
		`%`+model.AfterLevelSep+string(model.AfterStarted)+`"%`); err != nil {
		return fmt.Errorf("store: read the waits for a start: %w", err)
	}
	for _, id := range ids {
		if err := t.dropMetStartsOf(ctx, id); err != nil {
			return fmt.Errorf("store: drop the met waits of task %q: %w", id, err)
		}
	}
	return nil
}

func (t *Tx) dropMetStartsOf(ctx context.Context, id model.TaskID) error {
	task, err := readTask(ctx, t.tx, id)
	if err != nil {
		return err
	}
	after, started, err := t.openStarts(ctx, task.After, task.AfterStarted)
	if err != nil || len(started) == len(task.AfterStarted) {
		return err
	}
	if err := t.writeAfter(ctx, id, after, task.AfterVerified, started); err != nil {
		return err
	}
	for _, dep := range task.AfterStarted {
		if slices.Contains(started, dep) {
			continue
		}
		if _, err := t.AppendEvent(ctx, model.Event{Type: model.EventTaskReleased, Project: task.Project, TaskID: id,
			Actor: model.ActorFanind, Detail: fmt.Sprintf(StartMetDetail, dep)}); err != nil {
			return err
		}
	}
	return nil
}
