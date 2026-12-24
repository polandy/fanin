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
	rows, err := q.QueryContext(ctx, `SELECT c.name, r.finished_at FROM ci_runs r JOIN ci_heads h ON h.id = r.head_id
		JOIN ci_checks c ON c.id = r.check_id WHERE h.project = ? AND h.head = ?`, obs.Project, obs.Head)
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

// newCIRuns is the runs of obs inside the detail window that are not stored yet.
func newCIRuns(obs model.CIObservation, known map[ciKey]bool, now time.Time) []model.CIRun {
	detail := toDB(model.CIDetailCutoff(now))
	var out []model.CIRun
	for _, r := range obs.Runs {
		if f := toDB(r.FinishedAt); f >= detail && !known[ciKey{r.Check, f}] {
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
	now := s.clock.Now()
	if len(newCIRuns(obs, known, now)) > 0 {
		return true, nil
	}
	_, found, err := findRevert(ctx, s.db, obs, now)
	return found, err
}

// RecordCI stores what one gate read saw on a PR head: each completed run once, the flake mark of a green run that
// followed a red one on the same head, and a revert PR tied to the merge it undoes. It reads the stored keys of the
// head first and writes only what is new. In the same transaction it folds the runs before model.CIDetailCutoff into
// ci_daily; the retention prune is Store.PruneCI (SCENARIOS CI-1 to CI-5).
func (t *Tx) RecordCI(ctx context.Context, obs model.CIObservation) error {
	if err := checkCIObservation(obs); err != nil {
		return err
	}
	if err := t.foldCI(ctx, toDB(model.CIDetailCutoff(t.now))); err != nil {
		return err
	}
	known, err := knownCIRuns(ctx, t.tx, obs)
	if err != nil {
		return err
	}
	var headID int64
	for _, r := range newCIRuns(obs, known, t.now) {
		if headID == 0 {
			id, err := t.ciHead(ctx, obs)
			if err != nil {
				return err
			}
			headID = id
		}
		if err := t.recordRun(ctx, obs, headID, r); err != nil {
			return err
		}
	}
	return t.recordRevert(ctx, obs)
}

// PruneCI deletes the daily CI counts and reverts past model.CIRetention; the daily retention pass calls it (SCENARIOS
// CI-5).
func (s *Store) PruneCI(ctx context.Context) error {
	cutoff := s.clock.Now().Add(-model.CIRetention)
	return s.inTx(ctx, named("PruneCI"), nil, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM ci_daily WHERE day < ?`, toDB(cutoff.Truncate(model.Day))); err != nil {
			return fmt.Errorf("store: prune daily CI counts: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM ci_reverts WHERE seen_at < ?`, toDB(cutoff)); err != nil {
			return fmt.Errorf("store: prune CI reverts: %w", err)
		}
		return nil
	})
}

// ciFoldSQL adds the runs finished before the cutoff to their day's counts. Arguments: model.Day in ns, cutoff.
const ciFoldSQL = `INSERT INTO ci_daily (day, project, check_id, conclusion, reason, runs, flakes, duration_sum_ns)
	SELECT r.finished_at - r.finished_at % ?1, h.project, r.check_id, r.conclusion, r.reason, COUNT(*), SUM(r.flake != 0),
		SUM(r.duration_ns)
	FROM ci_runs r JOIN ci_heads h ON h.id = r.head_id WHERE r.finished_at < ?2 GROUP BY 1, 2, 3, 4, 5
	ON CONFLICT (day, project, check_id, conclusion, reason) DO UPDATE SET runs = runs + excluded.runs,
		flakes = flakes + excluded.flakes, duration_sum_ns = duration_sum_ns + excluded.duration_sum_ns`

