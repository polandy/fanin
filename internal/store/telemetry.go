package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// The telemetry tables.
const (
	tableTelemetry     = "telemetry"
	tableTelemetryBeat = "telemetry_beat"
)

// Quiet runs fn in one transaction like Transition but signals no change, so the commit wakes neither the
// scheduler nor an SSE client. It is for telemetry: an event appended inside fn is ErrInvalid (SCENARIOS SQ-17).
func (s *Store) Quiet(ctx context.Context, fn func(ctx context.Context, tx *Tx) error) error {
	return s.inTx(ctx, named("Quiet"), nil, func(tx *sql.Tx) error {
		return fn(ctx, &Tx{tx: tx, now: s.clock.Now(), actor: model.ActorFrom(ctx), cost: s.costTable(), quiet: true, names: s.names})
	})
}

// AddTelemetry writes one telemetry row, stamped with the transaction time when At is zero. It appends no event;
// written through Quiet it wakes nothing (SCENARIOS SQ-17).
func (t *Tx) AddTelemetry(ctx context.Context, row model.Telemetry) error {
	if _, err := model.ParseTelemetryKind(string(row.Kind)); err != nil {
		return fmt.Errorf("%w: telemetry of run %q: %w", ErrInvalid, row.RunID, err)
	}
	if row.Project == "" {
		return fmt.Errorf("%w: telemetry %q of run %q has no project; set Telemetry.Project", ErrInvalid, row.Kind,
			row.RunID)
	}
	if row.At.IsZero() {
		row.At = t.now
	}
	if slices.Contains(model.LivenessKinds, row.Kind) {
		return t.addBeat(ctx, row)
	}
	attrs := []byte("{}")
	if row.Usage != nil {
		var err error
		if attrs, err = json.Marshal(row.Usage); err != nil {
			return fmt.Errorf("store: encode the usage of telemetry %q of task %q: %w", row.Kind, row.TaskID, err)
		}
	}
	_, err := t.tx.ExecContext(ctx, `INSERT INTO telemetry (at, project, task_id, run_id, kind, attrs)
		VALUES (?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?)`, toDB(row.At), row.Project, string(row.TaskID),
		string(row.RunID), string(row.Kind), string(attrs))
	if err != nil {
		return fmt.Errorf("store: write telemetry %q of task %q: %w", row.Kind, row.TaskID, err)
	}
	return nil
}

// addBeat counts a liveness beat into its run's row of the beat's UTC day (SCENARIOS SQ-17).
func (t *Tx) addBeat(ctx context.Context, row model.Telemetry) error {
	_, err := t.tx.ExecContext(ctx, `INSERT INTO telemetry_beat (run_id, kind, day, project, task_id, last_at, beats)
		VALUES (?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (run_id, kind, day) DO UPDATE SET last_at = MAX(last_at, excluded.last_at), beats = beats + 1`,
		string(row.RunID), string(row.Kind), row.At.UTC().Format(time.DateOnly), row.Project, string(row.TaskID),
		toDB(row.At))
	if err != nil {
		return fmt.Errorf("store: count the %q beat of run %q: %w", row.Kind, row.RunID, err)
	}
	return nil
}

// TaskBeats returns the beat rows of task by run, kind and day.
func (s *Store) TaskBeats(ctx context.Context, task model.TaskID) ([]model.Beat, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, kind, day, project, task_id, last_at, beats FROM telemetry_beat
		WHERE task_id = ? ORDER BY run_id, kind, day`, string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read the beats of task %q: %w", task, err)
	}
	return scanAll(rows, func(sc scanner) (model.Beat, error) {
		var (
			b         model.Beat
			kind, run string
			task      string
			last      int64
		)
		if err := sc.Scan(&run, &kind, &b.Day, &b.Project, &task, &last, &b.Beats); err != nil {
			return model.Beat{}, err
		}
		var err error
		if b.Kind, err = model.ParseTelemetryKind(kind); err != nil {
			return model.Beat{}, corrupt("telemetry_beat", run, err)
		}
		b.RunID, b.TaskID, b.LastAt = model.RunID(run), model.TaskID(task), fromDB(last)
		return b, nil
	})
}

// TaskTelemetry returns the token_usage telemetry rows of task in write order; liveness beats are TaskBeats.
func (s *Store) TaskTelemetry(ctx context.Context, task model.TaskID) ([]model.Telemetry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, at, project, COALESCE(task_id, ''), COALESCE(run_id, ''), kind,
		attrs FROM telemetry WHERE task_id = ? ORDER BY id`, string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read the telemetry of task %q: %w", task, err)
	}
	return scanAll(rows, scanTelemetry)
}

func scanTelemetry(sc scanner) (model.Telemetry, error) {
	var (
		r                      model.Telemetry
		at                     int64
		task, run, kind, attrs string
	)
	if err := sc.Scan(&r.ID, &at, &r.Project, &task, &run, &kind, &attrs); err != nil {
		return model.Telemetry{}, err
	}
	var err error
	if r.Kind, err = model.ParseTelemetryKind(kind); err != nil {
		return model.Telemetry{}, corrupt("telemetry", fmt.Sprint(r.ID), err)
	}
	if r.Kind == model.TelemetryTokenUsage {
		r.Usage = &model.TelemetryUsage{}
		if err := json.Unmarshal([]byte(attrs), r.Usage); err != nil {
			return model.Telemetry{}, corrupt("telemetry", fmt.Sprint(r.ID), err)
		}
	}
	r.At, r.TaskID, r.RunID = fromDB(at), model.TaskID(task), model.RunID(run)
	return r, nil
}

