package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// ErrLeaseHeld is returned when a task already holds a lease of the asked kind, live or expired.
var ErrLeaseHeld = errors.New("store: activity lease held")

// LeaseRequest asks for the lease of one background activity of a task (see SCENARIOS WD-9).
type LeaseRequest struct {
	Project string
	TaskID  model.TaskID
	Kind    model.LeaseKind
	// Subject names what the activity works on, e.g. a PR head.
	Subject string
	// Term is how long the activity may run before its lease expires.
	Term time.Duration
	// Result is the file the activity leaves when it ends, read by the next start; empty for none.
	Result string
}

func (r LeaseRequest) validate() error {
	if _, err := model.ParseLeaseKind(string(r.Kind)); err != nil {
		return fmt.Errorf("%w: lease of task %q: %w", ErrInvalid, r.TaskID, err)
	}
	if r.Project == "" || r.TaskID == "" || r.Term <= 0 {
		return fmt.Errorf("%w: %s lease project %q task %q term %s; set all three, term above 0",
			ErrInvalid, r.Kind, r.Project, r.TaskID, r.Term)
	}
	return nil
}

// Lease is a taken activity lease; Token tells this take apart from a later one of the same task and kind.
type Lease struct {
	Project   string
	TaskID    model.TaskID
	Kind      model.LeaseKind
	Token     string
	Subject   string
	TakenAt   time.Time
	ExpiresAt time.Time
	// Result is the activity's result file; empty for none.
	Result string
}

// Expired reports whether the lease's term has run out at now.
func (l Lease) Expired(now time.Time) bool { return !now.Before(l.ExpiresAt) }

const leaseColumns = `project, task_id, kind, token, subject, taken_at, expires_at, result`

// TakeLease stores a lease of req.Kind for the task until now+req.Term; any stored lease of that task and kind,
// even an expired one, is ErrLeaseHeld until it ends.
func (s *Store) TakeLease(ctx context.Context, req LeaseRequest) (Lease, error) {
	if err := req.validate(); err != nil {
		return Lease{}, err
	}
	now := s.clock.Now()
	l := Lease{Project: req.Project, TaskID: req.TaskID, Kind: req.Kind, Token: rand.Text(), Subject: req.Subject,
		TakenAt: now, ExpiresAt: now.Add(req.Term), Result: req.Result}
	p := s.phaser()
	var (
		mv  phaseMove
		bad bool
	)
	err := s.inTx(ctx, named("TakeLease"), func(tx *sql.Tx) error {
		var token string
		err := tx.QueryRowContext(ctx, `SELECT token FROM leases WHERE task_id = ? AND kind = ?`,
			string(req.TaskID), string(req.Kind)).Scan(&token)
		switch {
		case err == nil:
			return fmt.Errorf("%w: %s lease of task %s; end it or wait for the reconciler", ErrLeaseHeld, req.Kind,
				req.TaskID)
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("store: read %s lease of task %s: %w", req.Kind, req.TaskID, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO leases (`+leaseColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			l.Project, string(l.TaskID), string(l.Kind), l.Token, model.CapField(l.Subject), toDB(l.TakenAt),
			toDB(l.ExpiresAt), l.Result); err != nil {
			return fmt.Errorf("store: take %s lease of task %s: %w", req.Kind, req.TaskID, err)
		}
		if p == nil {
			return nil
		}
		var err2 error
		mv, bad, err2 = syncPhase(ctx, tx, p, req.TaskID)
		return err2
	})
	if err != nil {
		return Lease{}, err
	}
	if bad {
		reportPhases(ctx, p, []phaseMove{mv})
	}
	return l, nil
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func endLease(ctx context.Context, db execer, l Lease) (bool, error) {
	res, err := db.ExecContext(ctx, `DELETE FROM leases WHERE task_id = ? AND kind = ? AND token = ?`,
		string(l.TaskID), string(l.Kind), l.Token)
	if err != nil {
		return false, fmt.Errorf("store: end %s lease of task %s: %w", l.Kind, l.TaskID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: end %s lease of task %s: %w", l.Kind, l.TaskID, err)
	}
	return n > 0, nil
}

// EndLease deletes the lease if its token still holds it; false means it was ended or replaced before.
func (s *Store) EndLease(ctx context.Context, l Lease) (bool, error) {
	if s.phaser() == nil {
		return endLease(ctx, s.db, l)
	}
	var ended bool
	err := s.phaseTx(ctx, func(tx *sql.Tx) ([]model.TaskID, error) {
		var err error
		ended, err = endLease(ctx, tx, l)
		return []model.TaskID{l.TaskID}, err
	})
	return ended && err == nil, err
}

// EndLease deletes the lease inside the transaction; false means it was ended or replaced before.
func (t *Tx) EndLease(ctx context.Context, l Lease) (bool, error) {
	t.touch(l.TaskID)
	return endLease(ctx, t.tx, l)
}

// HasLease reports whether the task holds a lease of kind, live or expired.
func (s *Store) HasLease(ctx context.Context, id model.TaskID, kind model.LeaseKind) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM leases WHERE task_id = ? AND kind = ?`,
		string(id), string(kind)).Scan(&n); err != nil {
		return false, fmt.Errorf("store: read %s lease of task %s: %w", kind, id, err)
	}
	return n > 0, nil
}

// Leases returns every stored lease, oldest first; an unknown kind is ErrCorrupt.
func (s *Store) Leases(ctx context.Context) ([]Lease, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+leaseColumns+` FROM leases ORDER BY taken_at, task_id, kind`)
	if err != nil {
		return nil, fmt.Errorf("store: read leases: %w", err)
	}
	return scanAll(rows, scanLease)
}

func scanLease(sc scanner) (Lease, error) {
	var (
		l              Lease
		id, kind       string
		taken, expires int64
	)
	if err := sc.Scan(&l.Project, &id, &kind, &l.Token, &l.Subject, &taken, &expires, &l.Result); err != nil {
		return Lease{}, err
	}
	l.TaskID, l.TakenAt, l.ExpiresAt = model.TaskID(id), fromDB(taken), fromDB(expires)
	var err error
	if l.Kind, err = model.ParseLeaseKind(kind); err != nil {
		return Lease{}, corrupt("lease of task", id, err)
	}
	return l, nil
}

// DropLeases deletes every lease of project, as a restart does for the activities of the process before it, and
// returns how many it deleted.
func (s *Store) DropLeases(ctx context.Context, project string) (int64, error) {
	p := s.phaser()
	if p == nil {
		res, err := s.exec(ctx, "DropLeases", `DELETE FROM leases WHERE project = ?`, project)
		if err != nil {
			return 0, fmt.Errorf("store: drop leases of project %q: %w", project, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("store: drop leases of project %q: %w", project, err)
		}
		return n, nil
	}
	var (
		n   int64
		bad []phaseMove
	)
	err := s.inTx(ctx, named("DropLeases"), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `DELETE FROM leases WHERE project = ? RETURNING task_id`, project)
		if err != nil {
			return fmt.Errorf("store: drop leases of project %q: %w", project, err)
		}
		ids, err := scanAll(rows, scanTaskID)
		if err != nil {
			return fmt.Errorf("store: drop leases of project %q: %w", project, err)
		}
		n = int64(len(ids))
		bad, err = syncPhasesOf(ctx, tx, p, ids)
		return err
	})
	if err != nil {
		return 0, err
	}
	reportPhases(ctx, p, bad)
	return n, nil
}
