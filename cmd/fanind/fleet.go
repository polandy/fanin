package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/fleet"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// managedAgents lists the agents of the unfinished runs for the fleet view, per host.
func managedAgents(st *store.Store) func(context.Context) ([]fleet.Managed, error) {
	return func(ctx context.Context) ([]fleet.Managed, error) {
		tasks, err := st.OpenTasks(ctx)
		if err != nil {
			return nil, fmt.Errorf("read open tasks: %w", err)
		}
		ids := make([]model.TaskID, len(tasks))
		for i, t := range tasks {
			ids[i] = t.ID
		}
		runs, err := st.RunsOf(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("read runs: %w", err)
		}
		var out []fleet.Managed
		for _, t := range tasks {
			for _, r := range runs[t.ID] {
				if !r.State.Terminal() && r.Worker.Host != "" && r.Worker.Agent != "" {
					out = append(out, fleet.Managed{Host: r.Worker.Host, Agent: r.Worker.Agent, Project: t.Project, TaskID: string(t.ID)})
				}
			}
		}
		return out, nil
	}
}
