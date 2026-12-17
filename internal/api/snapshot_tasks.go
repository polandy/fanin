package api

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// readOpenTasks reads the open tasks and those of them the owner starts now (SCENARIOS OA-95).
func readOpenTasks(ctx context.Context, src Source) ([]model.Task, map[model.TaskID]bool, error) {
	tasks, err := src.OpenTasks(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read tasks: %w", err)
	}
	now, err := src.StartNowTasks(ctx, "")
	if err != nil {
		return nil, nil, fmt.Errorf("read the start now tasks: %w", err)
	}
	return tasks, now, nil
}
