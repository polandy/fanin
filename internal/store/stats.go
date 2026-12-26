package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// StatsResult counts the fact rows an update or rebuild wrote and how long its phases took (SCENARIOS SF-35).
type StatsResult struct {
	Tasks, Runs int
	// Derive is the time on the reader, Wait the wait for the write connection, Write the write transaction.
	Derive, Wait, Write time.Duration
}

// StatsState is the watermark: the last event the facts include and the version they were derived with.
func (s *Store) StatsState(ctx context.Context) (lastSeq int64, version int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT last_seq, facts_version FROM stats_state WHERE id = 1`).Scan(&lastSeq, &version)
	if err != nil {
		return 0, 0, fmt.Errorf("store: read the stats watermark: %w", err)
	}
	return lastSeq, version, nil
}

// UpdateStats re-derives the facts of every task with an event after the watermark and moves the watermark
// (SCENARIOS SF-5). A facts version other than model.FactsVersion rebuilds all facts instead. It derives on a
// read snapshot and writes the rows in one short transaction, so it never holds the write connection while it
// derives (SF-35).
func (s *Store) UpdateStats(ctx context.Context) (StatsResult, error) {
	return s.updateStats(ctx, nil)
}

// updateStats is UpdateStats with derived, if not nil, run after the derivation and before the write; its error
// ends the update without a write.
func (s *Store) updateStats(ctx context.Context, derived func() error) (StatsResult, error) {
	return s.refreshStats(ctx, false, derived)
}

// RebuildStats re-derives the facts of every task that has events from the event log and the ledger (SCENARIOS
// SF-6). Facts of a task whose events are gone stay.
func (s *Store) RebuildStats(ctx context.Context) (StatsResult, error) {
	return s.refreshStats(ctx, true, nil)
}

func usdToDB(v *float64) sql.NullFloat64 {
	if v == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

func usdFromDB(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	f := v.Float64
	return &f
}

// statsInput reads the fix-lane mark, the events up to upTo, the runs and the ledger rows of one task.
func statsInput(ctx context.Context, q eventQuerier, id model.TaskID, upTo int64) (model.Input, error) {
	in := model.Input{Task: id}
	var fixLane int64
	err := q.QueryRowContext(ctx, `SELECT fix_lane FROM tasks WHERE id = ?`, string(id)).Scan(&fixLane)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return in, fmt.Errorf("store: read the fix lane of task %q: %w", id, err)
	}
	in.FixLane = fixLane != 0
	rows, err := q.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.task_id = ? AND e.seq <= ? ORDER BY e.seq`,
		string(id), upTo)
	if err != nil {
		return in, fmt.Errorf("store: read the events of task %q: %w", id, err)
	}
	if in.Events, err = q.all(ctx, rows); err != nil {
		return in, fmt.Errorf("store: read the events of task %q: %w", id, err)
	}
	rows, err = q.QueryContext(ctx, `SELECT id, host, state, started_at, ended_at FROM runs WHERE task_id = ?
		ORDER BY number`, string(id))
	if err != nil {
		return in, fmt.Errorf("store: read the runs of task %q: %w", id, err)
	}
	if in.Runs, err = scanAll(rows, scanRunInfo); err != nil {
		return in, fmt.Errorf("store: read the runs of task %q: %w", id, err)
	}
	rows, err = q.QueryContext(ctx, ledgerRowSQL+` WHERE task_id = ? ORDER BY id`, string(id))
	if err != nil {
		return in, fmt.Errorf("store: read the ledger of task %q: %w", id, err)
	}
	ledger, err := scanAll(rows, scanLedgerRow)
	if err != nil {
		return in, fmt.Errorf("store: read the ledger of task %q: %w", id, err)
	}
	for _, r := range ledger {
		in.Ledger = append(in.Ledger, model.LedgerRow{RunID: model.RunID(r.runID), Phase: r.phase, Model: r.model,
			Count: r.count, Calls: r.modelCalls, USD: usdFromDB(r.usd)})
	}
	return in, nil
}

const taskFactsSQL = `SELECT task_id, project, created_at, first_started_at, first_gating_at, finished_at, outcome, runs,
	nudges, reviews, first_review, real_questions, artefact_questions, owner_wait_seconds, red_gates, billable_tokens,
	nudge_tokens, usd_eq, zero_touch, legacy, facts_version, working_seconds, gating_seconds, return_slot_wait_seconds,
	slot_waits, queued_seconds, queued_by_kind, pr_opened_at, pr_open_seconds, model_tokens, fix_rounds, diff_lines, owner_touches, owner_steers, touch_causes,
	touch_kinds, touch_actors FROM task_facts`

