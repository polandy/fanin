package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Explore run statuses.
const (
	ExploreRunRunning  = "running"
	ExploreRunFinished = "finished"
	ExploreRunErrored  = "errored"
)

// Explore finding statuses (SCENARIOS EX-11, EX-12, EX-14).
const (
	FindingNew       = "new"
	FindingConfirmed = "confirmed"
	FindingIgnored   = "ignored"
)

// ExploreRun is one explore run of a project (SCENARIOS EX-24).
type ExploreRun struct {
	ID          int64
	Project     string
	Started     time.Time
	Finished    time.Time // zero while running
	Status      string
	Seed        string
	ToolVersion string
	Duration    time.Duration
	ExitReason  string
	ArtifactDir string
}

// ExploreFinding is one finding of a project, unique by fingerprint (SCENARIOS EX-11).
type ExploreFinding struct {
	ID          int64
	Project     string
	RunID       int64 // the run that first saw it
	LastRunID   int64
	Property    string
	Fingerprint string
	TracePath   string
	Screenshots []string
	ReproCmd    string
	Status      string
	TaskID      model.TaskID
	FirstSeen   time.Time
	LastSeen    time.Time
	SeenCount   int
}

const exploreRunCols = `id, project, started_at, finished_at, status, seed, tool_version, duration_ns, exit_reason, artifact_dir`

const exploreFindingCols = `id, project, run_id, last_run_id, property, fingerprint, trace_path, screenshots, repro_cmd,
	status, task_id, first_seen, last_seen, seen_count`

// StartExploreRun records a running run started now and returns its id.
func (t *Tx) StartExploreRun(ctx context.Context, r ExploreRun) (int64, error) {
	if r.Project == "" {
		return 0, fmt.Errorf("%w: explore run without a project; set the project", ErrInvalid)
	}
	res, err := t.tx.ExecContext(ctx, `INSERT INTO explore_runs (project, started_at, status, seed, tool_version,
		artifact_dir) VALUES (?, ?, ?, ?, ?, ?)`, r.Project, toDB(t.now), ExploreRunRunning, r.Seed, r.ToolVersion,
		r.ArtifactDir)
	if err != nil {
		return 0, fmt.Errorf("store: start the explore run of %s: %w", r.Project, err)
	}
	return res.LastInsertId()
}

// FinishExploreRun ends a running run as finished or errored with its exit reason; any other status or a run that
// is not running is an error.
func (t *Tx) FinishExploreRun(ctx context.Context, id int64, status, exitReason string) error {
	if status != ExploreRunFinished && status != ExploreRunErrored {
		return fmt.Errorf("%w: explore run %d finished as %q; use %q or %q", ErrInvalid, id, status, ExploreRunFinished,
			ExploreRunErrored)
	}
	res, err := t.tx.ExecContext(ctx, `UPDATE explore_runs SET status = ?, exit_reason = ?, finished_at = ?,
		duration_ns = ? - started_at WHERE id = ? AND status = ?`, status, exitReason, toDB(t.now), toDB(t.now), id,
		ExploreRunRunning)
	if err != nil {
		return fmt.Errorf("store: finish explore run %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: explore run %d is unknown or no longer running; read it with LastExploreRun", ErrNotFound, id)
	}
	return nil
}

// UpsertExploreFinding records f by (project, fingerprint): a new one is stored as new, a known one keeps its
// first_seen, status, task and trace and gets last_seen, last_run_id and seen_count updated. created tells which.
func (t *Tx) UpsertExploreFinding(ctx context.Context, f ExploreFinding) (_ ExploreFinding, created bool, err error) {
	if f.Project == "" || f.Fingerprint == "" || f.RunID == 0 {
		return ExploreFinding{}, false, fmt.Errorf("%w: explore finding project %q fingerprint %q run %d; set all three",
			ErrInvalid, f.Project, f.Fingerprint, f.RunID)
	}
	shots, err := json.Marshal(append([]string{}, f.Screenshots...))
	if err != nil {
		return ExploreFinding{}, false, fmt.Errorf("store: encode the screenshots of %s: %w", f.Fingerprint, err)
	}
	now := toDB(t.now)
	_, err = t.tx.ExecContext(ctx, `INSERT INTO explore_findings (project, run_id, last_run_id, property, fingerprint,
		trace_path, screenshots, repro_cmd, status, first_seen, last_seen) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (project, fingerprint) DO UPDATE SET last_seen = excluded.last_seen,
		last_run_id = excluded.last_run_id, seen_count = seen_count + 1`, f.Project, f.RunID, f.RunID, f.Property,
		f.Fingerprint, f.TracePath, string(shots), f.ReproCmd, FindingNew, now, now)
	if err != nil {
		return ExploreFinding{}, false, fmt.Errorf("store: record finding %s of %s: %w", f.Fingerprint, f.Project, err)
	}
	got, err := scanExploreFinding(t.tx.QueryRowContext(ctx, `SELECT `+exploreFindingCols+` FROM explore_findings
		WHERE project = ? AND fingerprint = ?`, f.Project, f.Fingerprint))
	if err != nil {
		return ExploreFinding{}, false, fmt.Errorf("store: read finding %s of %s: %w", f.Fingerprint, f.Project, err)
	}
	return got, got.SeenCount == 1, nil
}

