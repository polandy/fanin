package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// ProgressNotesKept is how many of a run's newest notes its progress record keeps for the task page.
const ProgressNotesKept = 10

// ProgressNote is one note a worker sent, with when it arrived.
type ProgressNote struct {
	At   time.Time `json:"at"`
	Note string    `json:"note"`
}

// RunProgress is the progress record of one run: its newest note and the fold of its verify notes, updated in
// place by every note instead of a progress event (SCENARIOS OB-15).
type RunProgress struct {
	RunID model.RunID
	// At is when the newest note arrived; the stall timer counts it as activity (OB-16).
	At   time.Time
	Note string
	// VerifyStep is the verify step running since the last outcome; FailedStep the step the newest fail or
	// timeout ended, cleared by a pass; VerifyOutcome the newest outcome.
	VerifyStep    string
	FailedStep    string
	VerifyOutcome model.VerifyOutcome
	// Notes counts every note of the run; Recent keeps the newest ProgressNotesKept, oldest first.
	Notes  int
	Recent []ProgressNote
}

// fold applies verify note u the way foldVerify folds a task's verify facts.
func (p *RunProgress) fold(u verifyUpdate) {
	if u.outcome != "" {
		p.VerifyOutcome = u.outcome
	}
	switch u.outcome {
	case model.VerifyOutcomePass:
		p.VerifyStep, p.FailedStep = "", ""
	case model.VerifyOutcomeFail, model.VerifyOutcomeTimeout:
		p.FailedStep, p.VerifyStep = p.VerifyStep, ""
	case model.VerifyOutcomeBusy:
		p.VerifyStep = ""
	default:
		p.VerifyStep = u.step
	}
}

// NoteProgress writes note detail of run into its progress record and folds a verify note into its task's verify
// facts. It appends no event, so a Quiet transaction may write it; malformed verify attrs are ErrInvalidAttrs.
func (t *Tx) NoteProgress(ctx context.Context, run model.Run, project, detail string, attrs model.Attrs) error {
	if err := attrs.Validate(model.EventProgress); err != nil {
		return err
	}
	ev := model.Event{Type: model.EventProgress, Project: project, TaskID: run.TaskID, RunID: run.ID, Detail: detail,
		Attrs: attrs}
	u, isVerify, err := verifyProgress(ev)
	if err != nil {
		return err
	}
	p, _, err := readRunProgress(t.tx.QueryRowContext(ctx, runProgressSQL, run.ID), run.ID)
	if err != nil {
		return err
	}
	p.RunID, p.At, p.Note = run.ID, t.now, detail
	p.Notes++
	p.Recent = append(p.Recent, ProgressNote{At: t.now, Note: detail})
	p.Recent = p.Recent[max(0, len(p.Recent)-ProgressNotesKept):]
	if isVerify {
		p.fold(u)
	}
	recent, err := encodeFact(p.Recent, nil)
	if err != nil {
		return fmt.Errorf("store: encode the progress notes of run %s: %w", run.ID, err)
	}
	_, err = t.tx.ExecContext(ctx, `INSERT INTO run_progress (run_id, at, note, verify_step, verify_failed_step,
		verify_outcome, notes, recent) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id) DO UPDATE SET at = excluded.at, note = excluded.note, verify_step = excluded.verify_step,
		verify_failed_step = excluded.verify_failed_step, verify_outcome = excluded.verify_outcome,
		notes = excluded.notes, recent = excluded.recent`, string(run.ID), toDB(p.At), p.Note, p.VerifyStep,
		p.FailedStep, string(p.VerifyOutcome), p.Notes, recent)
	if err != nil {
		return fmt.Errorf("store: write the progress record of run %s: %w", run.ID, err)
	}
	return t.foldVerify(ctx, ev)
}

const runProgressSQL = `SELECT at, note, verify_step, verify_failed_step, verify_outcome, notes, recent
	FROM run_progress WHERE run_id = ?`

// RunProgress reads the progress record of run id; ok is false when the run sent no note since the record
// replaced the progress event (SCENARIOS OB-15).
func (s *Store) RunProgress(ctx context.Context, id model.RunID) (RunProgress, bool, error) {
	return readRunProgress(s.db.QueryRowContext(ctx, runProgressSQL, id), id)
}

// readRunProgress scans one record of run id; a missing one is the zero record with ok false.
func readRunProgress(row *sql.Row, id model.RunID) (RunProgress, bool, error) {
	var (
		p              RunProgress
		at             int64
		outcome, notes string
	)
	err := row.Scan(&at, &p.Note, &p.VerifyStep, &p.FailedStep, &outcome, &p.Notes, &notes)
	if errors.Is(err, sql.ErrNoRows) {
		return RunProgress{}, false, nil
	}
	if err != nil {
		return RunProgress{}, false, fmt.Errorf("store: read the progress record of run %s: %w", id, err)
	}
	if p.Recent, err = decodeFact[[]ProgressNote](notes); err != nil {
		return RunProgress{}, false, corrupt("progress record of run", string(id), err)
	}
	p.RunID, p.At, p.VerifyOutcome = id, fromDB(at), model.VerifyOutcome(outcome)
	return p, true, nil
}
