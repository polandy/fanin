package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// requireNoLiveRun refuses run while another live run of its project holds its slot (slot 0 is no slot).
func (t *Tx) requireNoLiveRun(ctx context.Context, project string, run model.Run) error {
	if run.Slot < 1 {
		return nil
	}
	rows, err := t.tx.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE slot = ? AND id != ? AND task_id IN
		(SELECT id FROM tasks WHERE project = ?)`, run.Slot, string(run.ID), project)
	if err != nil {
		return fmt.Errorf("store: read the runs of slot %d before run %q: %w", run.Slot, run.ID, err)
	}
	others, err := scanAll(rows, scanRun)
	if err != nil {
		return err
	}
	for _, o := range others {
		if !o.State.Terminal() {
			return fmt.Errorf("%w: run %q (%s) of task %q holds slot %d, so run %q of task %q cannot start; end it first",
				ErrRunLive, o.ID, o.State, o.TaskID, o.Slot, run.ID, run.TaskID)
		}
	}
	return nil
}
