package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS LD-10: the live runs of every project and the young runs, ended or not, each with its host.
func TestLD10HostRuns(t *testing.T) {
	s, clk := newStore(t)
	now := clk.Now()
	old, young := now.Add(-time.Hour), now.Add(-time.Minute)
	runs := []struct {
		id    string
		state model.RunState
		host  string
		at    time.Time
		edit  func(*model.Task)
	}{
		{"live-old", model.RunWorking, hostA, old, func(*model.Task) {}},
		{"stalled-fix", model.RunStalled, "", old, func(k *model.Task) { k.OwnerTask, k.FixLane = true, true }},
		{"ended-young", model.RunFailed, hostB, young, func(k *model.Task) { k.Priority = model.PriorityHigh }},
		{"reported-old", model.RunReported, hostB, old, func(*model.Task) {}},
		{"ended-old", model.RunSucceeded, hostB, old, func(*model.Task) {}},
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, r := range runs {
			k := task(r.id)
			r.edit(&k)
			if err := tx.CreateTask(ctx, k); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, model.Run{ID: model.RunID(r.id + "-run-1"), TaskID: k.ID, Number: 1, State: r.state,
				StartedAt: r.at, Worker: model.Worker{Host: r.host}}); err != nil {
				return err
			}
		}
		return nil
	})
	got, err := s.HostRuns(t.Context(), now.Add(-3*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want := []HostRun{
		{Run: "ended-young-run-1", Project: project, Host: hostB, StartedAt: young, Priority: true},
		{Run: "live-old-run-1", Project: project, Host: hostA, Live: true, Slot: true, StartedAt: old},
		{Run: "stalled-fix-run-1", Project: project, Live: true, Slot: true, StartedAt: old, Priority: true},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("runs (-want +got):\n%s", d)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.HostRuns(t.Context(), now); err == nil {
		t.Error("a closed store gave the runs")
	}
}

// see SCENARIOS LD-25: a live run whose task gates, is parked or waits for the owner holds no slot.
func TestLD25HostRunsHoldSlot(t *testing.T) {
	s, clk := newStore(t)
	cases := []struct {
		id   string
		task model.TaskState
		want bool
	}{
		{"t-work", model.TaskRunning, true},
		{"t-gate", model.TaskGating, false},
		{"t-owner", model.TaskNeedsOwner, false},
		{"t-park", model.TaskPaused, false},
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, c := range cases {
			k := task(c.id)
			k.State = c.task
			if err := tx.CreateTask(ctx, k); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, model.Run{ID: model.RunID(c.id + "-run-1"), TaskID: k.ID, Number: 1,
				State: model.RunWorking, StartedAt: clk.Now(), Worker: model.Worker{Host: hostA}}); err != nil {
				return err
			}
		}
		return nil
	})
	got, err := s.HostRuns(t.Context(), clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	slot := map[model.RunID]bool{}
	for _, r := range got {
		slot[r.Run] = r.Slot
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			if got := slot[model.RunID(c.id+"-run-1")]; got != c.want {
				t.Errorf("Slot = %v, want %v", got, c.want)
			}
		})
	}
}
