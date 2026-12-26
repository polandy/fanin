package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// DecisionFacts is what the gate and review steps decide on, kept in the task's task_loop row by the transaction that
// appends the event each fact comes from, so no decision reads the event log (SCENARIOS RP-29, GH-62).
type DecisionFacts struct {
	TaskID model.TaskID
	// VerdictSeq, VerdictDetail and VerdictAt are the newest gate_verdict event; VerdictSeq is 0 when there is none.
	VerdictSeq    int64
	VerdictDetail string
	VerdictAt     time.Time
	// VerdictAttrs are the attrs of that event; none for a verdict stored before them.
	VerdictAttrs model.Attrs
	// ReviewRounds counts the review_result events.
	ReviewRounds int
	// Nudges counts the worker_nudged events per detail (the nudge name); nil when none.
	Nudges map[string]int
	// Reported lists the runs with a result_reported event after the last task_state one, by their last report.
	Reported []model.RunID
	// AskedSeq is the newest result_reported or gate_retried event; GoSeq the newest owner_go one; 0 when none.
	AskedSeq, GoSeq int64
	// GoCovers says the newest owner_go was given on a verdict ready for the go on its head, recorded since the task
	// last left gating (SCENARIOS MG-51, MG-55).
	GoCovers bool
	// OwnerGoHead is the head the newest owner_go was given for; empty when it named none.
	OwnerGoHead string
	// MergedHead is the head of the newest merged event; HookStarts counts the hook_started events after it and
	// HookStatus and HookDetail are the newest hook_started, hook_finished or hook_failed event after it.
	MergedHead string
	HookStarts int
	HookStatus model.EventType
	HookDetail string
	// VerifyStep is the verify step running since the last outcome; FailedStep and FailedOutcome are the step the
	// newest fail or timeout ended, cleared by a pass (SCENARIOS AW-35).
	VerifyStep    string
	FailedStep    string
	FailedOutcome model.VerifyOutcome
	// RunErrors are the newest RunErrorsKept run_state events with a model.RunErrorDetails detail, oldest first.
	RunErrors []RunError
	// AutoAnswers counts the auto_answered events and ArbiterRulings the arbiter_ruled ones (SCENARIOS OA-89).
	AutoAnswers, ArbiterRulings int
}

// HasVerdict reports whether the task has a gate verdict.
func (f DecisionFacts) HasVerdict() bool { return f.VerdictSeq > 0 }

// ReportedSinceMove reports whether run reported a result after the task's last move.
func (f DecisionFacts) ReportedSinceMove(run model.RunID) bool {
	return slices.Contains(f.Reported, run)
}

