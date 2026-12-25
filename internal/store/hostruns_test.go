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
			RunState: model.RunStalled, TaskState: model.TaskQueued},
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

// see SCENARIOS LD-24: a live run whose task cannot be read is still given, without a task state.
func TestLD24AHostRunWithoutItsTask(t *testing.T) {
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
	want := []HostRun{{Run: orphan + "-run-1", Host: hostA, Live: true, StartedAt: now, RunState: model.RunWorking}}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("runs (-want +got):\n%s", d)
	}
}
