package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// RunErrorsKept is how many of a task's newest run errors its facts keep.
const RunErrorsKept = 5

// RunError is one run_state event whose detail starts with a model.RunErrorDetails prefix.
type RunError struct {
	Run    model.RunID `json:"run"`
	Detail string      `json:"detail"`
}

// RunDecisionFacts is what the restart and the handover decide on per run, kept in its runs row by the transaction that
// appends the event each fact comes from (SCENARIOS RP-32).
type RunDecisionFacts struct {
	RunID model.RunID
	// ResultSeq and StateSeq are the run's newest result_reported and run_state events; 0 when none.
	ResultSeq, StateSeq int64
	// Progress is the run's newest note: its progress record's, else the detail of its newest progress event.
	Progress string
	// VerifyOutcome is the outcome of the run's newest verify note that has one, from its record before its
	// events; empty when none.
	VerifyOutcome model.VerifyOutcome
	// LateSeq is the run's newest late_result event and LateDecidedSeq its newest late result decision (a reconciled
	// event with a model.LateReconcileDetails prefix); 0 when none (SCENARIOS OA-89).
	LateSeq, LateDecidedSeq int64
}

// RunDecisionFacts returns the facts of run id; an unknown run is ErrNotFound (SCENARIOS RP-34).
func (s *Store) RunDecisionFacts(ctx context.Context, id model.RunID) (RunDecisionFacts, error) {
	f := RunDecisionFacts{RunID: id}
	err := s.db.QueryRowContext(ctx, `SELECT r.result_seq, r.state_seq, COALESCE(p.note, r.progress),
		COALESCE(NULLIF(p.verify_outcome, ''), r.verify_outcome), r.late_seq, r.late_decided_seq FROM runs r LEFT JOIN run_progress p ON p.run_id = r.id
		WHERE r.id = ?`, id).Scan(&f.ResultSeq, &f.StateSeq, &f.Progress, &f.VerifyOutcome, &f.LateSeq,
		&f.LateDecidedSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return f, fmt.Errorf("%w: run %s has no facts; read the run ID from Store.Runs", ErrNotFound, id)
	}
	if err != nil {
		return f, fmt.Errorf("store: read the facts of run %s: %w", id, err)
	}
	return f, nil
}

