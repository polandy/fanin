package store

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// pauseConsumedDetail is the log line of a pause that stopped the project before its next worker.
const pauseConsumedDetail = "stopped on request"

// ResumeAutoDetail is the detail of the project_resumed event an expired pause appends (see SCENARIOS FP-13).
const ResumeAutoDetail = "auto"

// Pause is the pause flag of one project: when it was requested, when it ends by itself (zero: never) and whether
// a worker start consumed it.
type Pause struct {
	Project     string
	RequestedAt time.Time
	ResumeAt    time.Time
	Consumed    bool
}

// RequestPause sets the pause flag of project and appends project_paused. ok is false, and nothing is written,
// when the flag is already set (see SCENARIOS FP-2, CH-3).
func (t *Tx) RequestPause(ctx context.Context, project string) (ok bool, err error) {
	return t.RequestPauseUntil(ctx, project, time.Time{})
}

// RequestPauseFor is RequestPauseUntil with the deadline span after the store's now; a span of zero or less is refused.
func (t *Tx) RequestPauseFor(ctx context.Context, project string, span time.Duration) (ok bool, err error) {
	if span <= 0 {
		return false, fmt.Errorf("%w: pause of %q for %s; give a duration above zero, e.g. 2h", ErrInvalid, project, span)
	}
	return t.RequestPauseUntil(ctx, project, t.now.Add(span))
}

// RequestPauseUntil is RequestPause with a deadline: the scheduler resumes the project at until. A zero until
// pauses with no end; one that is not after now is refused (see SCENARIOS FP-13).
func (t *Tx) RequestPauseUntil(ctx context.Context, project string, until time.Time) (ok bool, err error) {
	if project == "" {
		return false, fmt.Errorf("%w: pause without a project; name the project", ErrInvalid)
	}
	if !until.IsZero() && !until.After(t.now) {
		return false, fmt.Errorf("%w: pause of %q ends at %s, not after now (%s); give a later time", ErrInvalid,
			project, until.UTC().Format(time.RFC3339), t.now.UTC().Format(time.RFC3339))
	}
	var resumeAt any
	if !until.IsZero() {
		resumeAt = toDB(until)
	}
	res, err := t.tx.ExecContext(ctx, `INSERT INTO project_pauses (project, requested_at, resume_at) VALUES (?, ?, ?)
		ON CONFLICT (project) DO NOTHING`, project, toDB(t.now), resumeAt)
	if err != nil {
		return false, fmt.Errorf("store: pause project %q: %w", project, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, rowsErr(err, "pause project", project)
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventProjectPaused, Project: project, Detail: "pause requested"})
	return err == nil, err
}

// Resume clears the pause flag of project, if set, and appends project_resumed: the project runs workers again.
func (t *Tx) Resume(ctx context.Context, project string) error {
	if project == "" {
		return fmt.Errorf("%w: resume without a project; name the project", ErrInvalid)
	}
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM project_pauses WHERE project = ?`, project); err != nil {
		return fmt.Errorf("store: resume project %q: %w", project, err)
	}
	_, err := t.AppendEvent(ctx, model.Event{Type: model.EventProjectResumed, Project: project, Detail: "resumed"})
	return err
}

// AutoResume is Resume for a pause that reached its deadline: project_resumed carries ResumeAutoDetail.
func (t *Tx) AutoResume(ctx context.Context, project string) error {
	if project == "" {
		return fmt.Errorf("%w: resume without a project; name the project", ErrInvalid)
	}
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM project_pauses WHERE project = ?`, project); err != nil {
		return fmt.Errorf("store: auto-resume project %q: %w", project, err)
	}
	_, err := t.AppendEvent(ctx, model.Event{Type: model.EventProjectResumed, Project: project, Detail: ResumeAutoDetail})
	return err
}

// ConsumePause is called before the next worker of project starts. When the pause flag is pending it marks it
// consumed (the project stays stopped until Resume, also across a restart), appends pause_consumed and returns
// true: the worker does not start (see SCENARIOS FP-2, CH-3).
func (t *Tx) ConsumePause(ctx context.Context, project string) (bool, error) {
	res, err := t.tx.ExecContext(ctx, `UPDATE project_pauses SET consumed_at = ?
		WHERE project = ? AND consumed_at IS NULL`, toDB(t.now), project)
	if err != nil {
		return false, fmt.Errorf("store: consume the pause of project %q: %w", project, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, rowsErr(err, "consume the pause of project", project)
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventPauseConsumed, Project: project,
		Detail: pauseConsumedDetail})
	return err == nil, err
}

// Pauses lists every pause flag, requested or consumed, by project.
func (s *Store) Pauses(ctx context.Context) ([]Pause, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project, requested_at, resume_at, consumed_at FROM project_pauses
		ORDER BY project`)
	if err != nil {
		return nil, fmt.Errorf("store: read the pauses: %w", err)
	}
	out, err := scanAll(rows, func(r scanner) (Pause, error) {
		var (
			p                  Pause
			req                int64
			resume, consumedAt *int64
		)
		if err := r.Scan(&p.Project, &req, &resume, &consumedAt); err != nil {
			return p, err
		}
		p.RequestedAt, p.Consumed = fromDB(req), consumedAt != nil
		if resume != nil {
			p.ResumeAt = fromDB(*resume)
		}
		return p, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the pauses: %w", err)
	}
	return out, nil
}

// DuePauses lists the projects whose pause ends at or before now.
func (s *Store) DuePauses(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project FROM project_pauses
		WHERE resume_at IS NOT NULL AND resume_at <= ? ORDER BY project`, toDB(now))
	if err != nil {
		return nil, fmt.Errorf("store: read the expired pauses: %w", err)
	}
	out, err := scanAll(rows, func(r scanner) (string, error) {
		var p string
		return p, r.Scan(&p)
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the expired pauses: %w", err)
	}
	return out, nil
}

// Stopped lists the projects whose pause a worker start consumed and no Resume cleared yet.
func (s *Store) Stopped(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project FROM project_pauses WHERE consumed_at IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("store: read the stopped projects: %w", err)
	}
	out, err := scanAll(rows, func(r scanner) (string, error) {
		var p string
		return p, r.Scan(&p)
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the stopped projects: %w", err)
	}
	return out, nil
}

// PausedProjects lists the projects with a pause flag, requested or consumed, that no Resume cleared yet.
func (s *Store) PausedProjects(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project FROM project_pauses ORDER BY project`)
	if err != nil {
		return nil, fmt.Errorf("store: read the paused projects: %w", err)
	}
	out, err := scanAll(rows, func(r scanner) (string, error) {
		var p string
		return p, r.Scan(&p)
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the paused projects: %w", err)
	}
	return out, nil
}

// Paused reports whether project has a pause flag that no worker start consumed yet.
func (s *Store) Paused(ctx context.Context, project string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM project_pauses
		WHERE project = ? AND consumed_at IS NULL`, project).
		Scan(&n); err != nil {
		return false, fmt.Errorf("store: read the pause of project %q: %w", project, err)
	}
	return n > 0, nil
}

// rowsErr wraps a failed RowsAffected; nil when there was none (no row changed).
func rowsErr(err error, what, project string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("store: %s %q: %w", what, project, err)
}
