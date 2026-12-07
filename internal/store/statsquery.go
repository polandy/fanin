package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
)

// StatsData reads what the stats queries compute over the window (from, to] (SCENARIOS SF-18): task facts by
// finish, ledger rows by booking, PR check runs by finish and the host and class slot hours that overlap it.
func (s *Store) StatsData(ctx context.Context, from, to time.Time) (stats.Data, error) {
	var d stats.Data
	rows, err := s.db.QueryContext(ctx, taskFactsSQL+` WHERE finished_at > ? AND finished_at <= ? ORDER BY task_id`,
		toDB(from), toDB(to))
	if err != nil {
		return stats.Data{}, fmt.Errorf("store: read the task facts: %w", err)
	}
	if d.Tasks, err = scanAll(rows, scanTaskFacts); err != nil {
		return stats.Data{}, fmt.Errorf("store: read the task facts: %w", err)
	}
	rows, err = s.db.QueryContext(ctx, `SELECT task_id, project, model, at, input_tokens, cache_creation_tokens,
		cache_read_tokens, output_tokens, usd_eq FROM token_usage WHERE at > ? AND at <= ? ORDER BY id`, toDB(from), toDB(to))
	if err != nil {
		return stats.Data{}, fmt.Errorf("store: read the token ledger: %w", err)
	}
	if d.Tokens, err = scanAll(rows, scanTokenRow); err != nil {
		return stats.Data{}, fmt.Errorf("store: read the token ledger: %w", err)
	}
	rows, err = s.db.QueryContext(ctx, `SELECT task_id, project, finished_at, conclusion FROM ci_runs
		WHERE branch = ? AND finished_at > ? AND finished_at <= ? ORDER BY id`, string(model.CIBranchPR), toDB(from), toDB(to))
	if err != nil {
		return stats.Data{}, fmt.Errorf("store: read the CI runs: %w", err)
	}
	if d.CI, err = scanAll(rows, scanCIRow); err != nil {
		return stats.Data{}, fmt.Errorf("store: read the CI runs: %w", err)
	}
	rows, err = s.db.QueryContext(ctx, `SELECT task_id, project, COALESCE(CASE WHEN json_valid(attrs) THEN json_extract(attrs, '$.kind') END, ''), at FROM events
		WHERE type = ? AND at > ? AND at <= ? ORDER BY seq`, string(model.EventOwnerIntervened), toDB(from), toDB(to))
	if err != nil {
		return stats.Data{}, fmt.Errorf("store: read the owner interventions: %w", err)
	}
	if d.Interventions, err = scanAll(rows, scanInterventionRow); err != nil {
		return stats.Data{}, fmt.Errorf("store: read the owner interventions: %w", err)
	}
	rows, err = s.db.QueryContext(ctx, `SELECT task_id, project, type, CASE WHEN json_valid(attrs) THEN json_extract(attrs, '$.arbiter_agreed') END, at FROM events
		WHERE CASE WHEN json_valid(attrs) THEN (type = ? AND json_extract(attrs, '$.arbiter') = ?
			OR type = ? AND json_extract(attrs, '$.arbiter_agreed') IS NOT NULL) ELSE 0 END
		AND at > ? AND at <= ? ORDER BY seq`, string(model.EventQuestionAsked), model.AttrTrue,
		string(model.EventQuestionAnswered), toDB(from), toDB(to))
	if err != nil {
		return stats.Data{}, fmt.Errorf("store: read the arbiter questions: %w", err)
	}
	if d.Arbiter, err = scanAll(rows, scanArbiterRow); err != nil {
		return stats.Data{}, fmt.Errorf("store: read the arbiter questions: %w", err)
	}
	if d.Slots, err = s.SlotHourly(ctx, from, to); err != nil {
		return stats.Data{}, err
	}
	if d.Classes, err = s.SlotClassHourly(ctx, from, to); err != nil {
		return stats.Data{}, err
	}
	return d, nil
}

func scanTokenRow(sc scanner) (stats.TokenRow, error) {
	var (
		r     stats.TokenRow
		id    string
		at    int64
		count model.TokenCount
		usdEq sql.NullFloat64
	)
	if err := sc.Scan(&id, &r.Project, &r.Model, &at, &count.Input, &count.CacheCreation, &count.CacheRead,
		&count.Output, &usdEq); err != nil {
		return stats.TokenRow{}, err
	}
	r.TaskID, r.At, r.Billable, r.USD = model.TaskID(id), fromDB(at), count.Billable(), usdFromDB(usdEq)
	return r, nil
}

func scanCIRow(sc scanner) (stats.CIRow, error) {
	var (
		r              stats.CIRow
		id, conclusion string
		at             int64
	)
	if err := sc.Scan(&id, &r.Project, &at, &conclusion); err != nil {
		return stats.CIRow{}, err
	}
	r.TaskID, r.At, r.Red = model.TaskID(id), fromDB(at), model.CIConclusion(conclusion) == model.CIConclusionFailure
	return r, nil
}

// StatsWatermark reports how far the derived stats tables reach against the event log.
func (s *Store) StatsWatermark(ctx context.Context) (stats.Watermark, error) {
	var (
		w                  stats.Watermark
		compacted, horizon int64
	)
	err := s.db.QueryRowContext(ctx, `SELECT last_seq, facts_version, compacted_to, slot_horizon,
		(SELECT COALESCE(MAX(seq), 0) FROM events) FROM stats_state WHERE id = 1`).
		Scan(&w.LastSeq, &w.FactsVersion, &compacted, &horizon, &w.EventSeq)
	if err != nil {
		return stats.Watermark{}, fmt.Errorf("store: read the stats watermark: %w", err)
	}
	w.CompactedTo, w.SlotHorizon = fromDB(compacted), fromDB(horizon)
	return w, nil
}

func scanInterventionRow(sc scanner) (stats.InterventionRow, error) {
	var (
		r  stats.InterventionRow
		id string
		at int64
	)
	if err := sc.Scan(&id, &r.Project, &r.Kind, &at); err != nil {
		return stats.InterventionRow{}, err
	}
	r.TaskID, r.At = model.TaskID(id), fromDB(at)
	return r, nil
}

func scanArbiterRow(sc scanner) (stats.ArbiterRow, error) {
	var (
		r       stats.ArbiterRow
		id, typ string
		agreed  sql.NullString
		at      int64
	)
	if err := sc.Scan(&id, &r.Project, &typ, &agreed, &at); err != nil {
		return stats.ArbiterRow{}, err
	}
	r.TaskID, r.At, r.Outcome = model.TaskID(id), fromDB(at), stats.ArbiterRaised
	if model.EventType(typ) == model.EventQuestionAnswered {
		r.Outcome = stats.ArbiterDiffered
		if agreed.String == model.AttrTrue {
			r.Outcome = stats.ArbiterAgreed
		}
	}
	return r, nil
}
