package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
)

// rollupPlan is the stats_hourly rows from the hour from on.
type rollupPlan struct {
	from time.Time
	rows []stats.RollupRow
}

// planRollup recomputes stats_hourly from the first hour a change can touch, with the plan's tasks and slot rows in
// place of the stored ones (SCENARIOS SF-14); nil when nothing changed. seq is the old watermark (0 for a rebuild).
func planRollup(ctx context.Context, q querier, p *statsPlan, seq int64) (*rollupPlan, error) {
	written := p.written()
	from, ok, err := rollupSince(ctx, q, p, seq, written)
	if err != nil || !ok {
		return nil, err
	}
	from = maxTime(from, fromDB(p.mark.compacts)).Truncate(time.Hour)
	in, err := rollupInput(ctx, q, from, p.slots, written)
	if err != nil {
		return nil, err
	}
	for _, d := range p.tasks {
		if f := toDB(d.tf.FinishedAt); !d.keep && f > 0 && f >= toDB(from) {
			in.Tasks = append(in.Tasks, storedFacts(d.tf))
		}
	}
	return &rollupPlan{from: from, rows: stats.Rollup(in, from)}, nil
}

// writeRollup replaces the hourly rows from the plan's first hour on, then folds the hours past
// stats.HourlyRetention into days and deletes what is past its retention (SCENARIOS SF-14 to SF-16).
func writeRollup(ctx context.Context, tx *sql.Tx, now time.Time, rp *rollupPlan, compacted time.Time) error {
	if rp != nil {
		if _, err := tx.ExecContext(ctx, `DELETE FROM stats_hourly WHERE hour >= ?`, toDB(rp.from)); err != nil {
			return fmt.Errorf("store: clear the hourly rollup: %w", err)
		}
		for _, r := range rp.rows {
			if _, err := tx.ExecContext(ctx, `INSERT INTO stats_hourly (hour, project, metric, dimension, sum, count)
				VALUES (?, ?, ?, ?, ?, ?)`, toDB(r.Start), r.Project, r.Metric, r.Dimension, r.Sum, r.Count); err != nil {
				return fmt.Errorf("store: write the %s rollup of %s: %w", r.Metric, r.Start.Format(time.RFC3339), err)
			}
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
func rollupSince(ctx context.Context, q querier, p *statsPlan, seq int64, written map[model.TaskID]*derivedTask) (time.Time, bool, error) {
	if seq == 0 {
		return time.Time{}, true, nil
	}
	var from time.Time
	ok := p.slots != nil
	if ok {
		from = p.slots.from
	}
	for _, d := range p.tasks {
		var created int64
		if w := written[d.id]; w != nil {
			created = toDB(w.tf.CreatedAt)
		} else {
			err := q.QueryRowContext(ctx, `SELECT created_at FROM task_facts WHERE task_id = ?`, string(d.id)).Scan(&created)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return time.Time{}, false, fmt.Errorf("store: read the creation of task %q: %w", d.id, err)
			}
		}
		c := fromDB(created)
		if !ok || c.Before(from) {
			from = c
		}
		ok = true
	}
	return from, ok, nil
}

// rollupInput reads the stored facts, the ledger and the slot rows from the hour from on, without the facts of
// written and with the slot rows of sp, when set, from its first hour on. The caller adds the written facts.
func rollupInput(ctx context.Context, q querier, from time.Time, sp *slotPlan, written map[model.TaskID]*derivedTask) (stats.RollupInput, error) {
	in := stats.RollupInput{}
	rows, err := q.QueryContext(ctx, taskFactsSQL+` WHERE finished_at >= ? AND finished_at > 0`, toDB(from))
	if err != nil {
		return in, fmt.Errorf("store: read the facts to roll up: %w", err)
	}
	stored, err := scanAll(rows, scanTaskFacts)
	if err != nil {
		return in, fmt.Errorf("store: read the facts to roll up: %w", err)
	}
	for _, f := range stored {
		if written[f.TaskID] == nil {
			in.Tasks = append(in.Tasks, f)
		}
	}
	rows, err = q.QueryContext(ctx, ledgerRowSQL+` WHERE at >= ? ORDER BY id`, toDB(from))
	if err != nil {
		return in, fmt.Errorf("store: read the ledger to roll up: %w", err)
	}
	ledger, err := scanAll(rows, scanLedgerRow)
	if err != nil {
		return in, fmt.Errorf("store: read the ledger to roll up: %w", err)
	}
	projects, err := ledgerProjects(ctx, q, toDB(from))
	if err != nil {
		return in, err
	}
	for _, r := range ledger {
		in.Tokens = append(in.Tokens, stats.TokenAt{Project: projects[r.id], Model: r.model, At: r.at, Billable: r.count.Billable()})
	}
	slotWhere, slotArgs := `hour >= ?`, []any{toDB(from)}
	if sp != nil {
		slotWhere, slotArgs = `hour >= ? AND hour < ?`, []any{toDB(from), toDB(sp.from)}
	}
	rows, err = q.QueryContext(ctx, `SELECT hour, host, busy_seconds, available_seconds, unreachable_seconds
		FROM slot_hourly WHERE `+slotWhere, slotArgs...)
	if err != nil {
		return in, fmt.Errorf("store: read the slot_hourly rows to roll up: %w", err)
	}
	if in.Slots, err = scanAll(rows, func(sc scanner) (stats.SlotHour, error) {
		var r stats.SlotHour
		var h int64
		err := sc.Scan(&h, &r.Host, &r.Busy, &r.Available, &r.Unreachable)
		r.Hour = fromDB(h)
		return r, err
	}); err != nil {
		return in, fmt.Errorf("store: read the slot_hourly rows to roll up: %w", err)
	}
	if in.Classes, err = slotClassHourly(ctx, q, slotWhere, slotArgs...); err != nil {
		return in, err
	}
	if sp != nil {
		for _, r := range sp.hours {
			if !r.Hour.Before(from) {
				r.Peak = 0
				in.Slots = append(in.Slots, r)
			}
		}
		for _, r := range sp.classes {
			if !r.Hour.Before(from) {
				in.Classes = append(in.Classes, r)
			}
		}
	}
	return in, nil
}

// ledgerProjects maps the ledger rows booked since from to their project.
func ledgerProjects(ctx context.Context, q querier, from int64) (map[int64]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, project FROM token_usage WHERE at >= ?`, from)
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
