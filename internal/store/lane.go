package store

import (
	"context"

	"github.com/polandy/fanin/internal/model"
)

// laneColumns are taskColumns plus the lane and the model level, which reads of the current schema add; readTask
// leaves them out, so a store at an older schema still reads tasks in a transition (SCENARIOS CH-64, MC-9).
const laneColumns = taskColumns + `, lane, model_level`

// scanTaskLane scans a row of laneColumns.
func scanTaskLane(sc scanner) (model.Task, error) {
	var (
		lane  string
		level int
	)
	t, err := scanTask(laneScanner{sc: sc, lane: &lane, level: &level})
	t.Lane, t.ModelLevel = lane, level
	return t, err
}

// laneScanner scans the lane and the model level after the task columns.
type laneScanner struct {
	sc    scanner
	lane  *string
	level *int
}

// Scan scans dest, then the lane and the model level.
func (l laneScanner) Scan(dest ...any) error { return l.sc.Scan(append(dest, l.lane, l.level)...) }

// createLane writes the lane of a task just created, apart from the insert, so a store at an older schema still
// creates tasks without one (SCENARIOS CH-64).
func (t *Tx) createLane(ctx context.Context, task model.Task) error {
	if task.Lane == "" {
		return nil
	}
	return t.SetTaskLane(ctx, task.ID, task.Lane)
}
