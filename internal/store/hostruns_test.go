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
		{"live-old", model.RunWorking, hostA, old, func(k *model.Task) { k.State = model.TaskGating }},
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
		{Run: "ended-young-run-1", Project: project, Host: hostB, StartedAt: young, Priority: true,
			RunState: model.RunFailed, TaskState: model.TaskQueued},
		{Run: "live-old-run-1", Project: project, Host: hostA, Live: true, StartedAt: old, RunState: model.RunWorking,
			TaskState: model.TaskGating},
		{Run: "stalled-fix-run-1", Project: project, Live: true, StartedAt: old, Priority: true,
			RunState: model.RunStalled, TaskState: model.TaskQueued, Slot: true},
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

// see SCENARIOS LD-32: a live run whose task cannot be read is still given, without a task state.
func TestLD32AHostRunWithoutItsTask(t *testing.T) {
	const orphan = "orphan"
	s, clk := newStore(t)
	now := clk.Now()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateTask(ctx, task(orphan)); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: orphan + "-run-1", TaskID: orphan, Number: 1, State: model.RunWorking,
			StartedAt: now, Worker: model.Worker{Host: hostA}})
	})
	conn, err := s.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`PRAGMA foreign_keys = OFF`, `DELETE FROM tasks WHERE id = '` + orphan + `'`} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := s.HostRuns(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	want := []HostRun{{Run: orphan + "-run-1", Host: hostA, Live: true, Slot: true, StartedAt: now,
		RunState: model.RunWorking}}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("runs (-want +got):\n%s", d)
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

// TestLR30LearnRunIsNoPriorityStart: a learn task's high priority marks no priority start (SCENARIOS LR-30).
func TestLR30LearnRunIsNoPriorityStart(t *testing.T) {
	s, clk := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		k := model.Task{ID: "l1", Project: project, Title: "l1", Shape: model.ShapePR, Priority: model.PriorityHigh,
			Labels: []string{model.LabelLearn}}
		if err := tx.CreateTask(ctx, k); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "l1-run-1", TaskID: "l1", Number: 1, Branch: "b", Token: "t"})
	})
	got, err := s.HostRuns(context.Background(), clk.Now().Add(-time.Hour))
	if err != nil || len(got) != 1 || got[0].Priority {
		t.Errorf("HostRuns = %+v, %v; want one run without priority", got, err)
	}
}

// TestLR30ALearnLookalikeKeepsItsPriorityStart: only the label learn itself counts, case included (SCENARIOS LR-30).
func TestLR30ALearnLookalikeKeepsItsPriorityStart(t *testing.T) {
	s, clk := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		k := model.Task{ID: "h1", Project: project, Title: "h1", Shape: model.ShapePR, Priority: model.PriorityHigh,
			Labels: []string{"Learn"}}
		if err := tx.CreateTask(ctx, k); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "h1-run-1", TaskID: "h1", Number: 1, Branch: "b", Token: "t"})
	})
	got, err := s.HostRuns(context.Background(), clk.Now().Add(-time.Hour))
	if err != nil || len(got) != 1 || !got[0].Priority {
		t.Errorf("HostRuns = %+v, %v; want one priority run", got, err)
	}
}
