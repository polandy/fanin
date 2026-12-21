package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// statsArbiterSQL reads the arbiter questions and their answers; the type IN term lets it search events_type
// (SCENARIOS SF-43). Arguments: asked, answered, from, to, asked, model.AttrTrue, answered.
const statsArbiterSQL = `SELECT e.task_id, ` + projectName + `, ` + typeName + `,
	CASE WHEN json_valid(e.attrs) THEN json_extract(e.attrs, '$.arbiter_agreed') END, e.at
	FROM events e WHERE e.type_id IN (SELECT id FROM event_types WHERE name IN (?, ?)) AND e.at > ? AND e.at <= ?
	AND CASE WHEN json_valid(e.attrs) THEN (e.type_id = ` + typeID + ` AND json_extract(e.attrs, '$.arbiter') = ?
		OR e.type_id = ` + typeID + ` AND json_extract(e.attrs, '$.arbiter_agreed') IS NOT NULL) ELSE 0 END ORDER BY e.seq`

// statsDataUncached reads the window (from, to] from the tables (SCENARIOS SF-18): task facts by finish, ledger rows
// by booking, PR check runs by finish and the host and class slot hours that overlap it.
func (s *Store) statsDataUncached(ctx context.Context, from, to time.Time) (model.Data, error) {
	return s.statsDataBetween(ctx, toDB(from), toDB(to), toDB(from.Truncate(time.Hour)), s.ledgerCut())
}

// ledgerCut is the hour before which the stats read the token rollup instead of the ledger rows (SCENARIOS SF-54).
func (s *Store) ledgerCut() int64 {
	return toDB(s.clock.Now().Add(-model.RawLedgerSpan).Truncate(time.Hour))
}

// statsDataBetween reads the rows at lo < at <= hi and the slot hours at hourLo <= hour < hi; ledger rows before
// cut come from the token rollup, one row per bucket at its start.
func (s *Store) statsDataBetween(ctx context.Context, lo, hi, hourLo, cut int64) (model.Data, error) {
	var d model.Data
	rows, err := s.db.QueryContext(ctx, taskFactsSQL+` WHERE finished_at > ? AND finished_at <= ? ORDER BY task_id`,
		lo, hi)
	if err != nil {
		return model.Data{}, fmt.Errorf("store: read the task facts: %w", err)
	}
	if d.Tasks, err = scanAll(rows, scanTaskFacts); err != nil {
		return model.Data{}, fmt.Errorf("store: read the task facts: %w", err)
	}
	if d.Tokens, err = s.statsTokens(ctx, lo, hi, cut); err != nil {
		return model.Data{}, err
	}
	if d.DataFrom, err = s.ledgerFirstDay(ctx); err != nil {
		return model.Data{}, err
	}
	if d.CI, err = s.ciRowsBetween(ctx, lo, hi); err != nil {
		return model.Data{}, err
	}
	if d.Interventions, err = s.interventionsBetween(ctx, "", lo, hi); err != nil {
		return model.Data{}, err
	}
	asked, answered := string(model.EventQuestionAsked), string(model.EventQuestionAnswered)
	rows, err = s.db.QueryContext(ctx, statsArbiterSQL, asked, answered, lo, hi, asked, model.AttrTrue, answered)
	if err != nil {
		return model.Data{}, fmt.Errorf("store: read the arbiter questions: %w", err)
	}
	if d.Arbiter, err = scanAll(rows, scanArbiterRow); err != nil {
		return model.Data{}, fmt.Errorf("store: read the arbiter questions: %w", err)
	}
	if d.RedCauses, err = s.redCausesBetween(ctx, "", lo, hi); err != nil {
		return model.Data{}, err
	}
	if d.Escalations, err = s.escalationsBetween(ctx, lo, hi); err != nil {
		return model.Data{}, err
	}
	if d.Slots, err = slotHourly(ctx, s.db, hourLo, hi); err != nil {
		return model.Data{}, err
	}
	if d.Classes, err = slotClassHourly(ctx, s.db, `hour >= ? AND hour < ?`, hourLo, hi); err != nil {
		return model.Data{}, err
	}
	return d, nil
}