// foldCI moves the runs finished before cutoff into ci_daily and deletes them and the heads left without runs.
func (t *Tx) foldCI(ctx context.Context, cutoff int64) error {
	var n int
	if err := t.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM ci_runs WHERE finished_at < ? LIMIT 1)`,
		cutoff).Scan(&n); err != nil {
		return fmt.Errorf("store: find CI runs to fold: %w", err)
	}
	if n == 0 {
		return nil
	}
	if _, err := t.tx.ExecContext(ctx, ciFoldSQL, int64(model.Day), cutoff); err != nil {
		return fmt.Errorf("store: fold CI runs into daily counts: %w", err)
	}
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM ci_runs WHERE finished_at < ?`, cutoff); err != nil {
		return fmt.Errorf("store: delete folded CI runs: %w", err)
	}
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM ci_heads WHERE NOT EXISTS
		(SELECT 1 FROM ci_runs WHERE ci_runs.head_id = ci_heads.id)`); err != nil {
		return fmt.Errorf("store: delete CI heads without runs: %w", err)
	}
	return nil
}

// ciHead is the id of the observation's head, inserted on first sight.
func (t *Tx) ciHead(ctx context.Context, obs model.CIObservation) (int64, error) {
	return ciHeadID(ctx, t.tx, obs.Project, string(obs.TaskID), obs.PR, obs.Head, string(model.CIBranchPR))
}

func ciHeadID(ctx context.Context, tx *sql.Tx, project, taskID string, pr int, head, branch string) (int64, error) {
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO ci_heads (project, task_id, pr, head, branch)
		VALUES (?, ?, ?, ?, ?)`, project, taskID, pr, head, branch); err != nil {
		return 0, fmt.Errorf("store: record CI head %s of %s#%d: %w", head, project, pr, err)
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM ci_heads WHERE project = ? AND head = ?`, project, head).
		Scan(&id); err != nil {
		return 0, fmt.Errorf("store: read CI head %s of %s#%d: %w", head, project, pr, err)
	}
	return id, nil
}

func ciCheckID(ctx context.Context, tx *sql.Tx, name string) (int64, error) {
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO ci_checks (name) VALUES (?)`, name); err != nil {
		return 0, fmt.Errorf("store: record CI check %q: %w", name, err)
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM ci_checks WHERE name = ?`, name).Scan(&id); err != nil {
		return 0, fmt.Errorf("store: read CI check %q: %w", name, err)
	}
	return id, nil
}

func (t *Tx) recordRun(ctx context.Context, obs model.CIObservation, headID int64, r model.CIRun) error {
	concl, err := model.CIConclusionCode(r.Conclusion)
	if err != nil {
		return fmt.Errorf("%w: CI run %s of %s#%d: %w", ErrInvalid, r.Check, obs.Project, obs.PR, err)
	}
	reason, err := model.CIReasonCode(r.Reason)
	if err != nil {
		return fmt.Errorf("%w: CI run %s of %s#%d: %w", ErrInvalid, r.Check, obs.Project, obs.PR, err)
	}
	checkID, err := ciCheckID(ctx, t.tx, r.Check)
	if err != nil {
		return err
	}
	res, err := t.tx.ExecContext(ctx, `INSERT OR IGNORE INTO ci_runs (head_id, check_id, finished_at, started_at,
		duration_ns, conclusion, reason) VALUES (?, ?, ?, ?, ?, ?, ?)`, headID, checkID, toDB(r.FinishedAt),
		toDB(r.StartedAt), int64(r.Duration), concl, reason)
	if err != nil {
		return fmt.Errorf("store: record CI run %s of %s#%d: %w", r.Check, obs.Project, obs.PR, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	var q string
	switch r.Conclusion {
	case model.CIConclusionSuccess:
		q = `UPDATE ci_runs SET flake = 1 WHERE head_id = ?1 AND check_id = ?2 AND finished_at = ?3
			AND EXISTS (SELECT 1 FROM ci_runs f WHERE f.head_id = ?1 AND f.check_id = ?2 AND f.conclusion = ?4
				AND f.finished_at < ?3)`
	case model.CIConclusionFailure:
		q = `UPDATE ci_runs SET flake = 1 WHERE head_id = ?1 AND check_id = ?2 AND finished_at > ?3 AND conclusion = ?4`
	default:
		return nil
	}
	other := model.CIConclusionFailure
	if r.Conclusion == model.CIConclusionFailure {
		other = model.CIConclusionSuccess
	}
	otherCode, err := model.CIConclusionCode(other)
	if err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, q, headID, checkID, toDB(r.FinishedAt), otherCode); err != nil {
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
	err := q.QueryRowContext(ctx, `SELECT e.task_id, e.at FROM events e WHERE e.type_id = `+typeID+`
		AND e.project_id = `+projectID+` AND e.detail LIKE ? AND e.at <= ? AND e.at >= ? ORDER BY e.seq DESC LIMIT 1`,
		string(model.EventMerged), obs.Project, "%#"+strconv.Itoa(orig),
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
	if _, err := t.tx.ExecContext(ctx, `INSERT OR IGNORE INTO ci_reverts (project, pr, task_id, reverted_pr,
		reverted_task, merged_at, seen_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, obs.Project, obs.PR, string(obs.TaskID), rf.orig,
		rf.task, rf.at, toDB(t.now)); err != nil {
		return fmt.Errorf("store: record revert %s#%d: %w", obs.Project, obs.PR, err)
	}
	return nil
}

