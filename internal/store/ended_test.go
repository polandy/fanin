package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestAC13EndedTasksKeyset: EndedTasks pages by (finished_at, id) newest first; tasks finished in the same instant
// page by id, each exactly once (SCENARIOS AC-13).
func TestAC13EndedTasksKeyset(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	end := func(ids ...string) {
		createTasks(t, s, ids...)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, id := range ids {
				if err := tx.SetTaskState(ctx, model.TaskID(id), model.TaskCanceled, ""); err != nil {
					return err
				}
			}
			return nil
		})
	}
	end("a", "c", "b")
	clk.Advance(time.Second)
	end("d")
	createTasks(t, s, "open")
	want := []model.TaskID{"d", "c", "b", "a"}
	for _, limit := range []int{1, 2, 3, 10} {
		var got []model.TaskID
		var before *EndedKey
		for range 10 {
			ts, err := s.EndedTasks(ctx, EndedTasksQuery{State: model.TaskCanceled, Before: before, Limit: limit})
			if err != nil {
				t.Fatal(err)
			}
			for _, tk := range ts {
				got = append(got, tk.ID)
			}
			if len(ts) < limit {
				break
			}
			last := ts[len(ts)-1]
			before = &EndedKey{FinishedAt: last.StateSince, ID: last.ID}
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("limit %d (-want +got):\n%s", limit, diff)
		}
	}
	if ts, err := s.EndedTasks(ctx, EndedTasksQuery{State: model.TaskCanceled, Project: "elsewhere", Limit: 5}); err != nil || len(ts) != 0 {
		t.Errorf("other project = %v, %v; want none", ts, err)
	}
	if _, err := s.EndedTasks(ctx, EndedTasksQuery{State: model.TaskQueued, Limit: 5}); !errors.Is(err, ErrInvalid) {
		t.Errorf("open state: %v, want ErrInvalid", err)
	}
}

// TestAC14LastTaskEvents: LastTaskEvents returns the newest limit events of a task in append order (SCENARIOS AC-14).
func TestAC14LastTaskEvents(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1", "t2")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for range 4 {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: "t1"}); err != nil {
				return err
			}
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: project, TaskID: "t1"})
		return err
	})
	all, err := s.Events(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.LastTaskEvents(ctx, "t1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(all[len(all)-3:], got); diff != "" {
		t.Errorf("last 3 (-want +got):\n%s", diff)
	}
	v, err := s.TaskEventsOfType(ctx, "t1", model.EventGateVerdict)
	if err != nil || len(v) != 1 || v[0].Type != model.EventGateVerdict {
		t.Errorf("verdicts = %v, %v; want one", v, err)
	}
}