// statsTokens reads the ledger rows at lo < at <= hi: the rolled-up buckets that start in (lo, cut) from
// stats_daily before the compaction mark and stats_hourly after it, then the rows at or after cut.
func (s *Store) statsTokens(ctx context.Context, lo, hi, cut int64) ([]model.TokenRow, error) {
	var out []model.TokenRow
	if lo < cut {
		rows, err := s.db.QueryContext(ctx, `SELECT day, project, metric, dimension, sum, count FROM stats_daily
			WHERE metric IN (?, ?, ?) AND day > ? AND day < ? AND day <= ? AND day < (SELECT compacted_to FROM stats_state WHERE id = 1)
			UNION ALL SELECT hour, project, metric, dimension, sum, count FROM stats_hourly
			WHERE metric IN (?, ?, ?) AND hour > ? AND hour < ? AND hour <= ? ORDER BY 1, 2, 3, 4`,
			model.MetricTokensKind, model.MetricTokensUnpriced, model.MetricUSDEq, lo, cut, hi,
			model.MetricTokensKind, model.MetricTokensUnpriced, model.MetricUSDEq, lo, cut, hi)
		if err != nil {
			return nil, fmt.Errorf("store: read the token rollup: %w", err)
		}
		rolled, err := scanAll(rows, scanRollupRow)
		if err != nil {
			return nil, fmt.Errorf("store: read the token rollup: %w", err)
		}
		out = model.RolledTokens(rolled)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT task_id, project, model, run_id, at, input_tokens,
		cache_creation_tokens, cache_read_tokens, output_tokens, usd_eq FROM token_usage
		WHERE at > ? AND at >= ? AND at <= ? ORDER BY id`, lo, cut, hi)
	if err != nil {
		return nil, fmt.Errorf("store: read the token ledger: %w", err)
	}
	raw, err := scanAll(rows, scanTokenRow)
	if err != nil {
		return nil, fmt.Errorf("store: read the token ledger: %w", err)
	}
	return append(out, raw...), nil
}

// ledgerFirstDay is the start of the first UTC day of the token ledger, read from its daily rollup; zero when empty.
func (s *Store) ledgerFirstDay(ctx context.Context) (time.Time, error) {
	var day sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT MIN(day) FROM token_usage_daily`).Scan(&day); err != nil {
		return time.Time{}, fmt.Errorf("store: read the first ledger day: %w", err)
	}
	if !day.Valid {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.DateOnly, day.String)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: read the first ledger day %q: %w", day.String, err)
	}
	return t, nil
}

func scanRollupRow(sc scanner) (model.RollupRow, error) {
	var r model.RollupRow
	var start int64
	err := sc.Scan(&start, &r.Project, &r.Metric, &r.Dimension, &r.Sum, &r.Count)
	r.Start = fromDB(start)
	return r, err
}

func scanTokenRow(sc scanner) (model.TokenRow, error) {
	var (
		r     model.TokenRow
		id    string
		at    int64
		usdEq sql.NullFloat64
	)
	if err := sc.Scan(&id, &r.Project, &r.Model, &r.RunID, &at, &r.Count.Input, &r.Count.CacheCreation,
		&r.Count.CacheRead, &r.Count.Output, &usdEq); err != nil {
		return model.TokenRow{}, err
	}
	r.TaskID, r.At, r.Billable, r.USD = model.TaskID(id), fromDB(at), r.Count.Billable(), usdFromDB(usdEq)
	return r, nil
}

