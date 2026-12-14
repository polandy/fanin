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

// ciQuerier is the read side shared by a transaction and the store.
type ciQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type ciKey struct {
	check    string
	finished int64
}

// knownCIRuns reads the keys of the runs already stored for the head of obs.
func knownCIRuns(ctx context.Context, q ciQuerier, obs model.CIObservation) (map[ciKey]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT check_name, finished_at FROM ci_runs WHERE project = ? AND head = ?`,
		obs.Project, obs.Head)
	if err != nil {
		return nil, fmt.Errorf("store: read the stored CI runs of %s#%d: %w", obs.Project, obs.PR, err)
	}
	defer func() { _ = rows.Close() }()
	known := map[ciKey]bool{}
	for rows.Next() {
		var k ciKey
		if err := rows.Scan(&k.check, &k.finished); err != nil {
			return nil, fmt.Errorf("store: scan the stored CI runs of %s#%d: %w", obs.Project, obs.PR, err)
		}
		known[k] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read the stored CI runs of %s#%d: %w", obs.Project, obs.PR, err)
	}
	return known, nil
}

func checkCIObservation(obs model.CIObservation) error {
	if obs.Project == "" || obs.Head == "" || obs.PR <= 0 {
		return fmt.Errorf("%w: CI observation has project %q, PR %d, head %q; set all three", ErrInvalid, obs.Project,
			obs.PR, obs.Head)
	}
	for _, r := range obs.Runs {
		if r.Check == "" || r.Conclusion == "" || r.FinishedAt.IsZero() {
			return fmt.Errorf("%w: CI run of %s#%d has check %q, conclusion %q, finish %v; set all three", ErrInvalid,
				obs.Project, obs.PR, r.Check, r.Conclusion, r.FinishedAt)
		}
	}
	return nil
}

// newCIRuns is the runs of obs inside the retention window that are not stored yet.
func newCIRuns(obs model.CIObservation, known map[ciKey]bool, now time.Time) []model.CIRun {
	cutoff := toDB(now.Add(-model.CIRetention))
	var out []model.CIRun
	for _, r := range obs.Runs {
		if f := toDB(r.FinishedAt); f >= cutoff && !known[ciKey{r.Check, f}] {
			out = append(out, r)
		}
	}
	return out
}

// CIPending reports whether storing obs would write: a run not stored yet or a revert not stored yet. It reads only,
// so a caller opens no write transaction for an observation the store already holds (SCENARIOS CI-1).
func (s *Store) CIPending(ctx context.Context, obs model.CIObservation) (bool, error) {
	if err := checkCIObservation(obs); err != nil {
		return false, err
	}
	known, err := knownCIRuns(ctx, s.db, obs)
	if err != nil {
		return false, err
	}
	if len(newCIRuns(obs, known, s.clock.Now())) > 0 {
		return true, nil
	}
	_, found, err := findRevert(ctx, s.db, obs, s.clock.Now())
	return found, err
}

// RecordCI stores what one gate read saw on a PR head: each completed run once, the flake mark of a green run that
// followed a red one on the same head, and a revert PR tied to the merge it undoes. It reads the stored keys of the
// head first and writes only what is new; the retention prune is Store.PruneCI (SCENARIOS CI-1 to CI-5).
func (t *Tx) RecordCI(ctx context.Context, obs model.CIObservation) error {
	if err := checkCIObservation(obs); err != nil {
		return err
	}
	known, err := knownCIRuns(ctx, t.tx, obs)
	if err != nil {
		return err
	}
	for _, r := range newCIRuns(obs, known, t.now) {
		if err := t.recordRun(ctx, obs, r); err != nil {
			return err
		}
	}
	return t.recordRevert(ctx, obs)
}

// PruneCI deletes the CI runs and reverts past model.CIRetention; the daily retention pass calls it (SCENARIOS CI-5).
func (s *Store) PruneCI(ctx context.Context) error {
	cutoff := toDB(s.clock.Now().Add(-model.CIRetention))
	return s.inTx(ctx, named("PruneCI"), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM ci_runs WHERE finished_at < ?`, cutoff); err != nil {
			return fmt.Errorf("store: prune CI runs: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM ci_reverts WHERE seen_at < ?`, cutoff); err != nil {
			return fmt.Errorf("store: prune CI reverts: %w", err)
		}
		return nil
	})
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

// revertFound is the merge a revert PR undoes, ready to store.
type revertFound struct {
	orig int
	task string
	at   int64
}

// findRevert reads the merge a not yet stored revert PR undoes; found is false for a PR that is no revert, one
// already stored, or one with no merge in the window.
func findRevert(ctx context.Context, q ciQuerier, obs model.CIObservation, now time.Time) (revertFound, bool, error) {
	orig, ok := model.RevertOf(obs.Title)
	if !ok {
		return revertFound{}, false, nil
	}
	var stored bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM ci_reverts WHERE project = ? AND pr = ?)`,
		obs.Project, obs.PR).Scan(&stored); err != nil {
		return revertFound{}, false, fmt.Errorf("store: read the stored revert %s#%d: %w", obs.Project, obs.PR, err)
	}
	if stored {
		return revertFound{}, false, nil
	}
	rf := revertFound{orig: orig}
	err := q.QueryRowContext(ctx, `SELECT task_id, at FROM events WHERE project = ? AND type = ? AND detail LIKE ?
		AND at <= ? AND at >= ? ORDER BY seq DESC LIMIT 1`, obs.Project, string(model.EventMerged), "%#"+strconv.Itoa(orig),
		toDB(now), toDB(now.Add(-model.RevertWindow))).Scan(&rf.task, &rf.at)
	if errors.Is(err, sql.ErrNoRows) {
		return revertFound{}, false, nil
	}
	if err != nil {
		return revertFound{}, false, fmt.Errorf("store: find the merge of PR #%d reverted by %s#%d: %w", orig, obs.Project,
			obs.PR, err)
	}
	return rf, true, nil
}

func (t *Tx) recordRevert(ctx context.Context, obs model.CIObservation) error {
	rf, found, err := findRevert(ctx, t.tx, obs, t.now)
	if err != nil || !found {
		return err
	}
	orig, task, at := rf.orig, rf.task, rf.at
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
