package owner

import (
	"context"
	"errors"

	"github.com/polandy/fanin/internal/model"
)

// ErrHasDriver refuses the repair of a task that is not undriven (SCENARIOS WD-30).
var ErrHasDriver = errors.New("owner: task has a driver")

// RepairUndriven runs the repair the open undriven episode of task id names (SCENARIOS WD-30).
func (s *Service) RepairUndriven(ctx context.Context, id model.TaskID) (model.UndrivenRepair, error) {
	return "", nil
}
