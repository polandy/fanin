package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// FollowUpTitle leads the title of the task a follow-up blocker queues.
const FollowUpTitle = "follow-up: "

// followUpOrigin names the source task in the prompt of a follow-up.
const followUpOrigin = "(task %s) as blocker "

// FollowUpOf reports whether t is a follow-up a review of task source queued.
func FollowUpOf(t model.Task, source model.TaskID) bool {
	return t.OwnerTask && strings.HasPrefix(t.Title, FollowUpTitle) &&
		strings.Contains(t.Prompt, fmt.Sprintf(followUpOrigin, source))
}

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
// follow-up blocker of the round, in this transaction, as an owner task that spawns with its own prompt after parent;
// it returns the new task IDs (see SCENARIOS OC-25, OC-28, OC-45, OC-70).
func (t *Tx) SaveBlockers(ctx context.Context, parent model.Task, pr int, blockers, followUps []model.Blocker,
	prog model.BlockerProgress) ([]model.TaskID, error) {
	raw, err := json.Marshal(blockers)
	if err != nil {
		return nil, fmt.Errorf("store: encode blocker ledger of %s#%d: %w", parent.Project, pr, err)
	}
	var ids []model.TaskID
	for _, b := range followUps {
		id, err := t.NextTaskID(ctx, parent.Project)
		if err != nil {
			return nil, err
		}
		title := FollowUpTitle + b.Summary
		text := fmt.Sprintf("%s\n\nRaised by the review of PR #%d "+followUpOrigin+"%s.\nEvidence: %s\nAcceptance: %s",
			title, pr, parent.ID, b.ID, b.Evidence, b.Acceptance)
		if err := t.CreateTask(ctx, model.Task{ID: id, Project: parent.Project, Shape: model.ShapePR, Title: title,
			Prompt: text, OwnerTask: true, After: []model.TaskID{parent.ID}}); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO blocker_ledgers (project, pr, task_id, ledger, rounds, stalled, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (project, pr) DO UPDATE SET task_id = excluded.task_id,
		ledger = excluded.ledger, rounds = excluded.rounds, stalled = excluded.stalled,
		updated_at = excluded.updated_at`, parent.Project, pr, string(parent.ID), string(raw), prog.Rounds,
		prog.Stalled, toDB(t.now)); err != nil {
		return nil, fmt.Errorf("store: save blocker ledger of %s#%d: %w", parent.Project, pr, err)
	}
	return ids, nil
}

// SaveDescriptionSeen stores the fingerprint of the description the review of a PR saw; empty clears it. A PR
// without a ledger row gets an empty one, owned by task, to hold the fingerprint.
func (t *Tx) SaveDescriptionSeen(ctx context.Context, task model.TaskID, project string, pr int, fingerprint string) error {
	var err error
	if fingerprint == "" {
		_, err = t.tx.ExecContext(ctx, `UPDATE blocker_ledgers SET desc_seen = '' WHERE project = ? AND pr = ?`, project, pr)
	} else {
		_, err = t.tx.ExecContext(ctx, `INSERT INTO blocker_ledgers (project, pr, task_id, ledger, rounds, stalled, updated_at,
			desc_seen) VALUES (?, ?, ?, '[]', 0, 0, ?, ?) ON CONFLICT (project, pr) DO UPDATE SET desc_seen = excluded.desc_seen`,
			project, pr, string(task), toDB(t.now), fingerprint)
	}
	if err != nil {
		return fmt.Errorf("store: save the reviewed description of %s#%d: %w", project, pr, err)
	}
	return nil
}

// DescriptionSeen reads the fingerprint of the description the last description-only review of a PR saw; empty
// when there is none.
func (s *Store) DescriptionSeen(ctx context.Context, project string, pr int) (string, error) {
	var fp string
	err := s.db.QueryRowContext(ctx, `SELECT desc_seen FROM blocker_ledgers WHERE project = ? AND pr = ?`, project, pr).Scan(&fp)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: read the reviewed description of %s#%d: %w", project, pr, err)
	}
	return fp, nil
}
