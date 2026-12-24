package store

import (
	"context"

	"github.com/polandy/fanin/internal/model"
)

// currentColumns are taskColumns plus the columns only the current schema has, which every task read outside a write
// adds; readTask leaves them out, so a store at an older schema still writes tasks (SCENARIOS CH-64, LD-14).
const currentColumns = taskColumns + `, lane, host`

// scanCurrentTask scans a row of currentColumns.
func scanCurrentTask(sc scanner) (model.Task, error) {
	var lane, host string
	t, err := scanTask(moreScanner{sc: sc, more: []any{&lane, &host}})
	t.Lane, t.Host = lane, host
	return t, err
}

// moreScanner scans more after the task columns.
type moreScanner struct {
	sc   scanner
	more []any
}

// Scan scans dest, then the further columns.
func (m moreScanner) Scan(dest ...any) error { return m.sc.Scan(append(dest, m.more...)...) }

// createLane writes the lane of a task just created, apart from the insert, so a store at an older schema still
// creates tasks without one (SCENARIOS CH-64).
func (t *Tx) createLane(ctx context.Context, task model.Task) error {
	if task.Lane == "" {
		return nil
	}
	return t.SetTaskLane(ctx, task.ID, task.Lane)
}