// noteRestartFact updates the timer, handover and restart fact ev, appended as seq, sets in its task's task_loop row
// and its run's runs row; other events set none.
func (t *Tx) noteRestartFact(ctx context.Context, ev model.Event, seq int64) error {
	ev.Detail = storedDetail(ev)
	var err error
	switch ev.Type {
	case model.EventResultReported, model.EventGateRetried:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET asked_seq = ? WHERE task_id = ?`, seq, ev.TaskID)
	case model.EventAutoAnswered:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET auto_answers = auto_answers + 1 WHERE task_id = ?`,
			ev.TaskID)
	case model.EventArbiterRuled:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET arbiter_rulings = arbiter_rulings + 1 WHERE task_id = ?`,
			ev.TaskID)
	case model.EventOwnerGo:
		head := ev.Attrs[model.AttrHead]
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET go_seq = ?, owner_go_head = ?,
			go_covers = COALESCE(verdict_seq > left_gating_seq
				AND json_extract(NULLIF(verdict_attrs, ''), '$.`+model.AttrReady+`') = ?
				AND (? = '' OR json_extract(NULLIF(verdict_attrs, ''), '$.`+model.AttrHead+`') = ?), 0) WHERE task_id = ?`,
			seq, head, model.AttrTrue, head, head, ev.TaskID)
	case model.EventMerged:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET merged_head = ?, hook_starts = 0, hook_status = '',
			hook_detail = '' WHERE task_id = ?`, ev.Attrs[model.AttrHead], ev.TaskID)
	case model.EventHookStarted:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET hook_starts = hook_starts + 1, hook_status = ?,
			hook_detail = ? WHERE task_id = ?`, string(ev.Type), ev.Detail, ev.TaskID)
	case model.EventHookFinished, model.EventHookFailed:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET hook_status = ?, hook_detail = ? WHERE task_id = ?`,
			string(ev.Type), ev.Detail, ev.TaskID)
	case model.EventRunState:
		if slices.ContainsFunc(model.RunErrorDetails, func(p string) bool { return strings.HasPrefix(ev.Detail, p) }) {
			err = t.updateFact(ctx, ev.TaskID, "run_errors", func(raw string) (string, error) {
				errs, err := decodeFact[[]RunError](raw)
				errs = append(errs, RunError{Run: ev.RunID, Detail: ev.Detail})
				return encodeFact(errs[max(0, len(errs)-RunErrorsKept):], err)
			})
		}
	case model.EventProgress:
		err = t.foldVerify(ctx, ev)
	}
	if err != nil || ev.RunID == "" {
		return err
	}
	switch ev.Type {
	case model.EventResultReported:
		_, err = t.tx.ExecContext(ctx, `UPDATE runs SET result_seq = ? WHERE id = ?`, seq, ev.RunID)
	case model.EventRunState:
		_, err = t.tx.ExecContext(ctx, `UPDATE runs SET state_seq = ? WHERE id = ?`, seq, ev.RunID)
	case model.EventLateResult:
		_, err = t.tx.ExecContext(ctx, `UPDATE runs SET late_seq = ? WHERE id = ?`, seq, ev.RunID)
	case model.EventReconciled:
		if slices.ContainsFunc(model.LateReconcileDetails, func(p string) bool { return strings.HasPrefix(ev.Detail, p) }) {
			_, err = t.tx.ExecContext(ctx, `UPDATE runs SET late_decided_seq = ? WHERE id = ?`, seq, ev.RunID)
		}
	case model.EventProgress:
		if _, err = t.tx.ExecContext(ctx, `UPDATE runs SET progress = ? WHERE id = ?`, ev.Detail, ev.RunID); err != nil {
			return err
		}
		u, ok, err := verifyProgress(ev)
		if err != nil || !ok || u.outcome == "" {
			return err
		}
		_, err = t.tx.ExecContext(ctx, `UPDATE runs SET verify_outcome = ? WHERE id = ?`, string(u.outcome), ev.RunID)
		return err
	}
	return err
}

// foldVerify folds the verify note of progress event ev into its task's verify step and last failed step: a pass
// clears the failure, a fail or timeout ends the running step as the failed one, a busy only ends the running step.
func (t *Tx) foldVerify(ctx context.Context, ev model.Event) error {
	u, ok, err := verifyProgress(ev)
	if err != nil || !ok {
		return err
	}
	switch u.outcome {
	case model.VerifyOutcomePass:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET verify_step = '', failed_step = '', failed_outcome = ''
			WHERE task_id = ?`, ev.TaskID)
	case model.VerifyOutcomeFail, model.VerifyOutcomeTimeout:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET failed_step = verify_step, failed_outcome = ?,
			verify_step = '' WHERE task_id = ?`, string(u.outcome), ev.TaskID)
	case model.VerifyOutcomeBusy:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET verify_step = '' WHERE task_id = ?`, ev.TaskID)
	default:
		_, err = t.tx.ExecContext(ctx, `UPDATE task_loop SET verify_step = ? WHERE task_id = ?`, u.step, ev.TaskID)
	}
	return err
}

// verifyUpdate is one verify progress note: the step a run starts or the outcome it ends in.
type verifyUpdate struct {
	step    string
	outcome model.VerifyOutcome
}

// verifyProgress reads the verify note of a progress event from its attrs; ok is false for any other event.
func verifyProgress(ev model.Event) (verifyUpdate, bool, error) {
	if ev.Type != model.EventProgress {
		return verifyUpdate{}, false, nil
	}
	if len(ev.Attrs) == 0 {
		note, ok := legacyVerifyProgress(ev.Detail)
		if !ok {
			return verifyUpdate{}, false, nil
		}
		if o := model.VerifyOutcome(note); slices.Contains(model.VerifyOutcomes, o) {
			return verifyUpdate{outcome: o}, true, nil
		}
		return verifyUpdate{step: note}, true, nil
	}
	step, hasStep := ev.Attrs[model.AttrVerifyStep]
	outcome, hasOutcome := ev.Attrs[model.AttrVerifyOutcome]
	switch {
	case hasStep && hasOutcome:
		return verifyUpdate{}, false, fmt.Errorf("%w: progress event has both %s %q and %s %q; use one",
			model.ErrInvalidAttrs, model.AttrVerifyStep, step, model.AttrVerifyOutcome, outcome)
	case hasStep:
		return verifyUpdate{step: step}, true, nil
	case hasOutcome:
		o := model.VerifyOutcome(outcome)
		if !slices.Contains(model.VerifyOutcomes, o) {
			return verifyUpdate{}, false, fmt.Errorf("%w: progress event has %s %q; use one of %v",
				model.ErrInvalidAttrs, model.AttrVerifyOutcome, outcome, model.VerifyOutcomes)
		}
		return verifyUpdate{outcome: o}, true, nil
	}
	return verifyUpdate{}, false, nil
}

// legacyVerifyProgress reads the note of a verify progress detail written before attrs.
func legacyVerifyProgress(detail string) (string, bool) {
	return strings.CutPrefix(detail, model.VerifyProgressPrefix)
}