func scanTaskFacts(sc scanner) (model.TaskFacts, error) {
	var (
		f                                               model.TaskFacts
		id, outcome, nudges, review, kinds, modelTokens string
		touchCauses, touchKinds, touchActors            string
		created, started, gating, finished              int64
		prOpened                                        int64
		usd                                             sql.NullFloat64
		zero, legacy                                    int64
	)
	if err := sc.Scan(&id, &f.Project, &created, &started, &gating, &finished, &outcome, &f.Runs, &nudges, &f.Reviews,
		&review, &f.RealQuestions, &f.ArtefactQuestions, &f.OwnerWaitSeconds, &f.RedGates, &f.BillableTokens,
		&f.NudgeTokens, &usd, &zero, &legacy, &f.Version, &f.WorkingSeconds, &f.GatingSeconds, &f.ReturnSlotWaitSeconds,
		&f.SlotWaits, &f.QueuedSeconds, &kinds, &prOpened, &f.PROpenSeconds, &modelTokens, &f.FixRounds, &f.DiffLines, &f.OwnerTouches, &f.OwnerSteers, &touchCauses, &touchKinds, &touchActors); err != nil {
		return model.TaskFacts{}, err
	}
	f.TaskID, f.Outcome, f.FirstReview = model.TaskID(id), model.Outcome(outcome), model.ReviewVerdict(review)
	f.CreatedAt, f.FirstStartedAt, f.FirstGatingAt, f.FinishedAt = fromDB(created), fromDB(started), fromDB(gating),
		fromDB(finished)
	if err := json.Unmarshal([]byte(nudges), &f.Nudges); err != nil {
		return model.TaskFacts{}, corrupt("task_facts", id, err)
	}
	if len(f.Nudges) == 0 {
		f.Nudges = nil
	}
	if err := json.Unmarshal([]byte(kinds), &f.QueuedByKind); err != nil {
		return model.TaskFacts{}, corrupt("task_facts", id, err)
	}
	if len(f.QueuedByKind) == 0 {
		f.QueuedByKind = nil
	}
	if err := json.Unmarshal([]byte(modelTokens), &f.ModelTokens); err != nil {
		return model.TaskFacts{}, corrupt("task_facts", id, err)
	}
	if len(f.ModelTokens) == 0 {
		f.ModelTokens = nil
	}
	for dst, src := range map[*map[string]int]string{&f.TouchCauses: touchCauses, &f.TouchKinds: touchKinds,
		&f.TouchActors: touchActors} {
		if err := json.Unmarshal([]byte(src), dst); err != nil {
			return model.TaskFacts{}, corrupt("task_facts", id, err)
		}
		if len(*dst) == 0 {
			*dst = nil
		}
	}
	f.PROpenedAt = fromDB(prOpened)
	f.USDEq, f.ZeroTouch, f.Legacy = usdFromDB(usd), zero != 0, legacy != 0
	return f, nil
}

// TaskFacts returns the facts of one task; false when there are none.
func (s *Store) TaskFacts(ctx context.Context, id model.TaskID) (model.TaskFacts, bool, error) {
	f, err := scanTaskFacts(s.db.QueryRowContext(ctx, taskFactsSQL+` WHERE task_id = ?`, string(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return model.TaskFacts{}, false, nil
	}
	if err != nil {
		return model.TaskFacts{}, false, fmt.Errorf("store: read the facts of task %q: %w", id, err)
	}
	return f, true, nil
}

// RunFacts returns the run facts of one task in run order.
func (s *Store) RunFacts(ctx context.Context, task model.TaskID) ([]model.RunFacts, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, task_id, project, host, model, started_at, ended_at, state,
		implementation_tokens, fix_tokens, nudge_tokens, billable_tokens, usd_eq, facts_version FROM run_facts
		WHERE task_id = ? ORDER BY started_at, run_id`, string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read the run facts of task %q: %w", task, err)
	}
	return scanAll(rows, scanRunFacts)
}

func scanRunFacts(sc scanner) (model.RunFacts, error) {
	var (
		r              model.RunFacts
		id, tk, state  string
		started, ended int64
		usd            sql.NullFloat64
		version        int
	)
	if err := sc.Scan(&id, &tk, &r.Project, &r.Host, &r.Model, &started, &ended, &state, &r.Implementation, &r.Fix,
		&r.Nudge, &r.BillableTokens, &usd, &version); err != nil {
		return r, err
	}
	r.RunID, r.TaskID, r.StartedAt, r.EndedAt = model.RunID(id), model.TaskID(tk), fromDB(started), fromDB(ended)
	var err error
	if r.State, err = model.ParseRunState(state); err != nil {
		return r, corrupt("run_facts", id, err)
	}
	r.USDEq, r.Version = usdFromDB(usd), version
	return r, nil
}

// scanRunInfo reads the run columns the stats derive from.
func scanRunInfo(sc scanner) (model.RunInfo, error) {
	var (
		r              model.RunInfo
		started, ended int64
	)
	if err := sc.Scan(&r.ID, &r.Host, &r.State, &started, &ended); err != nil {
		return model.RunInfo{}, err
	}
	r.StartedAt, r.EndedAt = fromDB(started), fromDB(ended)
	return r, nil
}
