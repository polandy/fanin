package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Tombstone is what stays live of an archived task.
type Tombstone struct {
	ID           model.TaskID
	Project      string
	Title        string
	State        model.TaskState
	PR           int
	SupersededBy model.TaskID
	After        []model.TaskID
	CreatedAt    time.Time
	FinishedAt   time.Time
	ArchivedAt   time.Time
	File         string
	// Origin is where the task came from; empty when it was archived before origins were recorded (SF-88).
	Origin model.Origin
}

// Task is the tombstone as a task row: enough for waits, superseded_by chains and listings.
func (t Tombstone) Task() model.Task {
	return model.Task{ID: t.ID, Project: t.Project, Title: t.Title, State: t.State, PR: t.PR,
		SupersededBy: t.SupersededBy, After: t.After, CreatedAt: t.CreatedAt, UpdatedAt: t.FinishedAt,
		StateSince: t.FinishedAt}
}

const tombstoneColumns = `id, project, title, state, pr, superseded_by, after_ids, created_at, finished_at,
	archived_at, archive_file, origin`

func scanTombstone(sc scanner) (Tombstone, error) {
	var (
		t                         Tombstone
		id, state, super, after   string
		origin                    string
		created, finished, stored int64
	)
	if err := sc.Scan(&id, &t.Project, &t.Title, &state, &t.PR, &super, &after, &created, &finished, &stored,
		&t.File, &origin); err != nil {
		return Tombstone{}, err
	}
	st, err := model.ParseTaskState(state)
	if err != nil {
		return Tombstone{}, corrupt("tombstone", id, err)
	}
	if err := json.Unmarshal([]byte(after), &t.After); err != nil {
		return Tombstone{}, corrupt("tombstone", id, err)
	}
	if t.Origin, err = model.ParseOrigin(origin); err != nil {
		return Tombstone{}, corrupt("tombstone", id, err)
	}
	if t.Origin == model.OriginUnknown && strings.HasPrefix(t.Title, FollowUpTitle) {
		t.Origin = model.OriginFollowUp
	}
	t.ID, t.State, t.SupersededBy = model.TaskID(id), st, model.TaskID(super)
	t.CreatedAt, t.FinishedAt, t.ArchivedAt = fromDB(created), fromDB(finished), fromDB(stored)
	return t, nil
}

func readTombstone(ctx context.Context, q querier, id model.TaskID) (Tombstone, error) {
	t, err := scanTombstone(q.QueryRowContext(ctx, `SELECT `+tombstoneColumns+` FROM task_tombstones WHERE id = ?`,
		string(id)))
	if err != nil {
		return Tombstone{}, notFound(err, "archived task", string(id))
	}
	return t, nil
}

// Tombstone reads what stays live of an archived task; a task that was never archived is ErrNotFound.
func (s *Store) Tombstone(ctx context.Context, id model.TaskID) (Tombstone, error) {
	return readTombstone(ctx, s.db, id)
}

// Tombstones lists every tombstone by id.
func (s *Store) Tombstones(ctx context.Context) ([]Tombstone, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+tombstoneColumns+` FROM task_tombstones ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: read the tombstones: %w", err)
	}
	return scanAll(rows, scanTombstone)
}

// TombstoneCount counts the archived tasks.
func (s *Store) TombstoneCount(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_tombstones`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count the tombstones: %w", err)
	}
	return n, nil
}

// readTaskRef reads task id, or its tombstone as a task once it is archived; neither is ErrNotFound.
func readTaskRef(ctx context.Context, q querier, id model.TaskID) (model.Task, error) {
	t, err := readTask(ctx, q, id)
	if !errors.Is(err, ErrNotFound) {
		return t, err
	}
	ts, err := readTombstone(ctx, q, id)
	if err != nil {
		return model.Task{}, err
	}
	return ts.Task(), nil
}

// TaskRef reads task id, or its tombstone once it is archived, for waits, chains and id checks (OB-43).
func (s *Store) TaskRef(ctx context.Context, id model.TaskID) (model.Task, error) {
	return readTaskRef(ctx, s.db, id)
}

// TaskRef reads task id, or its tombstone once it is archived, inside the transaction (OB-43).
func (t *Tx) TaskRef(ctx context.Context, id model.TaskID) (model.Task, error) {
	return readTaskRef(ctx, t.tx, id)
}

// archivedIDError is the error of a task insert that failed: ErrInvalid when id belongs to an archived task.
func archivedIDError(ctx context.Context, q querier, id model.TaskID, err error) error {
	if _, terr := readTombstone(ctx, q, id); terr == nil {
		return fmt.Errorf("%w: task id %q belongs to an archived task; ids are never reused, leave the id out to get "+
			"the next free one", ErrInvalid, id)
	}
	return fmt.Errorf("store: create task %q: %w", id, err)
}
