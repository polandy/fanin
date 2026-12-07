package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
)

const eventColumns = `seq, type, project, task_id, run_id, at, detail, from_state, to_state, actor, attrs`

// StatsResult counts the fact rows an update or rebuild wrote.
type StatsResult struct {
	Tasks, Runs int
}

// StatsState is the watermark: the last event the facts include and the version they were derived with.
func (s *Store) StatsState(ctx context.Context) (lastSeq int64, version int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT last_seq, facts_version FROM stats_state WHERE id = 1`).Scan(&lastSeq, &version)
	if err != nil {
		return 0, 0, fmt.Errorf("store: read the stats watermark: %w", err)
	}
	return lastSeq, version, nil
}

// UpdateStats re-derives the facts of every task with an event after the watermark and moves the watermark, in
// one transaction (SCENARIOS SF-5). A facts version other than stats.FactsVersion rebuilds all facts instead.
func (s *Store) UpdateStats(ctx context.Context) (StatsResult, error) {
	return s.updateStats(ctx, nil)
}

// updateStats is UpdateStats with beforeMark, if not nil, run after the facts are written and before the watermark
// moves; its error rolls the transaction back.
func (s *Store) updateStats(ctx context.Context, beforeMark func() error) (StatsResult, error) {
	var res StatsResult
	err := s.inTx(ctx, named("UpdateStats"), func(tx *sql.Tx) error {
		var last int64
		var version int
		if err := tx.QueryRowContext(ctx, `SELECT last_seq, facts_version FROM stats_state WHERE id = 1`).
			Scan(&last, &version); err != nil {
			return fmt.Errorf("store: read the stats watermark: %w", err)
		}
		if version != stats.FactsVersion {
			last = 0
		}
		var err error
		if res, err = deriveStats(ctx, tx, s.clock.Now(), last, beforeMark); err != nil {
			return err
		}
		return nil
	})
	return res, err
}

// RebuildStats re-derives the facts of every task that has events from the event log and the ledger (SCENARIOS
// SF-6). Facts of a task whose events are gone stay.
func (s *Store) RebuildStats(ctx context.Context) (StatsResult, error) {
	var res StatsResult
	err := s.inTx(ctx, named("RebuildStats"), func(tx *sql.Tx) error {
		var err error
		res, err = deriveStats(ctx, tx, s.clock.Now(), 0, nil)
		return err
	})
	return res, err
}

// deriveStats derives the tasks with an event after seq and sets the watermark to the last event, with the
// current version. It runs inside tx, so facts and watermark commit together.
func deriveStats(ctx context.Context, tx *sql.Tx, now time.Time, seq int64, beforeMark func() error) (StatsResult, error) {
	var res StatsResult
	var newLast int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&newLast); err != nil {
		return res, fmt.Errorf("store: read the last event: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT task_id FROM events WHERE seq > ? AND seq <= ? AND task_id != ''
		UNION SELECT task_id FROM stats_dirty ORDER BY task_id`, seq, newLast)
	if err != nil {
		return res, fmt.Errorf("store: list the tasks to derive: %w", err)
	}
	ids, err := scanAll(rows, func(sc scanner) (model.TaskID, error) {
		var id string
		err := sc.Scan(&id)
		return model.TaskID(id), err
	})
	if err != nil {
		return res, fmt.Errorf("store: list the tasks to derive: %w", err)
	}
	for _, id := range ids {
		runs, err := deriveTask(ctx, tx, now, id, newLast)
		if err != nil {
			return res, err
		}
		res.Tasks++
		res.Runs += runs
	}
	slotSince, slotsRan, err := updateSlots(ctx, tx, seq, newLast, ids)
	if err != nil {
		return res, err
	}
	if err := updateRollup(ctx, tx, now, seq, ids, slotSince, slotsRan); err != nil {
		return res, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM stats_dirty`); err != nil {
		return res, fmt.Errorf("store: clear the tasks marked for the stats update: %w", err)
	}
	if beforeMark != nil {
		if err := beforeMark(); err != nil {
			return res, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE stats_state SET last_seq = ?, facts_version = ? WHERE id = 1`, newLast,
		stats.FactsVersion); err != nil {
		return res, fmt.Errorf("store: move the stats watermark to %d: %w", newLast, err)
	}
	return res, nil
}

