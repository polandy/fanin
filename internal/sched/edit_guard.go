package sched

import (
	"context"
	"errors"
	"log/slog"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// errEdited is a spawn whose task was edited after the spawn read it; nothing was written (SCENARIOS IN-9).
var errEdited = errors.New("sched: task edited since it was read")

// unedited refuses a spawn of task once its text, title, model, priority or waits differ from the stored ones, so
// a run never starts on text an edit replaced (SCENARIOS IN-9).
func unedited(ctx context.Context, tx *store.Tx, task model.Task) error {
	cur, err := tx.Task(ctx, task.ID)
	if err != nil {
		return err
	}
	if len(task.Text().Changed(cur.Text())) > 0 {
		return errEdited
	}
	return nil
}

// editedSinceRead reports whether a spawn wrote nothing because an edit came first; the next pass spawns the new text
// (SCENARIOS IN-9).
func editedSinceRead(ctx context.Context, log *slog.Logger, err error) bool {
	if !errors.Is(err, errEdited) {
		return false
	}
	log.InfoContext(ctx, "sched: task edited since it was read; the next pass spawns the new text")
	return true
}

// beforeSpawn calls the test hook Deps.BeforeSpawn, if set, right before the spawn transaction.
func (s *Scheduler) beforeSpawn(id model.TaskID) {
	if s.d.BeforeSpawn != nil {
		s.d.BeforeSpawn(id)
	}
}
