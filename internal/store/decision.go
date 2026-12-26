package store

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

const decisionColumns = `id, task_id, run_id, project, question, options, chosen, why, state, text, follow_up,
	decided_at, resolved_at, important, decided_by, resolved_by, pr, spec_path, spec_anchor`

// AddDecision stores a validated worker decision as pending, with a new ID when d.ID is empty, and appends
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
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, 0, ?, ?, '', 0, '', '')`, d.ID, string(d.TaskID), string(d.RunID),
		task.Project, d.Question, string(opts), d.Chosen, d.Why, string(model.DecisionPending), toDB(t.now), d.Important,
		d.DecidedBy); err != nil {
		return "", fmt.Errorf("store: add decision %q of task %q: %w", d.ID, d.TaskID, err)
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventWorkerDecided, Project: task.Project, TaskID: d.TaskID,
		RunID: d.RunID, Detail: fmt.Sprintf("%s: %s", d.Question, d.Options[d.Chosen].Label)})
	return d.ID, err
}

// ResolveDecision is the owner's review of decision id: confirmed from pending or open, overturned from pending, open
// or confirmed, with the owner's text and the follow-up task; it appends decision_reviewed. A decision in any other
// state is ErrNotFound.
func (t *Tx) ResolveDecision(ctx context.Context, id string, state model.DecisionState, text string, followUp model.TaskID) error {
	from := reviewable(state)
	if from == nil {
		return fmt.Errorf("%w: decision %q resolved as %q; use %q or %q", ErrInvalid, id, state,
			model.DecisionConfirmed, model.DecisionOverturned)
	}
	d, err := t.Decision(ctx, id)
	if err != nil || !slices.Contains(from, d.State) {
		return fmt.Errorf("%w: reviewable decision %q (to %s)", ErrNotFound, id, state)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE decisions SET state = ?, text = ?, follow_up = ?, resolved_at = ?,
		resolved_by = '' WHERE id = ?`, string(state), text, string(followUp), toDB(t.now), id); err != nil {
		return fmt.Errorf("store: resolve decision %q: %w", id, err)
	}
	detail := fmt.Sprintf("decision %s %s", id, state)
	if text != "" {
		detail += ": " + text
	}
	return t.decisionEvent(ctx, d, detail)
}

// reviewable are the states the owner may move a decision from into state; nil for a state the owner cannot set.
func reviewable(state model.DecisionState) []model.DecisionState {
	switch state {
	case model.DecisionConfirmed:
		return []model.DecisionState{model.DecisionPending, model.DecisionOpen}
	case model.DecisionOverturned:
		return []model.DecisionState{model.DecisionPending, model.DecisionOpen, model.DecisionConfirmed}
	}
	return nil
}

// decisionEvent appends decision_reviewed for d with detail.
func (t *Tx) decisionEvent(ctx context.Context, d model.Decision, detail string) error {
	_, err := t.AppendEvent(ctx, model.Event{Type: model.EventDecisionReviewed, Project: d.Project, TaskID: d.TaskID,
		RunID: d.RunID, Detail: detail})
	return err
}

// ConfirmMergedDecisions confirms every pending, open or void decision of task by the merge of pr, one
// decision_reviewed each, and returns how many it confirmed (SCENARIOS OA-96).
func (t *Tx) ConfirmMergedDecisions(ctx context.Context, task model.TaskID, pr int) (int, error) {
	return t.closeDecisions(ctx, task, model.DecisionConfirmed, model.ResolvedByMerge, pr,
		model.DecisionPending, model.DecisionOpen, model.DecisionVoid)
}

// settleEnded frees the series numbers of a done or canceled task and voids its unsettled decisions.
func (t *Tx) settleEnded(ctx context.Context, task model.TaskID) error {
	if err := t.releaseNumbers(ctx, task); err != nil {
		return err
	}
	return t.voidDecisions(ctx, task)
}

// voidDecisions closes the pending and open decisions of a task that ended without a merge as void (SCENARIOS OA-97).
func (t *Tx) voidDecisions(ctx context.Context, task model.TaskID) error {
	_, err := t.closeDecisions(ctx, task, model.DecisionVoid, model.ResolvedByEnd, 0, model.DecisionPending,
		model.DecisionOpen)
	return err
}