// CIRuns returns the single CI runs of a project still in the detail window, oldest finish first.
func (s *Store) CIRuns(ctx context.Context, project string) ([]model.CIRun, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT h.project, h.task_id, h.pr, h.head, c.name, r.conclusion, r.reason,
		h.branch, r.started_at, r.finished_at, r.duration_ns, r.flake FROM ci_runs r JOIN ci_heads h ON h.id = r.head_id
		JOIN ci_checks c ON c.id = r.check_id WHERE h.project = ? ORDER BY r.finished_at, h.id, c.name`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read CI runs of %s: %w", project, err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.CIRun, error) {
		var r model.CIRun
		var task, branch string
		var concl, reason int
		var started, finished, dur, flake int64
		if err := sc.Scan(&r.Project, &task, &r.PR, &r.Head, &r.Check, &concl, &reason, &branch, &started,
			&finished, &dur, &flake); err != nil {
			return r, err
		}
		var err error
		if r.Conclusion, r.Reason, err = ciCodes(concl, reason); err != nil {
			return r, err
		}
		r.TaskID, r.Branch = model.TaskID(task), model.CIBranch(branch)
		r.StartedAt, r.FinishedAt, r.Duration, r.Flake = fromDB(started), fromDB(finished), time.Duration(dur), flake != 0
		return r, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: read CI runs of %s: %w", project, err)
	}
	return out, nil
}

// CIDaily returns the daily CI counts of a project, oldest day first.
func (s *Store) CIDaily(ctx context.Context, project string) ([]model.CIDay, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.day, d.project, c.name, d.conclusion, d.reason, d.runs, d.flakes,
		d.duration_sum_ns FROM ci_daily d JOIN ci_checks c ON c.id = d.check_id WHERE d.project = ?
		ORDER BY d.day, c.name, d.conclusion, d.reason`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read daily CI counts of %s: %w", project, err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.CIDay, error) {
		var d model.CIDay
		var day, dur int64
		var concl, reason int
		if err := sc.Scan(&day, &d.Project, &d.Check, &concl, &reason, &d.Runs, &d.Flakes, &dur); err != nil {
			return d, err
		}
		var err error
		if d.Conclusion, d.Reason, err = ciCodes(concl, reason); err != nil {
			return d, err
		}
		d.Day, d.DurationSum = fromDB(day), time.Duration(dur)
		return d, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: read daily CI counts of %s: %w", project, err)
	}
	return out, nil
}

// ciCodes maps the stored conclusion and reason codes; an unknown code is an error.
func ciCodes(concl, reason int) (model.CIConclusion, model.CIReason, error) {
	c, err := model.CIConclusionOf(concl)
	if err != nil {
		return "", "", err
	}
	r, err := model.CIReasonOf(reason)
	return c, r, err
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
