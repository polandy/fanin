package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/storetest"
)

func queueServer(t *testing.T, queue func() []model.ProjectQueue) *client.Client {
	t.Helper()
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: storetest.Open(t, clock.NewManual(t0)), OwnerToken: ownerToken, Clock: clock.NewManual(t0),
		Registry: reg, Projects: fixed(configured), Queue: queue})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return client.New(srv.URL, ownerToken, nil)
}

func TestQueueRoute(t *testing.T) {
	t.Run("CH-47_the_route_lists_each_project_with_position_and_wait", func(t *testing.T) {
		c := queueServer(t, func() []model.ProjectQueue {
			return []model.ProjectQueue{{Project: configured[0], Slots: 1, MaxParallel: 1, Entries: []model.QueueEntry{
				{Task: model.Task{ID: "a2", Title: "second queued", Priority: model.PriorityHigh, Rank: 2048, FixLane: true}, Position: 1, Overlap: true,
					Wait: &model.Waiting{Kind: model.WaitSlotsBusy, Class: model.WaitPlanned, Short: "single slot busy", Text: "full"}},
				{Task: model.Task{ID: "a3", After: []model.TaskID{"a1"}}, Wait: &model.Waiting{Kind: model.WaitPredecessor, Root: "a1"}},
			}}}
		})
		got, err := c.Queue(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Projects) != len(configured) {
			t.Fatalf("projects = %d, want %d, one per configured project", len(got.Projects), len(configured))
		}
		want := []wire.QueueEntry{
			{ID: "a2", Title: "second queued", Priority: "high", Rank: 2048, FixLane: true, Position: 1, Overlap: true,
				Wait: &wire.QueueWait{Kind: string(model.WaitSlotsBusy), Class: "planned", Short: "single slot busy", Text: "full"}},
			{ID: "a3", After: []string{"a1"}, Wait: &wire.QueueWait{Kind: "predecessor", BlockedBy: "a1"}},
		}
		if d := cmp.Diff(want, got.Projects[0].Entries); d != "" {
			t.Errorf("entries (-want +got):\n%s", d)
		}
		if other := got.Projects[1]; other.Project != configured[1] || other.Entries == nil || len(other.Entries) != 0 {
			t.Errorf("unpublished project = %+v, want an empty queue", other)
		}
	})
	t.Run("CH-47_without_a_scheduler_the_route_answers_500", func(t *testing.T) {
		c := queueServer(t, nil)
		_, err := c.Queue(context.Background())
		if err == nil {
			t.Fatal("Queue answered without a scheduler, want 500")
		}
		var he *client.Error
		if !errors.As(err, &he) || he.Status != http.StatusInternalServerError {
			t.Errorf("err = %v, want status 500", err)
		}
	})
}
