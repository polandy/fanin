package owner

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ErrStaleRun marks a question of a run that ended or was replaced; nothing is stored for it.
var ErrStaleRun = errors.New("owner: run is no longer current")

// requireLiveRun refuses a question of a run that ended or that a newer run of its task replaced.
func requireLiveRun(ctx context.Context, tx *store.Tx, id model.RunID) error {
	run, err := tx.Run(ctx, id)
	if err != nil {
		return err
	}
	latest, err := tx.LatestRun(ctx, run.TaskID)
	if err != nil {
		return err
	}
	if run.State.Terminal() || latest.ID != run.ID {
		return fmt.Errorf("%w: run %q of task %q is %s and its task's newest run is %q; the question is dropped",
			ErrStaleRun, id, run.TaskID, run.State, latest.ID)
	}
	return nil
}
