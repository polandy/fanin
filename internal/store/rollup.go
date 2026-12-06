package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
)

// updateRollup recomputes stats_hourly from the first hour a change can touch, then folds the hours past
// stats.HourlyRetention into days and deletes what is past its retention (SCENARIOS SF-14 to SF-16). seq is the old
// watermark (0 for a rebuild), tasks are the ones just re-derived and slotSince is the hour the slot rows were
// recomputed from, when they were. It runs inside the stats transaction.
func updateRollup(ctx context.Context, tx *sql.Tx, now time.Time, seq int64, tasks []model.TaskID, slotSince time.Time, slotsRan bool) error {
	var compactedNs int64
	if err := tx.QueryRowContext(ctx, `SELECT compacted_to FROM stats_state WHERE id = 1`).Scan(&compactedNs); err != nil {
		return fmt.Errorf("store: read the compaction mark: %w", err)
	}
	compacted := fromDB(compactedNs)
	if from, ok, err := rollupSince(ctx, tx, seq, tasks, slotSince, slotsRan); err != nil {
		return err
	} else if ok {
		if err := rewriteHourly(ctx, tx, maxTime(from, compacted).Truncate(time.Hour)); err != nil {
			return err
		}
	}
	cutoff := now.Add(-stats.HourlyRetention).Truncate(stats.Day)
	if !cutoff.After(compacted) {
		return nil
	}
	return compactStats(ctx, tx, now, cutoff)
}

// rollupSince is the hour to recompute from; false when nothing changed. A re-derived task can only move rows
// from the hour it was created on, so that bounds the window.
func rollupSince(ctx context.Context, tx *sql.Tx, seq int64, tasks []model.TaskID, slotSince time.Time, slotsRan bool) (time.Time, bool, error) {
	if seq == 0 {
		return time.Time{}, true, nil
	}
	var from time.Time
	ok := slotsRan
	if slotsRan {
		from = slotSince
	}
	for _, id := range tasks {
		var created int64
		err := tx.QueryRowContext(ctx, `SELECT created_at FROM task_facts WHERE task_id = ?`, string(id)).Scan(&created)
		if err != nil && err != sql.ErrNoRows {
			return time.Time{}, false, fmt.Errorf("store: read the creation of task %q: %w", id, err)
		}
		c := fromDB(created)
		if !ok || c.Before(from) {
			from = c
		}
		ok = true
	}
	return from, ok, nil
}

// rewriteHourly replaces the rows from the hour from on with the rollup of the facts, the ledger, slot_hourly and
// slot_class_hourly.
func rewriteHourly(ctx context.Context, tx *sql.Tx, from time.Time) error {
	in := stats.RollupInput{}
	rows, err := tx.QueryContext(ctx, taskFactsSQL+` WHERE finished_at >= ? AND finished_at > 0`, toDB(from))
	if err != nil {
		return fmt.Errorf("store: read the facts to roll up: %w", err)
	}
	if in.Tasks, err = scanAll(rows, scanTaskFacts); err != nil {
		return fmt.Errorf("store: read the facts to roll up: %w", err)
	}
	rows, err = tx.QueryContext(ctx, ledgerRowSQL+` WHERE at >= ? ORDER BY id`, toDB(from))
	if err != nil {
		return fmt.Errorf("store: read the ledger to roll up: %w", err)
	}
	ledger, err := scanAll(rows, scanLedgerRow)
	if err != nil {
		return fmt.Errorf("store: read the ledger to roll up: %w", err)
	}
	projects, err := ledgerProjects(ctx, tx, toDB(from))
	if err != nil {
		return err
	}
	for _, r := range ledger {
		in.Tokens = append(in.Tokens, stats.TokenAt{Project: projects[r.id], Model: r.model, At: r.at, Billable: r.count.Billable()})
	}
	rows, err = tx.QueryContext(ctx, `SELECT hour, host, busy_seconds, available_seconds, unreachable_seconds
		FROM slot_hourly WHERE hour >= ?`, toDB(from))
	if err != nil {
		return fmt.Errorf("store: read the slot hours to roll up: %w", err)
	}
	if in.Slots, err = scanAll(rows, func(sc scanner) (stats.SlotHour, error) {
		var r stats.SlotHour
		var h int64
		err := sc.Scan(&h, &r.Host, &r.Busy, &r.Available, &r.Unreachable)
		r.Hour = fromDB(h)
		return r, err
	}); err != nil {
		return fmt.Errorf("store: read the slot hours to roll up: %w", err)
	}
	if in.Classes, err = slotClassHourly(ctx, tx, `hour >= ?`, toDB(from)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM stats_hourly WHERE hour >= ?`, toDB(from)); err != nil {
		return fmt.Errorf("store: clear the hourly rollup: %w", err)
	}
	for _, r := range stats.Rollup(in, from) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO stats_hourly (hour, project, metric, dimension, sum, count)
			VALUES (?, ?, ?, ?, ?, ?)`, toDB(r.Start), r.Project, r.Metric, r.Dimension, r.Sum, r.Count); err != nil {
			return fmt.Errorf("store: write the %s rollup of %s: %w", r.Metric, r.Start.Format(time.RFC3339), err)
		}
	}
	return nil
}

