package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// SetGateRecord writes the gate reading of its task with its phase, replacing the one before; it appends no event
// (SCENARIOS GH-86).
func (t *Tx) SetGateRecord(ctx context.Context, r model.GateRecord) error {
	if r.TaskID == "" || r.Phase == "" {
		return fmt.Errorf("%w: gate record of task %q with phase %q; name the task and the phase", ErrInvalid,
			r.TaskID, r.Phase)
	}
	raw, err := json.Marshal(r.Reading)
	if err != nil {
		return fmt.Errorf("store: encode the gate reading of task %s: %w", r.TaskID, err)
	}
	_, err = t.tx.ExecContext(ctx, `INSERT INTO task_gate (task_id, head, gate_phase, since, read_at, reading)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (task_id) DO UPDATE SET head = excluded.head,
		gate_phase = excluded.gate_phase, since = excluded.since, read_at = excluded.read_at, reading = excluded.reading`,
		r.TaskID, r.Reading.Head, string(r.Phase), toDB(r.Since), toDB(r.ReadAt), string(raw))
	if err != nil {
		return fmt.Errorf("store: write the gate record of task %s: %w", r.TaskID, err)
	}
	return nil
}

const gateRecordColumns = `task_id, gate_phase, since, read_at, reading`

func scanGateRecord(sc scanner) (model.GateRecord, error) {
	var (
		r             model.GateRecord
		phase, raw    string
		since, readAt int64
	)
	if err := sc.Scan(&r.TaskID, &phase, &since, &readAt, &raw); err != nil {
		return r, err
	}
	r.Phase, r.Since, r.ReadAt = model.GatePhase(phase), fromDB(since), fromDB(readAt)
	if err := json.Unmarshal([]byte(raw), &r.Reading); err != nil {
		return r, fmt.Errorf("%w: gate reading of task %s: %w", ErrCorrupt, r.TaskID, err)
	}
	return r, nil
}

// GateRecord reads the gate record of task id; ok is false when it has none.
func (s *Store) GateRecord(ctx context.Context, id model.TaskID) (model.GateRecord, bool, error) {
	r, err := scanGateRecord(s.db.QueryRowContext(ctx, `SELECT `+gateRecordColumns+` FROM task_gate WHERE task_id = ?`,
		id))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return model.GateRecord{}, false, nil
	case err != nil:
		return model.GateRecord{}, false, fmt.Errorf("store: read the gate record of task %s: %w", id, err)
	}
	return r, true, nil
}

// GateRecordsOf returns the gate record of each task of ids in one read; a task without one is absent.
func (s *Store) GateRecordsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.GateRecord, error) {
	out := map[model.TaskID]model.GateRecord{}
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := taskMarks(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT `+gateRecordColumns+` FROM task_gate WHERE task_id IN (`+marks+`)`,
		args...)
	if err != nil {
		return nil, fmt.Errorf("store: read the gate records of %d tasks: %w", len(ids), err)
	}
	recs, err := scanAll(rows, scanGateRecord)
	if err != nil {
		return nil, fmt.Errorf("store: read the gate records of %d tasks: %w", len(ids), err)
	}
	for _, r := range recs {
		out[r.TaskID] = r
	}
	return out, nil
}

// CIGreenSpans returns, newest first and at most limit, how long CI took on each head of project whose stored runs
// all passed: from the first start to the last finish. A head with a run of no start time is left out (GH-90).
func (s *Store) CIGreenSpans(ctx context.Context, project string, limit int) ([]time.Duration, error) {
	success, err := model.CIConclusionCode(model.CIConclusionSuccess)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT MAX(r.finished_at) - MIN(r.started_at) FROM ci_runs r
		JOIN ci_heads h ON h.id = r.head_id WHERE h.project = ? GROUP BY r.head_id
		HAVING MIN(r.started_at) > 0 AND SUM(r.conclusion != ?) = 0 ORDER BY MAX(r.finished_at) DESC LIMIT ?`,
		project, success, limit)
	if err != nil {
		return nil, fmt.Errorf("store: read the green CI spans of %s: %w", project, err)
	}
	out, err := scanAll(rows, func(sc scanner) (time.Duration, error) {
		var ns int64
		err := sc.Scan(&ns)
		return time.Duration(ns), err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the green CI spans of %s: %w", project, err)
	}
	return out, nil
}
