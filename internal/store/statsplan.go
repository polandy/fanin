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

// refreshStats derives a plan on the reader, then writes it unless the watermark moved meanwhile (ErrStatsMoved).
func (s *Store) refreshStats(ctx context.Context, rebuild bool, derived func() error) (StatsResult, error) {
	op := "UpdateStats"
	if rebuild {
		op = "RebuildStats"
	}
	start := s.clock.Now()
	p, err := s.planStats(ctx, start, rebuild)
	if err != nil {
		return StatsResult{}, err
	}
	res := StatsResult{Derive: s.clock.Now().Sub(start)}
	for _, d := range p.tasks {
		if !d.keep {
			res.Tasks++
			res.Runs += len(d.runs)
		}
	}
	if derived != nil {
		if err := derived(); err != nil {
			return res, err
		}
	}
	asked := s.clock.Now()
	var began time.Time
	err = s.inTx(ctx, named(op), nil, func(tx *sql.Tx) error {
		began = s.clock.Now()
		return writeStats(ctx, tx, start, p)
	})
	if !began.IsZero() {
		res.Wait, res.Write = began.Sub(asked), s.clock.Now().Sub(began)
	}
	return res, err
}

// statsMark is the stats_state row a plan was derived from; the write needs it unchanged.
type statsMark struct {
	last              int64
	version           int
	horizon, compacts int64
}

func readStatsMark(ctx context.Context, q querier) (statsMark, error) {
	var m statsMark
	if err := q.QueryRowContext(ctx, `SELECT last_seq, facts_version, slot_horizon, compacted_to FROM stats_state
		WHERE id = 1`).Scan(&m.last, &m.version, &m.horizon, &m.compacts); err != nil {
		return m, fmt.Errorf("store: read the stats watermark: %w", err)
	}
	return m, nil
}

// statsPlan is what one update derived on a read snapshot: the rows its write transaction replaces.
type statsPlan struct {
	mark statsMark
	// newLast is the last event the plan includes, dirtyTo the last stats_dirty mark it read.
	newLast, dirtyTo int64
	tasks            []derivedTask
	slots            *slotPlan
	rollup           *rollupPlan
	// names maps the event ids of the plan's reads.
	names *eventNames
}

// derivedTask is the facts of one task; keep is set when they are past retention and the stored rows stay.
type derivedTask struct {
	id   model.TaskID
	tf   model.TaskFacts
	runs []model.RunFacts
	// causes are the task's cause_hits rows.
	causes []model.CauseHit
	keep   bool
}

// written maps the tasks whose rows the plan replaces to their facts.
func (p *statsPlan) written() map[model.TaskID]*derivedTask {
	out := make(map[model.TaskID]*derivedTask, len(p.tasks))
	for i := range p.tasks {
		if !p.tasks[i].keep {
			out[p.tasks[i].id] = &p.tasks[i]
		}
	}
	return out
}