// SetFindingTask records the intake task created for a finding.
func (t *Tx) SetFindingTask(ctx context.Context, project, fingerprint string, id model.TaskID) error {
	return t.updateFinding(ctx, project, fingerprint, `task_id = ?`, string(id))
}

// SetFindingStatus sets a finding's status to new, confirmed or ignored.
func (t *Tx) SetFindingStatus(ctx context.Context, project, fingerprint, status string) error {
	if !slices.Contains([]string{FindingNew, FindingConfirmed, FindingIgnored}, status) {
		return fmt.Errorf("%w: finding status %q; use %q, %q or %q", ErrInvalid, status, FindingNew, FindingConfirmed,
			FindingIgnored)
	}
	return t.updateFinding(ctx, project, fingerprint, `status = ?`, status)
}

func (t *Tx) updateFinding(ctx context.Context, project, fingerprint, set string, arg any) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE explore_findings SET `+set+` WHERE project = ? AND fingerprint = ?`, arg,
		project, fingerprint)
	if err != nil {
		return fmt.Errorf("store: update finding %s of %s: %w", fingerprint, project, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: finding %s of project %s; list them with ListFindings", ErrNotFound, fingerprint, project)
	}
	return nil
}

// LastExploreRun reads the newest run of project; none is ErrNotFound.
func (s *Store) LastExploreRun(ctx context.Context, project string) (ExploreRun, error) {
	var (
		r                    ExploreRun
		started, finished, d int64
	)
	err := s.db.QueryRowContext(ctx, `SELECT `+exploreRunCols+` FROM explore_runs WHERE project = ? ORDER BY id DESC
		LIMIT 1`, project).Scan(&r.ID, &r.Project, &started, &finished, &r.Status, &r.Seed, &r.ToolVersion, &d,
		&r.ExitReason, &r.ArtifactDir)
	if errors.Is(err, sql.ErrNoRows) {
		return ExploreRun{}, fmt.Errorf("%w: no explore run of project %s", ErrNotFound, project)
	}
	if err != nil {
		return ExploreRun{}, fmt.Errorf("store: read the last explore run of %s: %w", project, err)
	}
	r.Started, r.Finished, r.Duration = fromDB(started), fromDB(finished), time.Duration(d)
	return r, nil
}

// ListFindings reads the findings of project, last seen first.
func (s *Store) ListFindings(ctx context.Context, project string) ([]ExploreFinding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+exploreFindingCols+` FROM explore_findings WHERE project = ?
		ORDER BY last_seen DESC, id`, project)
	if err != nil {
		return nil, fmt.Errorf("store: list the findings of %s: %w", project, err)
	}
	out, err := scanAll(rows, func(sc scanner) (ExploreFinding, error) { return scanExploreFinding(sc) })
	if err != nil {
		return nil, fmt.Errorf("store: read the findings of %s: %w", project, err)
	}
	return out, nil
}

func scanExploreFinding(sc scanner) (ExploreFinding, error) {
	var (
		f           ExploreFinding
		shots, task string
		first, last int64
	)
	if err := sc.Scan(&f.ID, &f.Project, &f.RunID, &f.LastRunID, &f.Property, &f.Fingerprint, &f.TracePath, &shots,
		&f.ReproCmd, &f.Status, &task, &first, &last, &f.SeenCount); err != nil {
		return ExploreFinding{}, err
	}
	if err := json.Unmarshal([]byte(shots), &f.Screenshots); err != nil {
		return ExploreFinding{}, fmt.Errorf("screenshots of finding %d: %w", f.ID, err)
	}
	if len(f.Screenshots) == 0 {
		f.Screenshots = nil
	}
	f.TaskID, f.FirstSeen, f.LastSeen = model.TaskID(task), fromDB(first), fromDB(last)
	return f, nil
}
