package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// The batch sizes of the daily event retention pass: tasks and daemon events per transaction (ADR-0025).
const (
	EventPruneTasks  = 100
	EventPruneDaemon = 5000
)

// EventPrune is one batch of PruneEvents. A zero Before prunes no task, a zero DaemonBefore no daemon event.
type EventPrune struct {
	// Before is the task window: a task whose facts finished and whose events all lie before it is pruned whole.
	Before time.Time
	// DaemonBefore is the window of events without a task.
	DaemonBefore time.Time
	// Tasks and Daemon are the most tasks and daemon events the batch deletes.
	Tasks, Daemon int
}

// EventsPruned is what one batch deleted.
type EventsPruned struct {
	Tasks, TaskEvents, DaemonEvents int
}

// Full reports whether the batch reached a size limit of b, so another batch may find more.
func (p EventsPruned) Full(b EventPrune) bool {
	return (b.Tasks > 0 && p.Tasks >= b.Tasks) || (b.Daemon > 0 && p.DaemonEvents >= b.Daemon)
}

// PrunedMark records that the retention prune deleted the events of a task up to ThroughSeq (SCENARIOS OB-39).
type PrunedMark struct {
	Events     int
	ThroughSeq int64
	At         time.Time
}

// PruneEvents deletes one batch of events the stats layer has consumed and will not need again, in one transaction
// (SCENARIOS SF-17, ADR-0025). Besides ArchiveTasks it is the only path that deletes events. A task goes whole: only a terminal task whose
// facts finished before b.Before and whose events all lie at or below the watermark and before b.Before, and it gets
// a pruned_tasks mark in the same transaction. A daemon event goes once it is below the watermark and before
// b.DaemonBefore, unless it is a capacity change or the newest event of its project and type. While the stored facts
// version differs from model.FactsVersion it deletes nothing.
func (s *Store) PruneEvents(ctx context.Context, b EventPrune) (EventsPruned, error) {
	var out EventsPruned
	err := s.inTx(ctx, named("PruneEvents"), nil, func(tx *sql.Tx) error {
		out = EventsPruned{}
		var last int64
		var version int
		if err := tx.QueryRowContext(ctx, `SELECT last_seq, facts_version FROM stats_state WHERE id = 1`).
			Scan(&last, &version); err != nil {
			return fmt.Errorf("store: read the stats watermark: %w", err)
		}
		if version != model.FactsVersion {
			return nil
		}
		if !b.Before.IsZero() && b.Tasks > 0 {
			if err := pruneTasks(ctx, tx, s.clock.Now(), last, b, &out); err != nil {
				return err
			}
		}
		if !b.DaemonBefore.IsZero() && b.Daemon > 0 {
			res, err := tx.ExecContext(ctx, `DELETE FROM events WHERE seq IN (SELECT seq FROM events
				WHERE task_id = '' AND seq <= ?1 AND at < ?2
				AND type_id IS NOT (SELECT id FROM event_types WHERE name = ?3)
				AND seq NOT IN (SELECT MAX(seq) FROM events WHERE task_id = '' GROUP BY project_id, type_id)
				ORDER BY seq LIMIT ?4)`, last, toDB(b.DaemonBefore), string(model.EventCapacityChanged), b.Daemon)
			if err != nil {
				return fmt.Errorf("store: prune the daemon events before %s: %w", b.DaemonBefore.Format(time.RFC3339), err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("store: count the pruned daemon events: %w", err)
			}
			out.DaemonEvents = int(n)
		}
		return afterEventsDeleted(ctx, tx)
	})
	if err != nil {
		return EventsPruned{}, err
	}
	return out, nil
}

// prunedTask is one task a batch prunes: how many events it has and its newest seq.
type prunedTask struct {
	id     string
	events int
	last   int64
}

// pruneTasks deletes the events of up to b.Tasks prunable tasks and marks each in pruned_tasks.
func pruneTasks(ctx context.Context, tx *sql.Tx, now time.Time, last int64, b EventPrune, out *EventsPruned) error {
	var terminal []any
	for _, st := range model.AllTaskStates {
		if st.Terminal() {
			terminal = append(terminal, string(st))
		}
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(terminal)), ", ")
	args := append([]any{toDB(b.Before)}, terminal...)
	args = append(args, last, toDB(b.Before), b.Tasks)
	rows, err := tx.QueryContext(ctx, `SELECT e.task_id, COUNT(*), MAX(e.seq) FROM events e
		JOIN tasks t ON t.id = e.task_id
		JOIN task_facts f ON f.task_id = e.task_id AND f.finished_at > 0 AND f.finished_at < ?
		WHERE e.task_id != '' AND t.state IN (`+marks+`)
		GROUP BY e.task_id HAVING MAX(e.seq) <= ? AND MAX(e.at) < ?
		ORDER BY MIN(e.seq) LIMIT ?`, args...)
	if err != nil {
		return fmt.Errorf("store: list the tasks to prune before %s: %w", b.Before.Format(time.RFC3339), err)
	}
	tasks, err := scanAll(rows, func(sc scanner) (prunedTask, error) {
		var p prunedTask
		return p, sc.Scan(&p.id, &p.events, &p.last)
	})
	if err != nil {
		return fmt.Errorf("store: list the tasks to prune: %w", err)
	}
	for _, p := range tasks {
		if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE task_id = ? AND seq <= ?`, p.id, p.last); err != nil {
			return fmt.Errorf("store: prune the events of task %q: %w", p.id, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO pruned_tasks (task_id, events, through_seq, pruned_at)
			VALUES (?, ?, ?, ?) ON CONFLICT (task_id) DO UPDATE SET events = events + excluded.events,
			through_seq = excluded.through_seq, pruned_at = excluded.pruned_at`,
			p.id, p.events, p.last, toDB(now)); err != nil {
			return fmt.Errorf("store: mark task %q pruned: %w", p.id, err)
		}
		out.Tasks++
		out.TaskEvents += p.events
	}
	return nil
}

// PrunedEvents returns the prune mark of a task; ok is false when none of its events was pruned.
func (s *Store) PrunedEvents(ctx context.Context, task model.TaskID) (PrunedMark, bool, error) {
	return prunedMark(ctx, s.db, task)
}

// prunedMark reads the pruned_tasks row of task through q.
func prunedMark(ctx context.Context, q querier, task model.TaskID) (PrunedMark, bool, error) {
	var m PrunedMark
	var at int64
	err := q.QueryRowContext(ctx, `SELECT events, through_seq, pruned_at FROM pruned_tasks WHERE task_id = ?`,
		string(task)).Scan(&m.Events, &m.ThroughSeq, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return PrunedMark{}, false, nil
	}
	if err != nil {
		return PrunedMark{}, false, fmt.Errorf("store: read the prune mark of task %q: %w", task, err)
	}
	m.At = fromDB(at)
	return m, true, nil
}