// deriveTask replaces the fact rows of one task and returns how many run rows it wrote.
func deriveTask(ctx context.Context, tx *sql.Tx, now time.Time, id model.TaskID, upTo int64) (int, error) {
	in, err := statsInput(ctx, tx, id, upTo)
	if err != nil {
		return 0, err
	}
	tf, rfs := stats.Derive(in)
	tf.Version = stats.FactsVersion
	if !tf.FinishedAt.IsZero() && tf.FinishedAt.Before(now.Add(-stats.FactsRetention)) {
		return 0, nil
	}
	nudges, err := json.Marshal(tf.Nudges)
	if err != nil {
		return 0, fmt.Errorf("store: encode the nudges of task %q: %w", id, err)
	}
	byKind, err := json.Marshal(tf.QueuedByKind)
	if err != nil {
		return 0, fmt.Errorf("store: encode the queued seconds by kind of task %q: %w", id, err)
	}
	for _, table := range []string{"run_facts", "slot_spans"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE task_id = ?`, string(id)); err != nil {
			return 0, fmt.Errorf("store: clear the %s of task %q: %w", table, id, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO task_facts (task_id, project, created_at, first_started_at,
		first_gating_at, finished_at, outcome, runs, nudges, reviews, first_review, real_questions, artefact_questions,
		owner_wait_seconds, red_gates, billable_tokens, nudge_tokens, usd_eq, zero_touch, legacy, facts_version,
		working_seconds, gating_seconds, return_slot_wait_seconds, slot_waits, queued_seconds, queued_by_kind,
		pr_opened_at, pr_open_seconds)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(id), tf.Project, toDB(tf.CreatedAt), toDB(tf.FirstStartedAt), toDB(tf.FirstGatingAt), toDB(tf.FinishedAt),
		string(tf.Outcome), tf.Runs, string(nudges), tf.Reviews, string(tf.FirstReview), tf.RealQuestions,
		tf.ArtefactQuestions, tf.OwnerWaitSeconds, tf.RedGates, tf.BillableTokens, tf.NudgeTokens, usdToDB(tf.USDEq),
		boolToDB(tf.ZeroTouch), boolToDB(tf.Legacy), tf.Version, tf.WorkingSeconds, tf.GatingSeconds,
		tf.ReturnSlotWaitSeconds, tf.SlotWaits, tf.QueuedSeconds, string(byKind), toDB(tf.PROpenedAt),
		tf.PROpenSeconds); err != nil {
		return 0, fmt.Errorf("store: write the facts of task %q: %w", id, err)
	}
	for _, r := range rfs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO run_facts (run_id, task_id, project, host, model, started_at,
			ended_at, state, implementation_tokens, fix_tokens, nudge_tokens, billable_tokens, usd_eq, facts_version)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			string(r.RunID), string(r.TaskID), r.Project, r.Host, r.Model, toDB(r.StartedAt), toDB(r.EndedAt),
			string(r.State), r.Implementation, r.Fix, r.Nudge, r.BillableTokens, usdToDB(r.USDEq), stats.FactsVersion); err != nil {
			return 0, fmt.Errorf("store: write the run facts of %q: %w", r.RunID, err)
		}
		for _, sp := range r.Spans {
			if _, err := tx.ExecContext(ctx, `INSERT INTO slot_spans (run_id, task_id, project, host, class, started_at,
				ended_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, string(r.RunID), string(r.TaskID), r.Project, r.Host,
				string(sp.Class), toDB(sp.Start), toDB(sp.End)); err != nil {
				return 0, fmt.Errorf("store: write the slot span of run %q from %s: %w", r.RunID,
					sp.Start.Format(time.RFC3339), err)
			}
		}
	}
	return len(rfs), nil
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
func statsInput(ctx context.Context, q querier, id model.TaskID, upTo int64) (stats.Input, error) {
	in := stats.Input{Task: id}
	var fixLane int64
	err := q.QueryRowContext(ctx, `SELECT fix_lane FROM tasks WHERE id = ?`, string(id)).Scan(&fixLane)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return in, fmt.Errorf("store: read the fix lane of task %q: %w", id, err)
	}
	in.FixLane = fixLane != 0
	rows, err := q.QueryContext(ctx, `SELECT `+eventColumns+` FROM events WHERE task_id = ? AND seq <= ? ORDER BY seq`,
		string(id), upTo)
	if err != nil {
		return in, fmt.Errorf("store: read the events of task %q: %w", id, err)
	}
	if in.Events, err = scanAll(rows, scanEvent); err != nil {
		return in, fmt.Errorf("store: read the events of task %q: %w", id, err)
	}
	rows, err = q.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE task_id = ? ORDER BY number`, string(id))
	if err != nil {
		return in, fmt.Errorf("store: read the runs of task %q: %w", id, err)
	}
	runs, err := scanAll(rows, scanRun)
	if err != nil {
		return in, fmt.Errorf("store: read the runs of task %q: %w", id, err)
	}
	for _, r := range runs {
		in.Runs = append(in.Runs, stats.RunInfo{ID: r.ID, Host: r.Worker.Host, State: r.State, StartedAt: r.StartedAt,
			EndedAt: r.EndedAt})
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
		in.Ledger = append(in.Ledger, stats.LedgerRow{RunID: model.RunID(r.runID), Phase: r.phase, Model: r.model,
			Count: r.count, USD: usdFromDB(r.usd)})
	}
	return in, nil
}

const taskFactsSQL = `SELECT task_id, project, created_at, first_started_at, first_gating_at, finished_at, outcome, runs,
	nudges, reviews, first_review, real_questions, artefact_questions, owner_wait_seconds, red_gates, billable_tokens,
	nudge_tokens, usd_eq, zero_touch, legacy, facts_version, working_seconds, gating_seconds, return_slot_wait_seconds,
	slot_waits, queued_seconds, queued_by_kind, pr_opened_at, pr_open_seconds FROM task_facts`

func scanTaskFacts(sc scanner) (stats.TaskFacts, error) {
	var (
		f                                  stats.TaskFacts
		id, outcome, nudges, review, kinds string
		created, started, gating, finished int64
		prOpened                           int64
		usd                                sql.NullFloat64
		zero, legacy                       int64
	)
	if err := sc.Scan(&id, &f.Project, &created, &started, &gating, &finished, &outcome, &f.Runs, &nudges, &f.Reviews,
		&review, &f.RealQuestions, &f.ArtefactQuestions, &f.OwnerWaitSeconds, &f.RedGates, &f.BillableTokens,
		&f.NudgeTokens, &usd, &zero, &legacy, &f.Version, &f.WorkingSeconds, &f.GatingSeconds, &f.ReturnSlotWaitSeconds,
		&f.SlotWaits, &f.QueuedSeconds, &kinds, &prOpened, &f.PROpenSeconds); err != nil {
		return stats.TaskFacts{}, err
	}
	f.TaskID, f.Outcome, f.FirstReview = model.TaskID(id), stats.Outcome(outcome), model.ReviewVerdict(review)
	f.CreatedAt, f.FirstStartedAt, f.FirstGatingAt, f.FinishedAt = fromDB(created), fromDB(started), fromDB(gating),
		fromDB(finished)
	if err := json.Unmarshal([]byte(nudges), &f.Nudges); err != nil {
		return stats.TaskFacts{}, corrupt("task_facts", id, err)
	}
	if len(f.Nudges) == 0 {
		f.Nudges = nil
	}
	if err := json.Unmarshal([]byte(kinds), &f.QueuedByKind); err != nil {
		return stats.TaskFacts{}, corrupt("task_facts", id, err)
	}
	if len(f.QueuedByKind) == 0 {
		f.QueuedByKind = nil
	}
	f.PROpenedAt = fromDB(prOpened)
	f.USDEq, f.ZeroTouch, f.Legacy = usdFromDB(usd), zero != 0, legacy != 0
	return f, nil
}

// TaskFacts returns the facts of one task; false when there are none.
func (s *Store) TaskFacts(ctx context.Context, id model.TaskID) (stats.TaskFacts, bool, error) {
	f, err := scanTaskFacts(s.db.QueryRowContext(ctx, taskFactsSQL+` WHERE task_id = ?`, string(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return stats.TaskFacts{}, false, nil
	}
	if err != nil {
		return stats.TaskFacts{}, false, fmt.Errorf("store: read the facts of task %q: %w", id, err)
	}
	return f, true, nil
}

// RunFacts returns the run facts of one task in run order.
func (s *Store) RunFacts(ctx context.Context, task model.TaskID) ([]stats.RunFacts, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, task_id, project, host, model, started_at, ended_at, state,
		implementation_tokens, fix_tokens, nudge_tokens, billable_tokens, usd_eq, facts_version FROM run_facts
		WHERE task_id = ? ORDER BY started_at, run_id`, string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read the run facts of task %q: %w", task, err)
	}
	return scanAll(rows, scanRunFacts)
}

func scanRunFacts(sc scanner) (stats.RunFacts, error) {
	var (
		r              stats.RunFacts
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
