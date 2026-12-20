package store

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// finishedAt is the SQL of a task's finish time: when it entered its current, ended state (see tasks_state_finished).
const finishedAt = `COALESCE(NULLIF(state_since, 0), created_at)`

// EndedTaskStates are the states a task history lists: the task finished, though a failed one may still resume.
var EndedTaskStates = []model.TaskState{model.TaskDone, model.TaskFailed, model.TaskCanceled}

// Ended reports whether st is one of EndedTaskStates.
func Ended(st model.TaskState) bool { return slices.Contains(EndedTaskStates, st) }

// EndedKey is the position of an ended task in EndedTasks: its finish time and id.
type EndedKey struct {
	FinishedAt time.Time
	ID         model.TaskID
}

// EndedTasksQuery selects a page of EndedTasks.
type EndedTasksQuery struct {
	// State is the ended state to list: done, failed or canceled.
	State model.TaskState
	// Project limits the page to one project; empty lists all.
	Project string
	// Before starts the page after this key; nil starts at the newest.
	Before *EndedKey
	// Limit is the most tasks the page holds.
	Limit int
}

// EndedTasks returns up to q.Limit tasks in the ended state q.State, newest first by (finished_at, id) (SCENARIOS AC-13).
func (s *Store) EndedTasks(ctx context.Context, q EndedTasksQuery) ([]model.Task, error) {
	if !Ended(q.State) || q.Limit < 1 {
		return nil, fmt.Errorf("%w: ended tasks in state %q with limit %d; ask for done, failed or canceled with a limit >= 1",
			ErrInvalid, q.State, q.Limit)
	}
	where, args := `state = ?`, []any{string(q.State)}
	if q.Project != "" {
		where += ` AND project = ?`
		args = append(args, q.Project)
	}
	if q.Before != nil {
		f := toDB(q.Before.FinishedAt)
		where += ` AND (` + finishedAt + ` < ? OR (` + finishedAt + ` = ? AND id < ?))`
		args = append(args, f, f, string(q.Before.ID))
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE `+where+`
		ORDER BY `+finishedAt+` DESC, id DESC LIMIT ?`, append(args, q.Limit)...)
	if err != nil {
		return nil, fmt.Errorf("store: read the %s tasks: %w", q.State, err)
	}
	return scanAll(rows, scanTask)
}

// LastTaskEvents returns the newest limit events of task, in append order.
func (s *Store) LastTaskEvents(ctx context.Context, task model.TaskID, limit int) ([]model.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.task_id = ? ORDER BY e.seq DESC LIMIT ?`,
		string(task), limit)
	if err != nil {
		return nil, fmt.Errorf("store: read the last %d events of task %q: %w", limit, task, err)
	}
	evs, err := s.evq().all(ctx, rows)
	if err != nil {
		return nil, err
	}
	slices.Reverse(evs)
	return evs, nil
}

// TaskEventsOfType returns every event of type typ of task, in append order.
func (s *Store) TaskEventsOfType(ctx context.Context, task model.TaskID, typ model.EventType) ([]model.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.task_id = ? AND +e.type_id = `+typeID+`
		ORDER BY e.seq`,
		string(task), string(typ))
	if err != nil {
		return nil, fmt.Errorf("store: read the %s events of task %q: %w", typ, task, err)
	}
	return s.evq().all(ctx, rows)
}
