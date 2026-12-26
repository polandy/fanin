package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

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

// FollowUpTasks is what became of the follow-up blockers of one review round.
type FollowUpTasks struct {
	// Queued are the new tasks.
	Queued []model.TaskID
	// NoImpact and Duplicate are the IDs of the blockers that queued none: without a valid impact, or with the title
	// of an open task of the project.
	NoImpact, Duplicate []string
}

// SaveBlockers stores the ledger and progress of one review round of parent's PR and, in this transaction, queues a
// PR task for each follow-up blocker of the round that has a valid impact and no open task of its title: an owner
// task that spawns with its own prompt (see SCENARIOS OC-25, OC-28, OC-45).
func (t *Tx) SaveBlockers(ctx context.Context, parent model.Task, pr int, blockers, followUps []model.Blocker,
	prog model.BlockerProgress) (FollowUpTasks, error) {
	raw, err := json.Marshal(blockers)
	if err != nil {
		return FollowUpTasks{}, fmt.Errorf("store: encode blocker ledger of %s#%d: %w", parent.Project, pr, err)
	}
	var out FollowUpTasks
	for _, b := range followUps {
		if !b.Impact.Valid() {
			out.NoImpact = append(out.NoImpact, b.ID)
			continue
		}
		title := FollowUpTitle + b.Summary
		if dup, err := t.openTitle(ctx, parent.Project, title); err != nil {
			return FollowUpTasks{}, err
		} else if dup {
			out.Duplicate = append(out.Duplicate, b.ID)
			continue
		}
		id, err := t.NextTaskID(ctx, parent.Project)
		if err != nil {
			return FollowUpTasks{}, err
		}
		text := fmt.Sprintf("%s\n\nRaised by the review of PR #%d (task %s) as blocker %s.\nEvidence: %s\nAcceptance: %s",
			title, pr, parent.ID, b.ID, b.Evidence, b.Acceptance)
		if err := t.CreateTask(ctx, model.Task{ID: id, Project: parent.Project, Shape: model.ShapePR, Title: title,
			Prompt: text, OwnerTask: true, FoundBy: model.FoundByReviewFollowUp}); err != nil {
			return FollowUpTasks{}, err
		}
		out.Queued = append(out.Queued, id)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO blocker_ledgers (project, pr, task_id, ledger, rounds, stalled, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (project, pr) DO UPDATE SET task_id = excluded.task_id,
		ledger = excluded.ledger, rounds = excluded.rounds, stalled = excluded.stalled,
		updated_at = excluded.updated_at`, parent.Project, pr, string(parent.ID), string(raw), prog.Rounds,
		prog.Stalled, toDB(t.now)); err != nil {
		return FollowUpTasks{}, fmt.Errorf("store: save blocker ledger of %s#%d: %w", parent.Project, pr, err)
	}
	return out, nil
}

// openTitle reports whether an open task of project has exactly title.
func (t *Tx) openTitle(ctx context.Context, project, title string) (bool, error) {
	args := []any{project, title}
	for _, st := range model.AllTaskStates {
		if st.Terminal() {
			args = append(args, string(st))
		}
	}
	var found bool
	if err := t.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tasks WHERE project = ?1 AND title = ?2
		AND state NOT IN (`+placeholders(3, len(args)-2)+`))`, args...).Scan(&found); err != nil {
		return false, fmt.Errorf("store: read the open tasks of %s titled %q: %w", project, title, err)
	}
	return found, nil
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
