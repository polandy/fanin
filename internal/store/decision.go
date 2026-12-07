package store

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

const decisionColumns = `id, task_id, run_id, project, question, options, chosen, why, state, text, follow_up,
	decided_at, resolved_at, important, decided_by`

// AddDecision stores a validated worker decision as open, with a new ID when d.ID is empty, and appends
// worker_decided. The task and its questions stay as they are (see SCENARIOS OA-40).
func (t *Tx) AddDecision(ctx context.Context, d model.Decision) (string, error) {
	if err := d.Validate(); err != nil {
		return "", fmt.Errorf("store: decision of task %q: %w", d.TaskID, err)
	}
	task, err := readTask(ctx, t.tx, d.TaskID)
	if err != nil {
		return "", err
	}
	if d.ID == "" {
		d.ID = rand.Text()
	}
	opts, err := json.Marshal(d.Options)
	if err != nil {
		return "", fmt.Errorf("store: encode options of decision %q: %w", d.ID, err)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO decisions (`+decisionColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, 0, ?, ?)`, d.ID, string(d.TaskID), string(d.RunID), task.Project,
		d.Question, string(opts), d.Chosen, d.Why, string(model.DecisionOpen), toDB(t.now), d.Important,
		d.DecidedBy); err != nil {
		return "", fmt.Errorf("store: add decision %q of task %q: %w", d.ID, d.TaskID, err)
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventWorkerDecided, Project: task.Project, TaskID: d.TaskID,
		RunID: d.RunID, Detail: fmt.Sprintf("%s: %s", d.Question, d.Options[d.Chosen].Label)})
	return d.ID, err
}

// ResolveDecision moves the open decision id to confirmed or overturned with the owner's text and the follow-up
// task, and appends decision_reviewed; a decision that is not open is ErrNotFound.
func (t *Tx) ResolveDecision(ctx context.Context, id string, state model.DecisionState, text string, followUp model.TaskID) error {
	if state != model.DecisionConfirmed && state != model.DecisionOverturned {
		return fmt.Errorf("%w: decision %q resolved as %q; use %q or %q", ErrInvalid, id, state,
			model.DecisionConfirmed, model.DecisionOverturned)
	}
	d, err := scanDecision(t.tx.QueryRowContext(ctx, `SELECT `+decisionColumns+` FROM decisions
		WHERE id = ? AND state = ?`, id, string(model.DecisionOpen)))
	if err != nil {
		return notFound(err, "open decision", id)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE decisions SET state = ?, text = ?, follow_up = ?, resolved_at = ?
		WHERE id = ?`, string(state), text, string(followUp), toDB(t.now), id); err != nil {
		return fmt.Errorf("store: resolve decision %q: %w", id, err)
	}
	detail := fmt.Sprintf("decision %s %s", id, state)
	if text != "" {
		detail += ": " + text
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventDecisionReviewed, Project: d.Project, TaskID: d.TaskID,
		RunID: d.RunID, Detail: detail})
	return err
}

// Decision reads a decision inside the transaction; a missing one is ErrNotFound.
func (t *Tx) Decision(ctx context.Context, id string) (model.Decision, error) {
	d, err := scanDecision(t.tx.QueryRowContext(ctx, `SELECT `+decisionColumns+` FROM decisions WHERE id = ?`, id))
	if err != nil {
		return model.Decision{}, notFound(err, "decision", id)
	}
	return d, nil
}

// Decision reads one decision; a missing one is ErrNotFound.
func (s *Store) Decision(ctx context.Context, id string) (model.Decision, error) {
	d, err := scanDecision(s.db.QueryRowContext(ctx, `SELECT `+decisionColumns+` FROM decisions WHERE id = ?`, id))
	if err != nil {
		return model.Decision{}, notFound(err, "decision", id)
	}
	return d, nil
}

// Decisions returns every decision, or only the open ones: important ones first, each group oldest first.
func (s *Store) Decisions(ctx context.Context, openOnly bool) ([]model.Decision, error) {
	q := `SELECT ` + decisionColumns + ` FROM decisions`
	if openOnly {
		q += ` WHERE state = '` + string(model.DecisionOpen) + `'`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY important DESC, decided_at, rowid`)
	if err != nil {
		return nil, fmt.Errorf("store: read decisions: %w", err)
	}
	return scanAll(rows, scanDecision)
}

// RecentDecisions returns the newest limit decisions and every open one, in Decisions order, with the count of all.
func (s *Store) RecentDecisions(ctx context.Context, limit int) ([]model.Decision, int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+decisionColumns+` FROM decisions WHERE state = ? OR rowid IN (
		SELECT rowid FROM decisions ORDER BY decided_at DESC, rowid DESC LIMIT ?) ORDER BY important DESC, decided_at, rowid`,
		string(model.DecisionOpen), limit)
	if err != nil {
		return nil, 0, fmt.Errorf("store: read recent decisions: %w", err)
	}
	ds, err := scanAll(rows, scanDecision)
	if err != nil {
		return nil, 0, err
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM decisions`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: count decisions: %w", err)
	}
	return ds, total, nil
}

func scanDecision(sc scanner) (model.Decision, error) {
	var (
		d                               model.Decision
		task, run, opt, state, followUp string
		decided, resolved               int64
		important                       int64
	)
	if err := sc.Scan(&d.ID, &task, &run, &d.Project, &d.Question, &opt, &d.Chosen, &d.Why, &state, &d.Text,
		&followUp, &decided, &resolved, &important, &d.DecidedBy); err != nil {
		return model.Decision{}, err
	}
	var err error
	if d.State, err = model.ParseDecisionState(state); err != nil {
		return model.Decision{}, corrupt("decision", d.ID, err)
	}
	if err := json.Unmarshal([]byte(opt), &d.Options); err != nil {
		return model.Decision{}, corrupt("decision", d.ID, err)
	}
	d.TaskID, d.RunID, d.FollowUp = model.TaskID(task), model.RunID(run), model.TaskID(followUp)
	d.Important = important != 0
	d.DecidedAt, d.ResolvedAt = fromDB(decided), fromDB(resolved)
	return d, nil
}

// AddSelfWidened records paths as files fanind added to task's allowed_paths on its own; a path recorded before
// counts once (SCENARIOS SC-5).
func (t *Tx) AddSelfWidened(ctx context.Context, task model.TaskID, paths []string) error {
	for _, p := range paths {
		if _, err := t.tx.ExecContext(ctx, `INSERT OR IGNORE INTO scope_self_widened (task_id, path) VALUES (?, ?)`,
			string(task), p); err != nil {
			return fmt.Errorf("store: record self-widened %q of task %q: %w", p, task, err)
		}
	}
	return nil
}

// SelfWidened counts the files fanind added to task's allowed_paths on its own.
func (t *Tx) SelfWidened(ctx context.Context, task model.TaskID) (int, error) {
	var n int
	if err := t.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scope_self_widened WHERE task_id = ?`,
		string(task)).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count self-widened files of task %q: %w", task, err)
	}
	return n, nil
}