// closeDecisions moves the task's decisions in one of from to state, resolved by by with pr, and appends
// decision_reviewed for each.
func (t *Tx) closeDecisions(ctx context.Context, task model.TaskID, state model.DecisionState, by string, pr int,
	from ...model.DecisionState) (int, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+decisionColumns+` FROM decisions WHERE task_id = ?
		ORDER BY decided_at, rowid`, string(task))
	if err != nil {
		return 0, fmt.Errorf("store: read the decisions of task %q: %w", task, err)
	}
	ds, err := scanAll(rows, scanDecision)
	if err != nil {
		return 0, fmt.Errorf("store: read the decisions of task %q: %w", task, err)
	}
	n := 0
	for _, d := range ds {
		if !slices.Contains(from, d.State) {
			continue
		}
		if _, err := t.tx.ExecContext(ctx, `UPDATE decisions SET state = ?, resolved_by = ?, pr = ?, resolved_at = ?
			WHERE id = ?`, string(state), by, pr, toDB(t.now), d.ID); err != nil {
			return n, fmt.Errorf("store: %s decision %q of task %q: %w", state, d.ID, task, err)
		}
		detail := fmt.Sprintf("decision %s %s by %s", d.ID, state, by)
		if pr > 0 {
			detail += fmt.Sprintf(" of PR #%d", pr)
		}
		if err := t.decisionEvent(ctx, d, detail); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// decisionResolvedByMigration is the schema version that adds decisions.resolved_by.
const decisionResolvedByMigration = 101

// confirmLegacyDecisions confirms every decision still in the legacy open state by the migration, one
// decision_reviewed each, and logs how many; a schema before decisionResolvedByMigration or no open decision
// writes nothing (SCENARIOS OA-98).
func (s *Store) confirmLegacyDecisions(ctx context.Context, schema int) error {
	if schema < decisionResolvedByMigration {
		return nil
	}
	var open int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM decisions WHERE state = ?`,
		string(model.DecisionOpen)).Scan(&open); err != nil {
		return fmt.Errorf("store: count the open decisions: %w", err)
	}
	if open == 0 {
		return nil
	}
	n := 0
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		rows, err := tx.tx.QueryContext(ctx, `SELECT DISTINCT task_id FROM decisions WHERE state = ?`,
			string(model.DecisionOpen))
		if err != nil {
			return fmt.Errorf("store: read the open decisions: %w", err)
		}
		tasks, err := scanAll(rows, func(sc scanner) (string, error) {
			var id string
			return id, sc.Scan(&id)
		})
		if err != nil {
			return fmt.Errorf("store: read the open decisions: %w", err)
		}
		for _, task := range tasks {
			c, err := tx.closeDecisions(ctx, model.TaskID(task), model.DecisionConfirmed, model.ResolvedByMigration, 0,
				model.DecisionOpen)
			if err != nil {
				return err
			}
			n += c
		}
		return nil
	})
	if err != nil {
		return err
	}
	if n > 0 {
		s.log.InfoContext(ctx, "store: confirmed the open worker decisions; decisions now live in the spec of their PR",
			"decisions", n)
	}
	return nil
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

// unsettled is the SQL condition of a decision its task's merge or end still settles: pending, or legacy open.
const unsettled = `state IN ('` + string(model.DecisionPending) + `', '` + string(model.DecisionOpen) + `')`

// Decisions returns every decision, or only the unsettled ones: important ones first, each group oldest first.
func (s *Store) Decisions(ctx context.Context, openOnly bool) ([]model.Decision, error) {
	q := `SELECT ` + decisionColumns + ` FROM decisions`
	if openOnly {
		q += ` WHERE ` + unsettled
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY important DESC, decided_at, rowid`)
	if err != nil {
		return nil, fmt.Errorf("store: read decisions: %w", err)
	}
	return scanAll(rows, scanDecision)
}

// SetDecisionSpec records where decision id stands in the spec; a missing decision is ErrNotFound.
func (t *Tx) SetDecisionSpec(ctx context.Context, id, path, anchor string) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE decisions SET spec_path = ?, spec_anchor = ? WHERE id = ?`, path, anchor, id)
	if err != nil {
		return fmt.Errorf("store: record the spec of decision %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: record the spec of decision %q: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("%w: decision %q", ErrNotFound, id)
	}
	return nil
}

// AllTaskDecisions returns every decision of task in any state, oldest first.
func (s *Store) AllTaskDecisions(ctx context.Context, task model.TaskID) ([]model.Decision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+decisionColumns+` FROM decisions WHERE task_id = ?
		ORDER BY decided_at, rowid`, string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read the decisions of task %q: %w", task, err)
	}
	return scanAll(rows, scanDecision)
}

// TaskDecisions returns the decisions of task that are not overturned or void, oldest first (SCENARIOS OC-68).
func (s *Store) TaskDecisions(ctx context.Context, task model.TaskID) ([]model.Decision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+decisionColumns+` FROM decisions WHERE task_id = ? AND state NOT IN
		(?, ?) ORDER BY decided_at, rowid`, string(task), string(model.DecisionOverturned), string(model.DecisionVoid))
	if err != nil {
		return nil, fmt.Errorf("store: read the decisions of task %q: %w", task, err)
	}
	return scanAll(rows, scanDecision)
}

func scanDecision(sc scanner) (model.Decision, error) {
	var (
		d                               model.Decision
		task, run, opt, state, followUp string
		decided, resolved               int64
		important                       int64
	)
	if err := sc.Scan(&d.ID, &task, &run, &d.Project, &d.Question, &opt, &d.Chosen, &d.Why, &state, &d.Text,
		&followUp, &decided, &resolved, &important, &d.DecidedBy, &d.ResolvedBy, &d.PR, &d.SpecPath, &d.SpecAnchor); err != nil {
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

// AddSelfWidened records paths as files fanind added to task's allowed_paths on its own, at the task's newest event;
// a path recorded before counts once, in the round that added it last (SCENARIOS SC-5, SC-39).
func (t *Tx) AddSelfWidened(ctx context.Context, task model.TaskID, paths []string) error {
	for _, p := range paths {
		if _, err := t.tx.ExecContext(ctx, `INSERT INTO scope_self_widened (task_id, path, seq)
			VALUES (?1, ?2, (SELECT COALESCE(MAX(seq), 0) FROM events WHERE task_id = ?1))
			ON CONFLICT (task_id, path) DO UPDATE SET seq = excluded.seq`, string(task), p); err != nil {
			return fmt.Errorf("store: record self-widened %q of task %q: %w", p, task, err)
		}
	}
	return nil
}

// SelfWidened counts the files fanind added to task's allowed_paths on its own after the event since; 0 counts all.
func (t *Tx) SelfWidened(ctx context.Context, task model.TaskID, since int64) (int, error) {
	var n int
	if err := t.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scope_self_widened WHERE task_id = ?1
		AND (?2 = 0 OR seq > ?2)`, string(task), since).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count self-widened files of task %q: %w", task, err)
	}
	return n, nil
}