// ciRowsBetween reads the PR check runs at lo < at <= hi: each daily count before the detail window as that many
// runs without a task at the day's start, oldest first, then the single runs by finish.
func (s *Store) ciRowsBetween(ctx context.Context, lo, hi int64) ([]model.CIRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project, day, conclusion, SUM(runs) FROM ci_daily
		WHERE day > ? AND day <= ? GROUP BY 1, 2, 3 ORDER BY 2, 1, 3`, lo, hi)
	if err != nil {
		return nil, fmt.Errorf("store: read the daily CI counts: %w", err)
	}
	days, err := scanAll(rows, func(sc scanner) (model.CIDay, error) {
		var d model.CIDay
		var day int64
		var concl int
		if err := sc.Scan(&d.Project, &day, &concl, &d.Runs); err != nil {
			return d, err
		}
		d.Day = fromDB(day)
		d.Conclusion, err = model.CIConclusionOf(concl)
		return d, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the daily CI counts: %w", err)
	}
	var out []model.CIRow
	for _, d := range days {
		for range d.Runs {
			out = append(out, model.CIRow{Project: d.Project, At: d.Day, Red: d.Conclusion == model.CIConclusionFailure})
		}
	}
	rows, err = s.db.QueryContext(ctx, `SELECT h.task_id, h.project, r.finished_at, r.conclusion FROM ci_runs r
		JOIN ci_heads h ON h.id = r.head_id WHERE h.branch = ? AND r.finished_at > ? AND r.finished_at <= ?
		ORDER BY r.finished_at, h.id, r.check_id`, string(model.CIBranchPR), lo, hi)
	if err != nil {
		return nil, fmt.Errorf("store: read the CI runs: %w", err)
	}
	runs, err := scanAll(rows, scanCIRow)
	if err != nil {
		return nil, fmt.Errorf("store: read the CI runs: %w", err)
	}
	return append(out, runs...), nil
}

func scanCIRow(sc scanner) (model.CIRow, error) {
	var (
		r     model.CIRow
		id    string
		at    int64
		concl int
	)
	if err := sc.Scan(&id, &r.Project, &at, &concl); err != nil {
		return model.CIRow{}, err
	}
	c, err := model.CIConclusionOf(concl)
	if err != nil {
		return model.CIRow{}, err
	}
	r.TaskID, r.At, r.Red = model.TaskID(id), fromDB(at), c == model.CIConclusionFailure
	return r, nil
}

// StatsWatermark reports how far the derived stats tables reach against the event log.
func (s *Store) StatsWatermark(ctx context.Context) (model.Watermark, error) {
	var (
		w                  model.Watermark
		compacted, horizon int64
	)
	err := s.db.QueryRowContext(ctx, `SELECT last_seq, facts_version, compacted_to, slot_horizon,
		(SELECT COALESCE(MAX(seq), 0) FROM events) FROM stats_state WHERE id = 1`).
		Scan(&w.LastSeq, &w.FactsVersion, &compacted, &horizon, &w.EventSeq)
	if err != nil {
		return model.Watermark{}, fmt.Errorf("store: read the stats watermark: %w", err)
	}
	w.CompactedTo, w.SlotHorizon = fromDB(compacted), fromDB(horizon)
	return w, nil
}

// Interventions returns the owner_intervened events of project (every project when empty) in (from, to], oldest
// first (SCENARIOS OA-52, LR-10).
func (s *Store) Interventions(ctx context.Context, project string, from, to time.Time) ([]model.InterventionRow, error) {
	return s.interventionsBetween(ctx, project, toDB(from), toDB(to))
}

// interventionsBetween reads the owner_intervened events of project ("" for all) at lo < at <= hi.
func (s *Store) interventionsBetween(ctx context.Context, project string, lo, hi int64) ([]model.InterventionRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.task_id, `+projectName+`,
		COALESCE(CASE WHEN json_valid(e.attrs) THEN json_extract(e.attrs, '$.kind') END, ''), e.at FROM events e
		WHERE e.type_id = `+typeID+` AND e.at > ? AND e.at <= ? AND (? = '' OR e.project_id = `+projectID+`)
		ORDER BY e.seq`,
		string(model.EventOwnerIntervened), lo, hi, project, project)
	if err != nil {
		return nil, fmt.Errorf("store: read the owner interventions: %w", err)
	}
	out, err := scanAll(rows, scanInterventionRow)
	if err != nil {
		return nil, fmt.Errorf("store: read the owner interventions: %w", err)
	}
	return out, nil
}

// escalationsBetween reads the model_escalated events at lo < at <= hi with the level each reached (SCENARIOS MC-12).
func (s *Store) escalationsBetween(ctx context.Context, lo, hi int64) ([]model.EscalationRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.task_id, `+projectName+`,
		COALESCE(CASE WHEN json_valid(e.attrs) THEN json_extract(e.attrs, '$.`+model.AttrModelLevel+`') END, ''), e.at
		FROM events e WHERE e.type_id = `+typeID+` AND e.at > ? AND e.at <= ? ORDER BY e.seq`,
		string(model.EventModelEscalated), lo, hi)
	if err != nil {
		return nil, fmt.Errorf("store: read the model escalations: %w", err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.EscalationRow, error) {
		var (
			r  model.EscalationRow
			id string
			at int64
		)
		if err := sc.Scan(&id, &r.Project, &r.Level, &at); err != nil {
			return model.EscalationRow{}, err
		}
		r.TaskID, r.At = model.TaskID(id), fromDB(at)
		return r, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the model escalations: %w", err)
	}
	return out, nil
}

func scanInterventionRow(sc scanner) (model.InterventionRow, error) {
	var (
		r  model.InterventionRow
		id string
		at int64
	)
	if err := sc.Scan(&id, &r.Project, &r.Kind, &at); err != nil {
		return model.InterventionRow{}, err
	}
	r.TaskID, r.At = model.TaskID(id), fromDB(at)
	return r, nil
}

func scanArbiterRow(sc scanner) (model.ArbiterRow, error) {
	var (
		r       model.ArbiterRow
		id, typ string
		agreed  sql.NullString
		at      int64
	)
	if err := sc.Scan(&id, &r.Project, &typ, &agreed, &at); err != nil {
		return model.ArbiterRow{}, err
	}
	r.TaskID, r.At, r.Outcome = model.TaskID(id), fromDB(at), model.ArbiterRaised
	if model.EventType(typ) == model.EventQuestionAnswered {
		r.Outcome = model.ArbiterDiffered
		if agreed.String == model.AttrTrue {
			r.Outcome = model.ArbiterAgreed
		}
	}
	return r, nil
}
