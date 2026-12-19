package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// workerPhaseSQL lists the phases whose rows grow in place; it matches the token_usage_worker index.
const workerPhaseSQL = `('` + string(model.PhaseImplementation) + `', '` + string(model.PhaseFix) + `', '` +
	string(model.PhaseNudge) + `')`

func isWorkerPhase(p model.Phase) bool {
	return p == model.PhaseImplementation || p == model.PhaseFix || p == model.PhaseNudge
}

// AddTokenUsage books one ledger entry. A headless call (pick, plan, review) also writes a token_usage telemetry row
// with its counts, never an event (SCENARIOS SQ-17); a worker's phase rows grow in place and write none, as
// SetRunBudget already does. An empty Shape or Model is the task's.
func (t *Tx) AddTokenUsage(ctx context.Context, u model.TokenUsage) error {
	if u.Project == "" || u.Phase == "" || u.Label == "" {
		return fmt.Errorf("%w: token usage of task %q has project %q, phase %q, label %q; set all three", ErrInvalid,
			u.TaskID, u.Project, u.Phase, u.Label)
	}
	if u.TaskID != "" && (u.Shape == "" || u.Model == "") {
		task, err := readTask(ctx, t.tx, u.TaskID)
		if err != nil {
			return err
		}
		if u.Shape == "" {
			u.Shape = task.Shape
		}
		if u.Model == "" {
			u.Model = task.Model()
		}
	}
	u.Model = t.cost.Normalize(u.Model)
	if err := t.writeUsage(ctx, u); err != nil {
		return err
	}
	if isWorkerPhase(u.Phase) {
		return nil
	}
	return t.AddTelemetry(ctx, model.Telemetry{Project: u.Project, TaskID: u.TaskID, RunID: u.RunID,
		Kind: model.TelemetryTokenUsage, Usage: &model.TelemetryUsage{Label: u.Label, Model: u.Model, Input: u.Input,
			CacheCreation: u.CacheCreation, CacheRead: u.CacheRead, Output: u.Output, Missing: int64(u.Missing)}})
}