// LastSeen returns the newest liveness beat of run among kinds, model.LivenessKinds when none are named; ok is
// false when run has none (SCENARIOS OB-16).
func (s *Store) LastSeen(ctx context.Context, run model.RunID, kinds ...model.TelemetryKind) (at time.Time, ok bool,
	err error) {
	if len(kinds) == 0 {
		kinds = model.LivenessKinds
	}
	args := []any{string(run)}
	for _, k := range kinds {
		args = append(args, string(k))
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(kinds)), ", ")
	var n sql.NullInt64
	err = s.db.QueryRowContext(ctx, `SELECT MAX(last_at) FROM telemetry_beat WHERE run_id = ? AND kind IN (`+marks+`)`,
		args...).Scan(&n)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("store: read the last heartbeat of run %q: %w", run, err)
	}
	if !n.Valid {
		return time.Time{}, false, nil
	}
	return fromDB(n.Int64), true, nil
}

// rollupBeatSQL adds each beat row whose last beat is older than the bound to its day's sum.
const rollupBeatSQL = `INSERT INTO telemetry_daily (day, kind, project, run_id, count)
	SELECT day, kind, project, run_id, SUM(beats) FROM telemetry_beat WHERE last_at < ? GROUP BY 1, 2, 3, 4
	ON CONFLICT (day, kind, project, run_id, model) DO UPDATE SET count = count + excluded.count`

// rollupSQL adds each token_usage row older than the bound to its day's sum per model.
const rollupSQL = `INSERT INTO telemetry_daily (day, kind, project, run_id, model, count, input_tokens,
	cache_creation_tokens, cache_read_tokens, output_tokens, missing)
	SELECT date(at / 1000000000, 'unixepoch'), kind, project,
		CASE WHEN kind = '` + string(model.TelemetryTokenUsage) + `' THEN '' ELSE COALESCE(run_id, '') END,
		CASE WHEN kind = '` + string(model.TelemetryTokenUsage) + `' THEN COALESCE(attrs ->> '$.model', '') ELSE '' END,
		COUNT(*), SUM(COALESCE(attrs ->> '$.input', 0)), SUM(COALESCE(attrs ->> '$.cache_creation', 0)),
		SUM(COALESCE(attrs ->> '$.cache_read', 0)), SUM(COALESCE(attrs ->> '$.output', 0)),
		SUM(COALESCE(attrs ->> '$.missing', 0))
	FROM telemetry WHERE at < ? GROUP BY 1, 2, 3, 4, 5
	ON CONFLICT (day, kind, project, run_id, model) DO UPDATE SET count = count + excluded.count,
		input_tokens = input_tokens + excluded.input_tokens,
		cache_creation_tokens = cache_creation_tokens + excluded.cache_creation_tokens,
		cache_read_tokens = cache_read_tokens + excluded.cache_read_tokens,
		output_tokens = output_tokens + excluded.output_tokens, missing = missing + excluded.missing`

// PruneTelemetry rolls every telemetry row and beat row older than before into telemetry_daily and deletes it, in one
// transaction that signals no change, and returns how many rows went. Events are never touched (SCENARIOS SQ-18).
func (s *Store) PruneTelemetry(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := s.inTx(ctx, named("PruneTelemetry"), nil, func(tx *sql.Tx) error {
		for _, q := range []string{rollupSQL, rollupBeatSQL} {
			if _, err := tx.ExecContext(ctx, q, toDB(before)); err != nil {
				return fmt.Errorf("store: roll telemetry before %s into daily sums: %w", before.Format(time.RFC3339), err)
			}
		}
		for _, table := range []struct{ name, col string }{{tableTelemetry, "at"}, {tableTelemetryBeat, "last_at"}} {
			res, err := tx.ExecContext(ctx, `DELETE FROM `+table.name+` WHERE `+table.col+` < ?`, toDB(before))
			if err != nil {
				return fmt.Errorf("store: delete %s before %s: %w", table.name, before.Format(time.RFC3339), err)
			}
			k, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("store: count the deleted %s: %w", table.name, err)
			}
			n += k
		}
		return nil
	})
	return n, err
}

// TelemetryDaily returns every daily sum by day, kind, project, run and model.
func (s *Store) TelemetryDaily(ctx context.Context) ([]model.TelemetryDaily, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT day, kind, project, run_id, model, count, input_tokens,
		cache_creation_tokens, cache_read_tokens, output_tokens, missing FROM telemetry_daily
		ORDER BY day, kind, project, run_id, model`)
	if err != nil {
		return nil, fmt.Errorf("store: read the daily telemetry sums: %w", err)
	}
	return scanAll(rows, func(sc scanner) (model.TelemetryDaily, error) {
		var d model.TelemetryDaily
		var kind, run string
		if err := sc.Scan(&d.Day, &kind, &d.Project, &run, &d.Model, &d.Count, &d.Input, &d.CacheCreation,
			&d.CacheRead, &d.Output, &d.Missing); err != nil {
			return model.TelemetryDaily{}, err
		}
		var err error
		if d.Kind, err = model.ParseTelemetryKind(kind); err != nil {
			return model.TelemetryDaily{}, corrupt("telemetry_daily", d.Day, err)
		}
		d.RunID = model.RunID(run)
		return d, nil
	})
}
