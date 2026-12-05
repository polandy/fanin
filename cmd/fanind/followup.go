package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
)

// followUps queues an overturned decision's follow-up task through intake.
type followUps struct{ in *intake.Service }

// QueueFollowUp queues text as an owner task of project and returns its ID.
func (f followUps) QueueFollowUp(ctx context.Context, project, text string) (model.TaskID, error) {
	t, err := f.in.Enqueue(ctx, intake.TaskRequest{Project: project, Task: text})
	if err != nil {
		return "", fmt.Errorf("fanind: queue the follow-up task on %q: %w", project, err)
	}
	return t.ID, nil
}