// ledgerProjects maps the ledger rows booked since from to their project.
func ledgerProjects(ctx context.Context, tx *sql.Tx, from int64) (map[int64]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, project FROM token_usage WHERE at >= ?`, from)
	if err != nil {
		return nil, fmt.Errorf("store: read the ledger projects: %w", err)
	}
	type pair struct {
		id      int64
		project string
	}
	pairs, err := scanAll(rows, func(sc scanner) (pair, error) {
		var p pair
		return p, sc.Scan(&p.id, &p.project)
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the ledger projects: %w", err)
	}
	out := make(map[int64]string, len(pairs))
	for _, p := range pairs {
		out[p.id] = p.project
	}
	return out, nil
}

// compactStats folds the hours before cutoff into stats_daily, drops the slot hours before it, deletes the facts
// past stats.FactsRetention and moves the compaction mark.
func compactStats(ctx context.Context, tx *sql.Tx, now, cutoff time.Time) error {
	c := toDB(cutoff)
	if _, err := tx.ExecContext(ctx, `INSERT INTO stats_daily (day, project, metric, dimension, sum, count)
		SELECT hour - hour % ?, project, metric, dimension, SUM(sum), SUM(count) FROM stats_hourly WHERE hour < ?
		GROUP BY 1, 2, 3, 4
		ON CONFLICT (day, project, metric, dimension) DO UPDATE SET sum = sum + excluded.sum, count = count + excluded.count`,
		int64(stats.Day), c); err != nil {
		return fmt.Errorf("store: fold the hourly rollup into days: %w", err)
	}
	for _, table := range []string{"stats_hourly", "slot_hourly", "slot_class_hourly"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE hour < ?`, c); err != nil {
			return fmt.Errorf("store: delete the compacted rows of %s: %w", table, err)
		}
	}
	if err := deleteOldFacts(ctx, tx, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE stats_state SET compacted_to = ? WHERE id = 1`, c); err != nil {
		return fmt.Errorf("store: move the compaction mark: %w", err)
	}
	return nil
}

// deleteOldFacts deletes the facts of tasks that finished before now minus stats.FactsRetention.
func deleteOldFacts(ctx context.Context, tx *sql.Tx, now time.Time) error {
	cut := toDB(now.Add(-stats.FactsRetention))
	if _, err := tx.ExecContext(ctx, `DELETE FROM run_facts WHERE task_id IN
		(SELECT task_id FROM task_facts WHERE finished_at > 0 AND finished_at < ?)`, cut); err != nil {
		return fmt.Errorf("store: delete the old run facts: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM slot_spans WHERE ended_at > 0 AND ended_at < ?`, cut); err != nil {
		return fmt.Errorf("store: delete the old slot spans: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM task_facts WHERE finished_at > 0 AND finished_at < ?`, cut); err != nil {
		return fmt.Errorf("store: delete the old task facts: %w", err)
	}
	return nil
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func readRollup(ctx context.Context, q querier, table, col string, from, to time.Time) ([]stats.RollupRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+col+`, project, metric, dimension, sum, count FROM `+table+`
		WHERE `+col+` >= ? AND `+col+` < ? ORDER BY `+col+`, project, metric, dimension`, toDB(from), toDB(to))
	if err != nil {
		return nil, fmt.Errorf("store: read %s: %w", table, err)
	}
	return scanAll(rows, func(sc scanner) (stats.RollupRow, error) {
		var r stats.RollupRow
		var at int64
		err := sc.Scan(&at, &r.Project, &r.Metric, &r.Dimension, &r.Sum, &r.Count)
		r.Start = fromDB(at)
		return r, err
	})
}

// StatsHourly returns the hourly rollup rows of the hours from the one containing from up to to.
func (s *Store) StatsHourly(ctx context.Context, from, to time.Time) ([]stats.RollupRow, error) {
	return readRollup(ctx, s.db, "stats_hourly", "hour", from.Truncate(time.Hour), to)
}

// StatsDaily returns the compacted daily rows of the days from the one containing from up to to.
func (s *Store) StatsDaily(ctx context.Context, from, to time.Time) ([]stats.RollupRow, error) {
	return readRollup(ctx, s.db, "stats_daily", "day", from.Truncate(stats.Day), to)
}

// PruneEvents deletes the events before the given time that the stats layer has already consumed and will not
// need again (SCENARIOS SF-17): only up to the watermark, only of tasks whose facts are final and older than before and whose events all lie below it,
// never a capacity change, and nothing while the facts await a rebuild. It returns how many events it deleted. The
// watermark is read in the same transaction, so an event the update has not seen is never deleted.
func (s *Store) PruneEvents(ctx context.Context, before time.Time) (int, error) {
	var n int64
	err := s.inTx(ctx, named("PruneEvents"), func(tx *sql.Tx) error {
		var last int64
		var version int
		if err := tx.QueryRowContext(ctx, `SELECT last_seq, facts_version FROM stats_state WHERE id = 1`).
			Scan(&last, &version); err != nil {
			return fmt.Errorf("store: read the stats watermark: %w", err)
		}
		if version != stats.FactsVersion {
			return nil
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM events WHERE seq <= ?1 AND at < ?2 AND type != ?3
			AND (task_id = '' OR (task_id IN (SELECT task_id FROM task_facts WHERE finished_at > 0 AND finished_at < ?2)
				AND NOT EXISTS (SELECT 1 FROM events e WHERE e.task_id = events.task_id AND e.seq > ?1)))`,
			last, toDB(before), string(model.EventCapacityChanged))
		if err != nil {
			return fmt.Errorf("store: prune the events before %s: %w", before.Format(time.RFC3339), err)
		}
		n, err = res.RowsAffected()
		return err
	})
	return int(n), err
}