// DecisionFacts returns the facts of task id; an unknown task has none, a known one without a task_loop row is
// ErrNotFound and a broken JSON column ErrCorrupt (SCENARIOS RP-31, RP-34).
func (s *Store) DecisionFacts(ctx context.Context, id model.TaskID) (DecisionFacts, error) {
	f := DecisionFacts{TaskID: id}
	var (
		at                   int64
		nudges, runs, errs   string
		hookStatus, failedOn string
		verdictAttrs         string
	)
	err := s.db.QueryRowContext(ctx, `SELECT verdict_seq, verdict_detail, verdict_at, verdict_attrs, review_rounds, nudges,
		reported_runs, asked_seq, go_seq, go_covers, owner_go_head, merged_head, hook_starts, hook_status,
		hook_detail, verify_step, failed_step,
		failed_outcome, run_errors, auto_answers, arbiter_rulings FROM task_loop WHERE task_id = ?`, id).Scan(&f.VerdictSeq, &f.VerdictDetail, &at,
		&verdictAttrs, &f.ReviewRounds, &nudges, &runs, &f.AskedSeq, &f.GoSeq, &f.GoCovers, &f.OwnerGoHead, &f.MergedHead,
		&f.HookStarts, &hookStatus,
		&f.HookDetail, &f.VerifyStep, &f.FailedStep, &failedOn, &errs, &f.AutoAnswers, &f.ArbiterRulings)
	if errors.Is(err, sql.ErrNoRows) {
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE id = ?`, id).Scan(&n); err != nil {
			return f, fmt.Errorf("store: read task %s: %w", id, err)
		}
		if n == 0 {
			return f, nil
		}
		return f, fmt.Errorf("%w: no task_loop row for task %s; the store creates it with the task", ErrNotFound, id)
	}
	if err != nil {
		return f, fmt.Errorf("store: read the facts of task %s: %w", id, err)
	}
	f.VerdictAt = fromDB(at)
	if f.VerdictAttrs, err = model.ParseAttrs(model.EventGateVerdict, verdictAttrs); err != nil {
		return f, fmt.Errorf("%w: gate verdict attrs of task %s: %w", ErrCorrupt, id, err)
	}
	f.HookStatus, f.FailedOutcome = model.EventType(hookStatus), model.VerifyOutcome(failedOn)
	if f.Nudges, err = decodeFact[map[string]int](nudges); err != nil {
		return f, fmt.Errorf("%w: nudges of task %s: %w", ErrCorrupt, id, err)
	}
	if f.Reported, err = decodeFact[[]model.RunID](runs); err != nil {
		return f, fmt.Errorf("%w: reported runs of task %s: %w", ErrCorrupt, id, err)
	}
	if f.RunErrors, err = decodeFact[[]RunError](errs); err != nil {
		return f, fmt.Errorf("%w: run errors of task %s: %w", ErrCorrupt, id, err)
	}
	return f, nil
}

// createFacts inserts the task_loop row of a new task, holding its facts and no loop state.
func (t *Tx) createFacts(ctx context.Context, id model.TaskID) error {
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO task_loop (task_id, updated_at) VALUES (?, ?)`,
		id, toDB(t.now)); err != nil {
		return fmt.Errorf("store: create the facts of task %s: %w", id, err)
	}
	return nil
}