// planStats derives the tasks with an event after the watermark (every task with events when rebuild is set or
// the facts version differs) and the slot and rollup rows they touch, on one snapshot of the reader.
func (s *Store) planStats(ctx context.Context, now time.Time, rebuild bool) (p *statsPlan, err error) {
	tx, err := s.reader.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin the stats snapshot: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && err == nil {
			err = fmt.Errorf("store: end the stats snapshot: %w", rbErr)
		}
	}()
	p = &statsPlan{names: s.names}
	if p.mark, err = readStatsMark(ctx, tx); err != nil {
		return nil, err
	}
	seq := p.mark.last
	if rebuild || p.mark.version != model.FactsVersion {
		seq = 0
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&p.newLast); err != nil {
		return nil, fmt.Errorf("store: read the last event: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM stats_dirty`).Scan(&p.dirtyTo); err != nil {
		return nil, fmt.Errorf("store: read the last stats mark: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT task_id FROM events WHERE seq > ? AND seq <= ? AND task_id != ''
		UNION SELECT task_id FROM stats_dirty WHERE id <= ? ORDER BY task_id`, seq, p.newLast, p.dirtyTo)
	if err != nil {
		return nil, fmt.Errorf("store: list the tasks to derive: %w", err)
	}
	ids, err := scanAll(rows, func(sc scanner) (model.TaskID, error) {
		var id string
		err := sc.Scan(&id)
		return model.TaskID(id), err
	})
	if err != nil {
		return nil, fmt.Errorf("store: list the tasks to derive: %w", err)
	}
	for _, id := range ids {
		d, err := deriveTask(ctx, s.evqOn(tx), now, id, p.newLast)
		if err != nil {
			return nil, err
		}
		p.tasks = append(p.tasks, d)
	}
	if p.slots, err = planSlots(ctx, tx, p, seq); err != nil {
		return nil, err
	}
	if p.rollup, err = planRollup(ctx, tx, p, seq); err != nil {
		return nil, err
	}
	return p, nil
}

// writeStats writes the plan and moves the watermark, inside the write transaction, while stats_state still holds
// the mark the plan was derived from.
func writeStats(ctx context.Context, tx *sql.Tx, now time.Time, p *statsPlan) error {
	mark, err := readStatsMark(ctx, tx)
	if err != nil {
		return err
	}
	if mark != p.mark {
		return fmt.Errorf("%w: last_seq %d, want %d; the next update derives again", ErrStatsMoved, mark.last, p.mark.last)
	}
	for _, d := range p.tasks {
		if d.keep {
			continue
		}
		if err := writeTaskFacts(ctx, tx, d); err != nil {
			return err
		}
		if err := writeCauseHits(ctx, tx, d.id, d.causes); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE cause_since SET at = COALESCE((SELECT MIN(at) FROM events), 0)
		WHERE id = 1 AND at = 0`); err != nil {
		return fmt.Errorf("store: set from when the cause hits are complete: %w", err)
	}
	if err := writeSlots(ctx, tx, p.slots); err != nil {
		return err
	}
	if err := writeRollup(ctx, tx, now, p.rollup, fromDB(p.mark.compacts)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM stats_dirty WHERE id <= ?`, p.dirtyTo); err != nil {
		return fmt.Errorf("store: clear the tasks marked for the stats update: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE stats_state SET last_seq = ?, facts_version = ? WHERE id = 1`, p.newLast,
		model.FactsVersion); err != nil {
		return fmt.Errorf("store: move the stats watermark to %d: %w", p.newLast, err)
	}
	return nil
}

// deriveTask derives the facts of one task from the events up to upTo; keep is set when they are past retention or
// the task's events were pruned, since its stored facts are final (ADR-0025).
func deriveTask(ctx context.Context, q eventQuerier, now time.Time, id model.TaskID, upTo int64) (derivedTask, error) {
	if _, pruned, err := prunedMark(ctx, q, id); err != nil || pruned {
		return derivedTask{id: id, keep: true}, err
	}
	if _, err := readTombstone(ctx, q, id); !errors.Is(err, ErrNotFound) {
		return derivedTask{id: id, keep: true}, err
	}
	in, err := statsInput(ctx, q, id, upTo)
	if err != nil {
		return derivedTask{}, err
	}
	labels, err := taskLabels(ctx, q, id)
	if err != nil {
		return derivedTask{}, err
	}
	tf, rfs := model.Derive(in)
	tf.Version = model.FactsVersion
	keep := !tf.FinishedAt.IsZero() && tf.FinishedAt.Before(now.Add(-model.FactsRetention))
	return derivedTask{id: id, tf: tf, runs: rfs, causes: model.CauseHits(labels, in.Events), keep: keep}, nil
}

// writeTaskFacts replaces the fact rows of one task.
func writeTaskFacts(ctx context.Context, tx *sql.Tx, d derivedTask) error {
	id, tf := d.id, d.tf
	nudges, err := json.Marshal(tf.Nudges)
	if err != nil {
		return fmt.Errorf("store: encode the nudges of task %q: %w", id, err)
	}
	modelTokens, err := json.Marshal(tf.ModelTokens)
	if err != nil {
		return fmt.Errorf("store: encode the tokens by model of task %q: %w", id, err)
	}
	byKind, err := json.Marshal(tf.QueuedByKind)
	if err != nil {
		return fmt.Errorf("store: encode the queued seconds by kind of task %q: %w", id, err)
	}
	causes, err := json.Marshal(tf.TouchCauses)
	if err != nil {
		return fmt.Errorf("store: encode the owner touch causes of task %q: %w", id, err)
	}
	kinds, err := json.Marshal(tf.TouchKinds)
	if err != nil {
		return fmt.Errorf("store: encode the owner touch kinds of task %q: %w", id, err)
	}
	actors, err := json.Marshal(tf.TouchActors)
	if err != nil {
		return fmt.Errorf("store: encode the touch actors of task %q: %w", id, err)
	}
	for _, table := range []string{"run_facts", "slot_spans"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE task_id = ?`, string(id)); err != nil {
			return fmt.Errorf("store: clear the %s of task %q: %w", table, id, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO task_facts (task_id, project, created_at, first_started_at,
		first_gating_at, finished_at, outcome, runs, nudges, reviews, first_review, real_questions, artefact_questions,
		owner_wait_seconds, red_gates, billable_tokens, nudge_tokens, usd_eq, zero_touch, legacy, facts_version,
		working_seconds, gating_seconds, return_slot_wait_seconds, slot_waits, queued_seconds, queued_by_kind,
		pr_opened_at, pr_open_seconds, model_tokens, fix_rounds, diff_lines, owner_touches, owner_steers, touch_causes,
		touch_kinds, touch_actors)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(id), tf.Project, toDB(tf.CreatedAt), toDB(tf.FirstStartedAt), toDB(tf.FirstGatingAt), toDB(tf.FinishedAt),
		string(tf.Outcome), tf.Runs, string(nudges), tf.Reviews, string(tf.FirstReview), tf.RealQuestions,
		tf.ArtefactQuestions, tf.OwnerWaitSeconds, tf.RedGates, tf.BillableTokens, tf.NudgeTokens, usdToDB(tf.USDEq),
		boolToDB(tf.ZeroTouch), boolToDB(tf.Legacy), tf.Version, tf.WorkingSeconds, tf.GatingSeconds,
		tf.ReturnSlotWaitSeconds, tf.SlotWaits, tf.QueuedSeconds, string(byKind), toDB(tf.PROpenedAt),
		tf.PROpenSeconds, string(modelTokens), tf.FixRounds, tf.DiffLines, tf.OwnerTouches, tf.OwnerSteers, string(causes),
		string(kinds), string(actors)); err != nil {
		return fmt.Errorf("store: write the facts of task %q: %w", id, err)
	}
	for _, r := range d.runs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO run_facts (run_id, task_id, project, host, model, started_at,
			ended_at, state, implementation_tokens, fix_tokens, nudge_tokens, billable_tokens, usd_eq, facts_version)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			string(r.RunID), string(r.TaskID), r.Project, r.Host, r.Model, toDB(r.StartedAt), toDB(r.EndedAt),
			string(r.State), r.Implementation, r.Fix, r.Nudge, r.BillableTokens, usdToDB(r.USDEq), model.FactsVersion); err != nil {
			return fmt.Errorf("store: write the run facts of %q: %w", r.RunID, err)
		}
		for _, sp := range r.Spans {
			if _, err := tx.ExecContext(ctx, `INSERT INTO slot_spans (run_id, task_id, project, host, class, started_at,
				ended_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, string(r.RunID), string(r.TaskID), r.Project, r.Host,
				string(sp.Class), toDB(sp.Start), toDB(sp.End)); err != nil {
				return fmt.Errorf("store: write the slot span of run %q from %s: %w", r.RunID,
					sp.Start.Format(time.RFC3339), err)
			}
		}
	}
	return nil
}

// storedFacts is tf as a read of its task_facts row gives it back.
func storedFacts(tf model.TaskFacts) model.TaskFacts {
	tf.CreatedAt, tf.FirstStartedAt = fromDB(toDB(tf.CreatedAt)), fromDB(toDB(tf.FirstStartedAt))
	tf.FirstGatingAt, tf.FinishedAt = fromDB(toDB(tf.FirstGatingAt)), fromDB(toDB(tf.FinishedAt))
	tf.PROpenedAt, tf.USDEq = fromDB(toDB(tf.PROpenedAt)), usdFromDB(usdToDB(tf.USDEq))
	if len(tf.Nudges) == 0 {
		tf.Nudges = nil
	}
	if len(tf.QueuedByKind) == 0 {
		tf.QueuedByKind = nil
	}
	if len(tf.ModelTokens) == 0 {
		tf.ModelTokens = nil
	}
	return tf
}
