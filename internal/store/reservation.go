package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// ReserveNumber records the lowest number above above that no task holds in project's series for task id and returns
// it: max(main, reserved)+1, or a number a canceled task released (SCENARIOS CH-48, CH-49, CH-50).
func (t *Tx) ReserveNumber(ctx context.Context, project, series string, id model.TaskID, above int) (int, error) {
	if project == "" || series == "" {
		return 0, fmt.Errorf("%w: reservation of project %q series %q; name both", ErrInvalid, project, series)
	}
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return 0, err
	}
	rows, err := t.tx.QueryContext(ctx, `SELECT number FROM number_reservations
		WHERE project = ? AND series = ? AND number > ? ORDER BY number`, project, series, above)
	taken, err := scanNumbers(rows, err)
	if err != nil {
		return 0, fmt.Errorf("store: read the reserved numbers of %s series %s: %w", project, series, err)
	}
	n := above + 1
	for _, v := range taken {
		if v != n {
			break
		}
		n++
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO number_reservations (project, series, number, task_id, created_at)
		VALUES (?, ?, ?, ?, ?)`, project, series, n, string(id), toDB(t.now)); err != nil {
		return 0, fmt.Errorf("store: reserve number %d of %s series %s for task %q: %w", n, project, series, id, err)
	}
	return n, nil
}

// Claim is the answer to a task that asks for a number of a series.
type Claim struct {
	Number int
	// Held is a number the task had before the call.
	Held bool
	// Numbers are all the task holds in the series, ascending.
	Numbers []int
}

// ClaimNumber answers the lowest number above above that task id already holds in project's series; with none, or
// with further, it reserves one like ReserveNumber (SCENARIOS CH-102 to CH-105).
func (t *Tx) ClaimNumber(ctx context.Context, project, series string, id model.TaskID, above int, further bool) (Claim, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT number FROM number_reservations
		WHERE project = ? AND series = ? AND task_id = ? ORDER BY number`, project, series, string(id))
	held, err := scanNumbers(rows, err)
	if err != nil {
		return Claim{}, fmt.Errorf("store: read the numbers task %q holds of %s series %s: %w", id, project, series, err)
	}
	if !further {
		if i := slices.IndexFunc(held, func(n int) bool { return n > above }); i >= 0 {
			return Claim{Number: held[i], Held: true, Numbers: held}, nil
		}
	}
	n, err := t.ReserveNumber(ctx, project, series, id, above)
	if err != nil {
		return Claim{}, err
	}
	held = append(held, n)
	slices.Sort(held)
	return Claim{Number: n, Numbers: held}, nil
}

// releaseNumbers drops every number task id holds; a task that ends done or canceled gives its numbers back.
func (t *Tx) releaseNumbers(ctx context.Context, id model.TaskID) error {
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM number_reservations WHERE task_id = ?`, string(id)); err != nil {
		return fmt.Errorf("store: release the reserved numbers of task %q: %w", id, err)
	}
	return nil
}

// Reservations returns the numbers task id holds, by series pattern, each list ascending.
func (s *Store) Reservations(ctx context.Context, id model.TaskID) (map[string][]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT series, number FROM number_reservations WHERE task_id = ?
		ORDER BY series, number`, string(id))
	return scanReservations(rows, err, string(id))
}

// PRReservations returns the open task of project whose PR is pr and the numbers it holds; "" for a PR of no open
// task (SCENARIOS CH-51).
func (s *Store) PRReservations(ctx context.Context, project string, pr int) (model.TaskID, map[string][]int, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT t.id FROM tasks t WHERE t.project = ?
		AND t.state NOT IN (?, ?, ?) AND (t.pr = ? OR EXISTS (SELECT 1 FROM runs r WHERE r.task_id = t.id
			AND json_valid(r.result) AND json_extract(r.result, '$.PR') = ?))
		ORDER BY t.created_at DESC LIMIT 1`, project, string(model.TaskDone), string(model.TaskCanceled),
		string(model.TaskBacklog), pr, pr).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("store: read the task of %s PR #%d: %w", project, pr, err)
	}
	got, err := s.Reservations(ctx, model.TaskID(id))
	return model.TaskID(id), got, err
}

// Reservation is one number of a series and the task that holds it.
type Reservation struct {
	Number int
	Task   model.TaskID
}

const seriesHoldersSQL = `SELECT number, task_id FROM number_reservations WHERE project = ? AND series = ?
	ORDER BY number`

// SeriesReservations lists every number held in project's series, ascending (SCENARIOS CH-71, CH-74).
func (s *Store) SeriesReservations(ctx context.Context, project, series string) ([]Reservation, error) {
	rows, err := s.db.QueryContext(ctx, seriesHoldersSQL, project, series)
	return scanHolders(rows, err, project, series)
}

// SeriesReservations is Store.SeriesReservations inside the transaction.
func (t *Tx) SeriesReservations(ctx context.Context, project, series string) ([]Reservation, error) {
	rows, err := t.tx.QueryContext(ctx, seriesHoldersSQL, project, series)
	return scanHolders(rows, err, project, series)
}

// MoveReservation gives the holder of number from in project's series the number to instead; a free from is
// ErrNotFound and a held to fails on the primary key (SCENARIOS CH-74).
func (t *Tx) MoveReservation(ctx context.Context, project, series string, from, to int) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE number_reservations SET number = ? WHERE project = ? AND series = ?
		AND number = ?`, to, project, series, from)
	if err != nil {
		return fmt.Errorf("store: move reserved number %d of %s series %s to %d: %w", from, project, series, to, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err == nil {
			err = ErrNotFound
		}
		return fmt.Errorf("store: move reserved number %d of %s series %s: %w", from, project, series, err)
	}
	return nil
}

func scanHolders(rows *sql.Rows, err error, project, series string) ([]Reservation, error) {
	if err != nil {
		return nil, fmt.Errorf("store: read the holders of %s series %s: %w", project, series, err)
	}
	out, err := scanAll(rows, func(sc scanner) (Reservation, error) {
		var r Reservation
		var id string
		err := sc.Scan(&r.Number, &id)
		r.Task = model.TaskID(id)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the holders of %s series %s: %w", project, series, err)
	}
	return out, nil
}

func scanNumbers(rows *sql.Rows, err error) ([]int, error) {
	if err != nil {
		return nil, err
	}
	return scanAll(rows, func(sc scanner) (int, error) {
		var n int
		err := sc.Scan(&n)
		return n, err
	})
}

func scanReservations(rows *sql.Rows, err error, id string) (map[string][]int, error) {
	if err != nil {
		return nil, fmt.Errorf("store: read the reserved numbers of task %q: %w", id, err)
	}
	type pair struct {
		series string
		n      int
	}
	list, err := scanAll(rows, func(sc scanner) (pair, error) {
		var p pair
		err := sc.Scan(&p.series, &p.n)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the reserved numbers of task %q: %w", id, err)
	}
	out := map[string][]int{}
	for _, p := range list {
		out[p.series] = append(out[p.series], p.n)
	}
	return out, nil
}