func (t *Tx) writeUsage(ctx context.Context, u model.TokenUsage) error {
	tab := t.cost
	u.Model = tab.Normalize(u.Model)
	var usd sql.NullFloat64
	usd.Float64, usd.Valid = tab.USD(u.Model, t.now, u.TokenCount)
	query := `INSERT INTO token_usage (project, task_id, run_id, shape, model, phase, label, input_tokens,
		cache_creation_tokens, cache_read_tokens, output_tokens, missing, model_calls, late_calls, subagent, at, usd_eq)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	if isWorkerPhase(u.Phase) {
		query += ` ON CONFLICT (run_id, phase, label, model, subagent) WHERE phase IN ` + workerPhaseSQL + ` DO UPDATE SET
			model_calls = model_calls + excluded.model_calls, late_calls = late_calls + excluded.late_calls,
			input_tokens = input_tokens + excluded.input_tokens,
			cache_creation_tokens = cache_creation_tokens + excluded.cache_creation_tokens,
			cache_read_tokens = cache_read_tokens + excluded.cache_read_tokens,
			output_tokens = output_tokens + excluded.output_tokens,
			missing = missing + excluded.missing, at = excluded.at,
			usd_eq = CASE WHEN usd_eq IS NULL OR excluded.usd_eq IS NULL THEN NULL ELSE usd_eq + excluded.usd_eq END`
	}
	_, err := t.tx.ExecContext(ctx, query, u.Project, string(u.TaskID), string(u.RunID), string(u.Shape), u.Model,
		string(u.Phase), u.Label, u.Input, u.CacheCreation, u.CacheRead, u.Output, u.Missing, u.ModelCalls, u.LateCalls,
		u.Subagent, toDB(t.now), usd)
	if err != nil {
		return fmt.Errorf("store: book %s tokens of task %q: %w", u.Phase, u.TaskID, err)
	}
	return nil
}

type runPhase struct {
	phase model.Phase
	label string
	read  bool
}

// currentPhase is the phase run id is in: the implementation until its first nudge.
func (t *Tx) currentPhase(ctx context.Context, id model.RunID) (runPhase, error) {
	var p runPhase
	var phase string
	err := t.tx.QueryRowContext(ctx, `SELECT phase, label, read FROM run_phase WHERE run_id = ?`, string(id)).
		Scan(&phase, &p.label, &p.read)
	if errors.Is(err, sql.ErrNoRows) {
		return runPhase{phase: model.PhaseImplementation, label: string(model.PhaseImplementation)}, nil
	}
	if err != nil {
		return runPhase{}, fmt.Errorf("store: read the phase of run %q: %w", id, err)
	}
	p.phase = model.Phase(phase)
	return p, nil
}

func (t *Tx) setPhase(ctx context.Context, id model.RunID, p runPhase) error {
	_, err := t.tx.ExecContext(ctx, `INSERT INTO run_phase (run_id, phase, label, read) VALUES (?, ?, ?, ?)
		ON CONFLICT (run_id) DO UPDATE SET phase = excluded.phase, label = excluded.label, read = excluded.read`,
		string(id), string(p.phase), p.label, p.read)
	if err != nil {
		return fmt.Errorf("store: set the phase of run %q: %w", id, err)
	}
	return nil
}

// BeginPhase moves the run into a new phase, called as a nudge goes out. A phase left without a single usage
// reading is booked as one missing reading, never as zero tokens.
func (t *Tx) BeginPhase(ctx context.Context, id model.RunID, phase model.Phase, label string) error {
	run, project, err := t.runWithProject(ctx, id)
	if err != nil {
		return err
	}
	cur, err := t.currentPhase(ctx, id)
	if err != nil {
		return err
	}
	if !cur.read {
		err := t.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: run.TaskID, RunID: id, Phase: cur.phase,
			Label: cur.label, Missing: 1})
		if err != nil {
			return err
		}
	}
	return t.setPhase(ctx, id, runPhase{phase: phase, label: label})
}

// AddWorkerTokens books the tokens a usage update added to the run's budget on the run's current phase. A status
// line reports no cache split, so they are uncached input and output.
func (t *Tx) AddWorkerTokens(ctx context.Context, id model.RunID, input, output int64) error {
	run, project, err := t.runWithProject(ctx, id)
	if err != nil {
		return err
	}
	cur, err := t.currentPhase(ctx, id)
	if err != nil {
		return err
	}
	err = t.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: run.TaskID, RunID: id, Phase: cur.phase,
		Label: cur.label, TokenCount: model.TokenCount{Input: input, Output: output}})
	if err != nil {
		return err
	}
	cur.read = true
	return t.setPhase(ctx, id, cur)
}

// TokenTotals sums the ledger per project, task shape, model and phase from token_usage_daily, which the ledger's
// triggers keep exact (SCENARIOS SQ-45), so the cost does not grow with the number of usage rows.
func (s *Store) TokenTotals(ctx context.Context) ([]model.TokenTotal, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project, shape, model, phase, SUM(calls), SUM(missing),
		SUM(model_calls), SUM(late_calls), SUM(subagent_tokens), SUM(input_tokens), SUM(cache_creation_tokens),
		SUM(cache_read_tokens), SUM(output_tokens), CASE WHEN SUM(usd_unpriced) = 0 THEN SUM(usd_eq) END
		FROM token_usage_daily GROUP BY project, shape, model, phase HAVING SUM(calls) > 0
		ORDER BY project, shape, model, phase`)
	if err != nil {
		return nil, fmt.Errorf("store: sum the token ledger rollup: %w", err)
	}
	return scanAll(rows, func(sc scanner) (model.TokenTotal, error) {
		var g model.TokenTotal
		var shape, phase string
		err := sc.Scan(append([]any{&g.Project, &shape, &g.Model, &phase}, totalsDest(&g)...)...)
		g.Shape, g.Phase = model.Shape(shape), model.Phase(phase)
		return g, err
	})
}

// totalsSQL sums a group of ledger rows in the order totalsDest scans them.
const totalsSQL = `COUNT(*), SUM(missing), SUM(model_calls), SUM(late_calls),
	SUM(CASE WHEN subagent THEN input_tokens + cache_creation_tokens + cache_read_tokens + output_tokens ELSE 0 END),
	SUM(input_tokens), SUM(cache_creation_tokens), SUM(cache_read_tokens), SUM(output_tokens),
	CASE WHEN COUNT(usd_eq) = COUNT(*) THEN SUM(usd_eq) END`

func totalsDest(g *model.TokenTotal) []any {
	return []any{&g.Calls, &g.Missing, &g.ModelCalls, &g.LateCalls, &g.Subagent, &g.Input, &g.CacheCreation,
		&g.CacheRead, &g.Output, &g.USDEq}
}
