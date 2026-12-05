package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// RecordCI stores what one gate read saw on a PR head: each completed run once, the flake mark of a green run that
// followed a red one on the same head, and a revert PR tied to the merge it undoes. It deletes what is past
// model.CIRetention in the same transaction (SCENARIOS CI-1 to CI-5).
func (t *Tx) RecordCI(ctx context.Context, obs model.CIObservation) error {
	if obs.Project == "" || obs.Head == "" || obs.PR <= 0 {
		return fmt.Errorf("%w: CI observation has project %q, PR %d, head %q; set all three", ErrInvalid, obs.Project,
			obs.PR, obs.Head)
	}
	cutoff := toDB(t.now.Add(-model.CIRetention))
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM ci_runs WHERE finished_at < ?`, cutoff); err != nil {
		return fmt.Errorf("store: prune CI runs: %w", err)
	}
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM ci_reverts WHERE seen_at < ?`, cutoff); err != nil {
		return fmt.Errorf("store: prune CI reverts: %w", err)
	}
	for _, r := range obs.Runs {
		if r.Check == "" || r.Conclusion == "" || r.FinishedAt.IsZero() {
			return fmt.Errorf("%w: CI run of %s#%d has check %q, conclusion %q, finish %v; set all three", ErrInvalid,
				obs.Project, obs.PR, r.Check, r.Conclusion, r.FinishedAt)
		}
		if toDB(r.FinishedAt) < cutoff {
			continue
		}
		if err := t.recordRun(ctx, obs, r); err != nil {
			return err
		}
	}
	return t.recordRevert(ctx, obs)
}

func (t *Tx) recordRun(ctx context.Context, obs model.CIObservation, r model.CIRun) error {
	res, err := t.tx.ExecContext(ctx, `INSERT OR IGNORE INTO ci_runs (project, task_id, pr, head, check_name, conclusion,
		reason, branch, started_at, finished_at, duration_ns) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		obs.Project, string(obs.TaskID), obs.PR, obs.Head, r.Check, string(r.Conclusion), string(r.Reason),
		string(model.CIBranchPR), toDB(r.StartedAt), toDB(r.FinishedAt), int64(r.Duration))
	if err != nil {
		return fmt.Errorf("store: record CI run %s of %s#%d: %w", r.Check, obs.Project, obs.PR, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	var q string
	switch r.Conclusion {
	case model.CIConclusionSuccess:
		q = `UPDATE ci_runs SET flake = 1 WHERE project = ?1 AND head = ?2 AND check_name = ?3 AND finished_at = ?4
			AND EXISTS (SELECT 1 FROM ci_runs f WHERE f.project = ?1 AND f.head = ?2 AND f.check_name = ?3
				AND f.conclusion = ?5 AND f.finished_at < ?4)`
	case model.CIConclusionFailure:
		q = `UPDATE ci_runs SET flake = 1 WHERE project = ?1 AND head = ?2 AND check_name = ?3 AND finished_at > ?4
			AND conclusion = ?5`
	default:
		return nil
	}
	other := string(model.CIConclusionFailure)
	if r.Conclusion == model.CIConclusionFailure {
		other = string(model.CIConclusionSuccess)
	}
	if _, err := t.tx.ExecContext(ctx, q, obs.Project, obs.Head, r.Check, toDB(r.FinishedAt), other); err != nil {
		return fmt.Errorf("store: mark flake of CI run %s of %s#%d: %w", r.Check, obs.Project, obs.PR, err)
	}
	return nil
}

func (t *Tx) recordRevert(ctx context.Context, obs model.CIObservation) error {
	orig, ok := model.RevertOf(obs.Title)
	if !ok {
		return nil
	}
	var task string
	var at int64
	err := t.tx.QueryRowContext(ctx, `SELECT task_id, at FROM events WHERE project = ? AND type = ? AND detail LIKE ?
		AND at <= ? AND at >= ? ORDER BY seq DESC LIMIT 1`, obs.Project, string(model.EventMerged), "%#"+strconv.Itoa(orig),
		toDB(t.now), toDB(t.now.Add(-model.RevertWindow))).Scan(&task, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: find the merge of PR #%d reverted by %s#%d: %w", orig, obs.Project, obs.PR, err)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT OR IGNORE INTO ci_reverts (project, pr, task_id, reverted_pr,
		reverted_task, merged_at, seen_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, obs.Project, obs.PR, string(obs.TaskID), orig,
		task, at, toDB(t.now)); err != nil {
		return fmt.Errorf("store: record revert %s#%d: %w", obs.Project, obs.PR, err)
	}
	return nil
}

// CIRuns returns the stored CI runs of a project, oldest finish first.
func (s *Store) CIRuns(ctx context.Context, project string) ([]model.CIRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, project, task_id, pr, head, check_name, conclusion, reason, branch,
		started_at, finished_at, duration_ns, flake FROM ci_runs WHERE project = ? ORDER BY finished_at, id`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read CI runs of %s: %w", project, err)
	}
	return scanAll(rows, func(sc scanner) (model.CIRun, error) {
		var r model.CIRun
		var task, concl, reason, branch string
		var started, finished, dur, flake int64
		if err := sc.Scan(&r.ID, &r.Project, &task, &r.PR, &r.Head, &r.Check, &concl, &reason, &branch, &started,
			&finished, &dur, &flake); err != nil {
			return r, err
		}
		r.TaskID, r.Conclusion, r.Reason, r.Branch = model.TaskID(task), model.CIConclusion(concl),
			model.CIReason(reason), model.CIBranch(branch)
		r.StartedAt, r.FinishedAt, r.Duration, r.Flake = fromDB(started), fromDB(finished), time.Duration(dur), flake != 0
		return r, nil
	})
}

// CIReverts returns the reverts seen in a project, oldest first.
func (s *Store) CIReverts(ctx context.Context, project string) ([]model.CIRevert, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project, pr, task_id, reverted_pr, reverted_task, merged_at, seen_at
		FROM ci_reverts WHERE project = ? ORDER BY seen_at, pr`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read CI reverts of %s: %w", project, err)
	}
	return scanAll(rows, func(sc scanner) (model.CIRevert, error) {
		var r model.CIRevert
		var task, orig string
		var merged, seen int64
		if err := sc.Scan(&r.Project, &r.PR, &task, &r.RevertedPR, &orig, &merged, &seen); err != nil {
			return r, err
		}
		r.TaskID, r.RevertedTask, r.MergedAt, r.SeenAt = model.TaskID(task), model.TaskID(orig), fromDB(merged), fromDB(seen)
		return r, nil
	})
}
