package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// costTable is the alias and price table now; empty without WithCost.
func (s *Store) costTable() model.CostTable {
	if s.cost == nil {
		return model.CostTable{}
	}
	return s.cost()
}

// CostBackfill counts what BackfillCost changed.
type CostBackfill struct {
	// Renamed counts rows whose model name was normalised, merged ones included.
	Renamed int
	// Priced counts rows that got a usd_eq.
	Priced int
}

// ledgerRow is a token_usage row as the backfill reads it.
type ledgerRow struct {
	id         int64
	model      string
	phase      model.Phase
	runID      string
	label      string
	subagent   bool
	at         time.Time
	count      model.TokenCount
	modelCalls int64
	lateCalls  int64
	missing    int
	usd        sql.NullFloat64
}

const ledgerRowSQL = `SELECT id, model, phase, run_id, label, subagent, at, input_tokens, cache_creation_tokens,
	cache_read_tokens, output_tokens, model_calls, late_calls, missing, usd_eq FROM token_usage`

func scanLedgerRow(sc scanner) (ledgerRow, error) {
	var r ledgerRow
	var phase string
	var at int64
	err := sc.Scan(&r.id, &r.model, &phase, &r.runID, &r.label, &r.subagent, &at, &r.count.Input, &r.count.CacheCreation,
		&r.count.CacheRead, &r.count.Output, &r.modelCalls, &r.lateCalls, &r.missing, &r.usd)
	r.phase, r.at = model.Phase(phase), fromDB(at)
	return r, err
}

// BackfillCost brings the ledger up to the cost table in one transaction (SCENARIOS OB-14): each row's model gets
// its normalised name, worker rows that then share a key merge into one, and a row without usd_eq is priced at the
// day it was last booked. A second run changes nothing; a row without a price stays NULL until one is configured.
func (s *Store) BackfillCost(ctx context.Context) (CostBackfill, error) {
	tab := s.costTable()
	var res CostBackfill
	err := s.inTx(ctx, named("BackfillCost"), nil, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, ledgerRowSQL+` ORDER BY id`)
		if err != nil {
			return fmt.Errorf("store: read the token ledger: %w", err)
		}
		all, err := scanAll(rows, scanLedgerRow)
		if err != nil {
			return fmt.Errorf("store: read the token ledger: %w", err)
		}
		for _, r := range all {
			if name := tab.Normalize(r.model); name != r.model {
				if err := renameRow(ctx, tx, tab, r, name, &res); err != nil {
					return err
				}
			}
		}
		return priceRows(ctx, tx, tab, &res)
	})
	return res, err
}

// renameRow gives r the normalised model name, or merges it into the worker row that holds that key already.
func renameRow(ctx context.Context, tx *sql.Tx, tab model.CostTable, r ledgerRow, name string, res *CostBackfill) error {
	res.Renamed++
	merged, err := mergeRow(ctx, tx, tab, r, name, res)
	if err != nil || merged {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE token_usage SET model = ? WHERE id = ?`, name, r.id); err != nil {
		return fmt.Errorf("store: rename model %q of ledger row %d to %q: %w", r.model, r.id, name, err)
	}
	return nil
}

// priceRows prices every row without usd_eq that has a price.
func priceRows(ctx context.Context, tx *sql.Tx, tab model.CostTable, res *CostBackfill) error {
	rows, err := tx.QueryContext(ctx, ledgerRowSQL+` WHERE usd_eq IS NULL ORDER BY id`)
	if err != nil {
		return fmt.Errorf("store: read the unpriced token ledger: %w", err)
	}
	unpriced, err := scanAll(rows, scanLedgerRow)
	if err != nil {
		return fmt.Errorf("store: read the unpriced token ledger: %w", err)
	}
	for _, r := range unpriced {
		usd := priced(tab, r.model, r)
		if !usd.Valid {
			continue
		}
		res.Priced++
		if _, err := tx.ExecContext(ctx, `UPDATE token_usage SET usd_eq = ? WHERE id = ?`, usd.Float64, r.id); err != nil {
			return fmt.Errorf("store: price ledger row %d: %w", r.id, err)
		}
	}
	return nil
}

// priced is r's usd_eq, or the price of its tokens at the day it was last booked when it has none.
func priced(tab model.CostTable, name string, r ledgerRow) sql.NullFloat64 {
	if r.usd.Valid {
		return r.usd
	}
	usd, ok := tab.USD(name, r.at, r.count)
	return sql.NullFloat64{Float64: usd, Valid: ok}
}

// mergeRow adds a worker row into the row that already holds its normalised key and deletes it; false when no
// such row exists. Each side is priced at its own day first, so the merged usd_eq is the sum of both.
func mergeRow(ctx context.Context, tx *sql.Tx, tab model.CostTable, r ledgerRow, name string, res *CostBackfill) (bool, error) {
	if !isWorkerPhase(r.phase) {
		return false, nil
	}
	row := tx.QueryRowContext(ctx, ledgerRowSQL+` WHERE run_id = ? AND phase = ? AND label = ? AND model = ? AND
		subagent = ?`, r.runID, string(r.phase), r.label, name, r.subagent)
	target, err := scanLedgerRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: find the ledger row %q of run %q to merge into: %w", name, r.runID, err)
	}
	a, b := priced(tab, name, r), priced(tab, name, target)
	for _, p := range []struct {
		before, after sql.NullFloat64
	}{{r.usd, a}, {target.usd, b}} {
		if !p.before.Valid && p.after.Valid {
			res.Priced++
		}
	}
	sum := target.count.Add(r.count)
	usd := sql.NullFloat64{Float64: a.Float64 + b.Float64, Valid: a.Valid && b.Valid}
	if _, err := tx.ExecContext(ctx, `UPDATE token_usage SET input_tokens = ?, cache_creation_tokens = ?,
		cache_read_tokens = ?, output_tokens = ?, model_calls = ?, late_calls = ?, missing = ?, at = ?, usd_eq = ?
		WHERE id = ?`, sum.Input, sum.CacheCreation, sum.CacheRead, sum.Output, target.modelCalls+r.modelCalls,
		target.lateCalls+r.lateCalls, target.missing+r.missing, max(toDB(target.at), toDB(r.at)), usd, target.id); err != nil {
		return false, fmt.Errorf("store: merge ledger row %d into %d: %w", r.id, target.id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM token_usage WHERE id = ?`, r.id); err != nil {
		return false, fmt.Errorf("store: delete merged ledger row %d: %w", r.id, err)
	}
	return true, nil
}
