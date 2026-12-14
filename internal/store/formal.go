package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// ErrFormalTooLarge is a formal result whose counterexample or state graph is over its cap.
var ErrFormalTooLarge = errors.New("store: formal result too large")

const formalCols = `run_id, area, project, outcome, tool, tool_version, bounds, counterexample, state_graph,
	sync_commit, head_sha, checked_at`

// RecordFormalResult stores r for its run and area, replacing an earlier one, with checked_at now (SCENARIOS FV-12).
func (t *Tx) RecordFormalResult(ctx context.Context, r model.FormalResult) error {
	if n := len(r.Counterexample); n > model.FormalCounterexampleMax {
		return fmt.Errorf("%w: counterexample of run %s area %s is %d bytes, over FormalCounterexampleMax %d; shorten the steps",
			ErrFormalTooLarge, r.RunID, r.Area, n, model.FormalCounterexampleMax)
	}
	if n := len(r.StateGraph); n > model.FormalStateGraphMax {
		return fmt.Errorf("%w: state graph of run %s area %s is %d bytes, over FormalStateGraphMax %d; trim the graph",
			ErrFormalTooLarge, r.RunID, r.Area, n, model.FormalStateGraphMax)
	}
	if !slices.Contains(model.FormalOutcomes, r.Outcome) {
		return fmt.Errorf("store: formal result of run %s area %s: outcome %q is unknown; use one of %v",
			r.RunID, r.Area, r.Outcome, model.FormalOutcomes)
	}
	for name, raw := range map[string]json.RawMessage{"counterexample": r.Counterexample, "state graph": r.StateGraph} {
		if len(raw) > 0 && !json.Valid(raw) {
			return fmt.Errorf("store: formal result of run %s area %s: %s is not valid JSON; write a JSON value", r.RunID, r.Area, name)
		}
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT OR REPLACE INTO formal_results (`+formalCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(r.RunID), r.Area, r.Project, r.Outcome, r.Tool, r.ToolVersion, r.Bounds, string(r.Counterexample),
		string(r.StateGraph), r.SyncCommit, r.HeadSHA, toDB(t.now)); err != nil {
		return fmt.Errorf("store: record formal result of run %s area %s: %w", r.RunID, r.Area, err)
	}
	return nil
}

// FormalResultsByRun reads a run's results by area; none is an empty list.
func (s *Store) FormalResultsByRun(ctx context.Context, run model.RunID) ([]model.FormalResult, error) {
	return s.formalQuery(ctx, `SELECT `+formalCols+` FROM formal_results WHERE run_id = ? ORDER BY area`, string(run))
}

// FormalResultsByProject reads the latest result of each area of project, by area.
func (s *Store) FormalResultsByProject(ctx context.Context, project string) ([]model.FormalResult, error) {
	return s.formalQuery(ctx, `SELECT `+formalCols+` FROM formal_results f WHERE project = ? AND NOT EXISTS (
		SELECT 1 FROM formal_results g WHERE g.project = f.project AND g.area = f.area AND
		(g.checked_at > f.checked_at OR (g.checked_at = f.checked_at AND g.run_id > f.run_id))) ORDER BY area`, project)
}

func (s *Store) formalQuery(ctx context.Context, q string, arg string) (_ []model.FormalResult, rerr error) {
	rows, err := s.db.QueryContext(ctx, q, arg)
	if err != nil {
		return nil, fmt.Errorf("store: read formal results of %s: %w", arg, err)
	}
	defer func() {
		if err := rows.Close(); err != nil && rerr == nil {
			rerr = fmt.Errorf("store: close formal results of %s: %w", arg, err)
		}
	}()
	var out []model.FormalResult
	for rows.Next() {
		var (
			r        model.FormalResult
			run      string
			ce, g    string
			checked  int64
			scanFail error
		)
		if scanFail = rows.Scan(&run, &r.Area, &r.Project, &r.Outcome, &r.Tool, &r.ToolVersion, &r.Bounds, &ce, &g,
			&r.SyncCommit, &r.HeadSHA, &checked); scanFail != nil {
			return nil, fmt.Errorf("store: scan a formal result of %s: %w", arg, scanFail)
		}
		r.RunID, r.CheckedAt = model.RunID(run), fromDB(checked)
		if ce != "" {
			r.Counterexample = json.RawMessage(ce)
		}
		if g != "" {
			r.StateGraph = json.RawMessage(g)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read formal results of %s: %w", arg, err)
	}
	return out, nil
}
