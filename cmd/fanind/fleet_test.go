package main

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/fleet"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// see SCENARIOS UI-24: only the agents of unfinished runs count as managed workers.
func TestManagedAgents(t *testing.T) {
	t.Run("UI-24_only_agents_of_unfinished_runs_are_managed", func(t *testing.T) {
		ctx := context.Background()
		st := storetest.Open(t, clock.NewManual(time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)))
		err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			for _, r := range []struct {
				task, host, agent string
				state             model.RunState
			}{
				{"a-1", config.HostLocal, "a-1-r1", model.RunWorking},
				{"a-2", "box", "a-2-r1", model.RunStalled},
				{"a-3", config.HostLocal, "a-3-r1", model.RunSucceeded},
			} {
				if err := tx.CreateTask(ctx, model.Task{ID: model.TaskID(r.task), Project: "a", Title: r.task, Shape: model.ShapePR}); err != nil {
					return err
				}
				if err := tx.CreateRun(ctx, model.Run{ID: model.RunID(r.task + "-r1"), TaskID: model.TaskID(r.task), Number: 1,
					Token: model.Token("tok-" + r.task), State: r.state, Worker: model.Worker{Host: r.host, Agent: r.agent}}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("seed: %v", err)
		}
		got, err := managedAgents(st)(ctx)
		if err != nil {
			t.Fatalf("managedAgents: %v", err)
		}
		want := []fleet.Managed{
			{Host: config.HostLocal, Agent: "a-1-r1", Project: "a", TaskID: "a-1"},
			{Host: "box", Agent: "a-2-r1", Project: "a", TaskID: "a-2"},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("managed (-want +got):\n%s", diff)
		}
	})
}