// noteFact updates the fact ev, appended as seq, sets in its task's task_loop row; other events set none.
func (t *Tx) noteFact(ctx context.Context, ev model.Event, seq int64) error {
	if ev.TaskID == "" {
		return nil
	}
	var err error
	switch ev.Type {
	case model.EventGateVerdict:
		var attrs string
		if attrs, err = ev.Attrs.Encode(ev.Type); err == nil {
			_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET verdict_seq = ?, verdict_detail = ?, verdict_at = ?,
				verdict_attrs = ? WHERE task_id = ?`, seq, storedDetail(ev), toDB(ev.At), attrs, ev.TaskID)
		}
	case model.EventReviewResult:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET review_rounds = review_rounds + 1 WHERE task_id = ?`,
			ev.TaskID)
	case model.EventTaskState:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET reported_runs = '',
			left_gating_seq = CASE WHEN ? THEN left_gating_seq ELSE ? END WHERE task_id = ?`,
			ev.To == model.TaskGating, seq, ev.TaskID)
	case model.EventWorkerNudged:
		err = t.updateFact(ctx, ev.TaskID, "nudges", func(raw string) (string, error) {
			n, err := decodeFact[map[string]int](raw)
			if n == nil {
				n = map[string]int{}
			}
			n[storedDetail(ev)]++
			return encodeFact(n, err)
		})
	case model.EventResultReported:
		err = t.updateFact(ctx, ev.TaskID, "reported_runs", func(raw string) (string, error) {
			runs, err := decodeFact[[]model.RunID](raw)
			runs = append(slices.DeleteFunc(runs, func(r model.RunID) bool { return r == ev.RunID }), ev.RunID)
			return encodeFact(runs, err)
		})
	}
	if err == nil {
		err = t.noteRestartFact(ctx, ev, seq)
	}
	if err != nil {
		return fmt.Errorf("store: note the %s fact of task %s: %w", ev.Type, ev.TaskID, err)
	}
	return nil
}

// updateFact rewrites the JSON column col of task id with fn; a task without a row has no fact to update.
func (t *Tx) updateFact(ctx context.Context, id model.TaskID, col string, fn func(string) (string, error)) error {
	var raw string
	err := t.tx.QueryRowContext(ctx, `SELECT `+col+` FROM task_loop WHERE task_id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	next, err := fn(raw)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrCorrupt, col, err)
	}
	_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET `+col+` = ? WHERE task_id = ?`, next, id)
	return err
}

func decodeFact[T any](raw string) (T, error) {
	var v T
	if raw == "" {
		return v, nil
	}
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return v, fmt.Errorf("decode %q: %w", raw, err)
	}
	return v, nil
}

// encodeFact is the JSON of v, unless decoding the value before already failed with err.
func encodeFact(v any, err error) (string, error) {
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode %v: %w", v, err)
	}
	return string(b), nil
}

// factColumns are the task_loop columns that hold facts, kept when the loop state is dropped.
var factColumns = []string{"verdict_seq", "verdict_detail", "verdict_at", "verdict_attrs", "review_rounds", "nudges",
	"reported_runs", "asked_seq", "go_seq", "go_covers", "left_gating_seq", "owner_go_head", "merged_head",
	"hook_starts", "hook_status", "hook_detail", "verify_step", "failed_step", "failed_outcome",
	"run_errors", "auto_answers", "arbiter_rulings"}

// CurrentPR is what the store knows of a task's PR now: the head the scheduler last gated and its latest verdict.
type CurrentPR struct {
	// PR is the latest verdict's PR, 0 without a verdict.
	PR int
	// Gated and Verdict are the last gated head and the latest verdict's head; either may be empty.
	Gated, Verdict string
	// Reason is the latest verdict's gate reason.
	Reason model.GateReason
	// Ready says the latest verdict is ready for the go and the task has not left gating since (SCENARIOS MG-55); a NOCI
	// verdict is too, without a read of the owner paths.
	Ready bool
}

// CurrentPR reads the PR facts of task id inside the transaction (SCENARIOS MG-34, OA-106, OA-107).
func (t *Tx) CurrentPR(ctx context.Context, id model.TaskID) (CurrentPR, error) {
	var cur CurrentPR
	var (
		attrs string
		since bool
	)
	err := t.tx.QueryRowContext(ctx, `SELECT gated_head, verdict_attrs, verdict_seq > left_gating_seq FROM task_loop
		WHERE task_id = ?`, id).Scan(&cur.Gated, &attrs, &since)
	if err != nil {
		return CurrentPR{}, notFound(err, "task loop", string(id))
	}
	a, err := model.ParseAttrs(model.EventGateVerdict, attrs)
	if err != nil {
		return CurrentPR{}, fmt.Errorf("%w: gate verdict attrs of task %s: %w", ErrCorrupt, id, err)
	}
	cur.Verdict, cur.Reason = a[model.AttrHead], model.GateReason(a[model.AttrReason])
	cur.Ready = since && a[model.AttrReady] == model.AttrTrue
	if raw := a[model.AttrPR]; raw != "" {
		if cur.PR, err = strconv.Atoi(raw); err != nil {
			return CurrentPR{}, fmt.Errorf("%w: gate verdict PR %q of task %s: %w", ErrCorrupt, raw, id, err)
		}
	}
	return cur, nil
}

// LeftForConflict reports whether the newest gate verdict of task id took its PR out of ready for go because it
// conflicts with the base; the gate has not answered since (SCENARIOS CF-7).
func (t *Tx) LeftForConflict(ctx context.Context, id model.TaskID) (bool, error) {
	var raw string
	err := t.tx.QueryRowContext(ctx, `SELECT verdict_attrs FROM task_loop WHERE task_id = ?`, id).Scan(&raw)
	if err != nil {
		return false, notFound(err, "task loop", string(id))
	}
	a, err := model.ParseAttrs(model.EventGateVerdict, raw)
	if err != nil {
		return false, fmt.Errorf("%w: gate verdict attrs of task %s: %w", ErrCorrupt, id, err)
	}
	return a[model.AttrVerdict] == "" && a[model.AttrBaseConflict] == model.AttrTrue, nil
}
