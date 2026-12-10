package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// DecisionFacts is what the gate and review steps decide on, kept in the task's task_loop row by the transaction that
// appends the event each fact comes from, so no decision reads the event log (SCENARIOS RP-29, GH-62).
type DecisionFacts struct {
	TaskID model.TaskID
	// VerdictSeq, VerdictDetail and VerdictAt are the newest gate_verdict event; VerdictSeq is 0 when there is none.
	VerdictSeq    int64
	VerdictDetail string
	VerdictAt     time.Time
	// ReviewRounds counts the review_result events.
	ReviewRounds int
	// Nudges counts the worker_nudged events per detail (the nudge name); nil when none.
	Nudges map[string]int
	// Reported lists the runs with a result_reported event after the last task_state one, by their last report.
	Reported []model.RunID
}

// HasVerdict reports whether the task has a gate verdict.
func (f DecisionFacts) HasVerdict() bool { return f.VerdictSeq > 0 }

// ReportedSinceMove reports whether run reported a result after the task's last move.
func (f DecisionFacts) ReportedSinceMove(run model.RunID) bool {
	return slices.Contains(f.Reported, run)
}

// DecisionFacts returns the facts of task id; an unknown task has none, a known one without a task_loop row is
// ErrNotFound and a broken JSON column ErrCorrupt (SCENARIOS RP-31).
func (s *Store) DecisionFacts(ctx context.Context, id model.TaskID) (DecisionFacts, error) {
	f := DecisionFacts{TaskID: id}
	var (
		at           int64
		nudges, runs string
	)
	err := s.db.QueryRowContext(ctx, `SELECT verdict_seq, verdict_detail, verdict_at, review_rounds, nudges,
		reported_runs FROM task_loop WHERE task_id = ?`, id).Scan(&f.VerdictSeq, &f.VerdictDetail, &at,
		&f.ReviewRounds, &nudges, &runs)
	if errors.Is(err, sql.ErrNoRows) {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE id = ?`, id).Scan(&n); err != nil {
			return f, fmt.Errorf("store: read task %s: %w", id, err)
		}
		if n == 0 {
			return f, nil
		}
		return f, fmt.Errorf("%w: no task_loop row for task %s; the store creates it with the task", ErrNotFound, id)
	}
	if err != nil {
		return f, fmt.Errorf("store: read the facts of task %s: %w", id, err)
	}
	f.VerdictAt = fromDB(at)
	if f.Nudges, err = decodeFact[map[string]int](nudges); err != nil {
		return f, fmt.Errorf("%w: nudges of task %s: %w", ErrCorrupt, id, err)
	}
	if f.Reported, err = decodeFact[[]model.RunID](runs); err != nil {
		return f, fmt.Errorf("%w: reported runs of task %s: %w", ErrCorrupt, id, err)
	}
	return f, nil
}

// createFacts inserts the task_loop row of a new task, holding its facts and no loop state.
func (t *Tx) createFacts(ctx context.Context, id model.TaskID) error {
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO task_loop (task_id, updated_at) VALUES (?, ?)`,
		id, toDB(t.now)); err != nil {
		return fmt.Errorf("store: create the facts of task %s: %w", id, err)
	}
	return nil
}

// noteFact updates the fact ev, appended as seq, sets in its task's task_loop row; other events set none.
func (t *Tx) noteFact(ctx context.Context, ev model.Event, seq int64) error {
	if ev.TaskID == "" {
		return nil
	}
	var err error
	switch ev.Type {
	case model.EventGateVerdict:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET verdict_seq = ?, verdict_detail = ?, verdict_at = ?
			WHERE task_id = ?`, seq, storedDetail(ev), toDB(ev.At), ev.TaskID)
	case model.EventReviewResult:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET review_rounds = review_rounds + 1 WHERE task_id = ?`,
			ev.TaskID)
	case model.EventTaskState:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET reported_runs = '' WHERE task_id = ?`, ev.TaskID)
	case model.EventWorkerNudged:
		err = t.updateFact(ctx, ev.TaskID, "nudges", func(raw string) (string, error) {
			n, err := decodeFact[map[string]int](raw)
			if n == nil {
				n = map[string]int{}
			}
			n[storedDetail(ev)]++
			return encodeFact(n, err)
		})
	case model.EventResultReported:
		err = t.updateFact(ctx, ev.TaskID, "reported_runs", func(raw string) (string, error) {
			runs, err := decodeFact[[]model.RunID](raw)
			runs = append(slices.DeleteFunc(runs, func(r model.RunID) bool { return r == ev.RunID }), ev.RunID)
			return encodeFact(runs, err)
		})
	}
	if err != nil {
		return fmt.Errorf("store: note the %s fact of task %s: %w", ev.Type, ev.TaskID, err)
	}
	return nil
}

// updateFact rewrites the JSON column col of task id with fn; a task without a row has no fact to update.
func (t *Tx) updateFact(ctx context.Context, id model.TaskID, col string, fn func(string) (string, error)) error {
	var raw string
	err := t.tx.QueryRowContext(ctx, `SELECT `+col+` FROM task_loop WHERE task_id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	next, err := fn(raw)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrCorrupt, col, err)
	}
	_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET `+col+` = ? WHERE task_id = ?`, next, id)
	return err
}

func decodeFact[T any](raw string) (T, error) {
	var v T
	if raw == "" {
		return v, nil
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return v, fmt.Errorf("decode %q: %w", raw, err)
	}
	return v, nil
}

// encodeFact is the JSON of v, unless decoding the value before already failed with err.
func encodeFact(v any, err error) (string, error) {
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode %v: %w", v, err)
	}
	return string(b), nil
}
