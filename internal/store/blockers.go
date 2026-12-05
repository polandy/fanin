package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
)

// FollowUpTitle leads the title of the task a follow-up blocker queues.
const FollowUpTitle = "follow-up: "

// BlockerLedger reads the blocker ledger and review progress of a PR; a PR without one reads empty.
func (s *Store) BlockerLedger(ctx context.Context, project string, pr int) ([]model.Blocker, model.BlockerProgress, error) {
	return readBlockers(ctx, s.db.QueryRowContext(ctx, blockerSelect, project, pr), project, pr)
}

// BlockerLedger reads the blocker ledger and review progress of a PR inside the transaction.
func (t *Tx) BlockerLedger(ctx context.Context, project string, pr int) ([]model.Blocker, model.BlockerProgress, error) {
	return readBlockers(ctx, t.tx.QueryRowContext(ctx, blockerSelect, project, pr), project, pr)
}

const blockerSelect = `SELECT ledger, rounds, stalled FROM blocker_ledgers WHERE project = ? AND pr = ?`

func readBlockers(_ context.Context, row *sql.Row, project string, pr int) ([]model.Blocker, model.BlockerProgress, error) {
	var raw string
	var prog model.BlockerProgress
	if err := row.Scan(&raw, &prog.Rounds, &prog.Stalled); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.BlockerProgress{}, nil
		}
		return nil, model.BlockerProgress{}, fmt.Errorf("store: read blocker ledger of %s#%d: %w", project, pr, err)
	}
	var list []model.Blocker
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, model.BlockerProgress{}, fmt.Errorf("store: decode blocker ledger of %s#%d: %w", project, pr, err)
	}
	return list, prog, nil
}

// SaveBlockers stores the ledger and progress of one review round of parent's PR and queues a PR task for each
// follow-up blocker of the round, in this transaction; it returns the new task IDs (see SCENARIOS OC-25, OC-28).
func (t *Tx) SaveBlockers(ctx context.Context, parent model.Task, pr int, out ledger.Outcome) ([]model.TaskID, error) {
	raw, err := json.Marshal(out.Ledger)
	if err != nil {
		return nil, fmt.Errorf("store: encode blocker ledger of %s#%d: %w", parent.Project, pr, err)
	}
	var ids []model.TaskID
	for _, b := range out.FollowUps {
		id, err := t.NextTaskID(ctx, parent.Project)
		if err != nil {
			return nil, err
		}
		title := FollowUpTitle + b.Summary
		text := fmt.Sprintf("%s\n\nRaised by the review of PR #%d (task %s) as blocker %s.\nEvidence: %s\nAcceptance: %s",
			title, pr, parent.ID, b.ID, b.Evidence, b.Acceptance)
		if err := t.CreateTask(ctx, model.Task{ID: id, Project: parent.Project, Shape: model.ShapePR, Title: title,
			Prompt: text}); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO blocker_ledgers (project, pr, task_id, ledger, rounds, stalled, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (project, pr) DO UPDATE SET task_id = excluded.task_id,
		ledger = excluded.ledger, rounds = excluded.rounds, stalled = excluded.stalled,
		updated_at = excluded.updated_at`, parent.Project, pr, string(parent.ID), string(raw), out.Progress.Rounds,
		out.Progress.Stalled, toDB(t.now)); err != nil {
		return nil, fmt.Errorf("store: save blocker ledger of %s#%d: %w", parent.Project, pr, err)
	}
	return ids, nil
}
