package storetest_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

var errDisk = errors.New("disk full")

// see SCENARIOS SQ-15
func TestFaults(t *testing.T) {
	t.Run("SQ-15_FailAt_fails_only_write_n", func(t *testing.T) {
		hook := storetest.FailAt(2, errDisk)
		for n, want := range []bool{false, true, false, false} {
			if err := hook(n+1, "Transition"); errors.Is(err, errDisk) != want {
				t.Errorf("FailAt(2) at write %d = %v, want the fault %v", n+1, err, want)
			}
		}
	})

	t.Run("SQ-15_CrashAt_fails_write_n_and_every_later_one", func(t *testing.T) {
		hook := storetest.CrashAt(3)
		for n, want := range []bool{false, false, true, true, true} {
			if err := hook(n+1, "Transition"); errors.Is(err, storetest.ErrCrash) != want {
				t.Errorf("CrashAt(3) at write %d = %v, want the crash %v", n+1, err, want)
			}
		}
	})

	t.Run("SQ-15_a_crash_leaves_only_the_writes_before_it", func(t *testing.T) {
		clk := clock.NewManual(time.Unix(0, 0))
		path := storetest.Path(t)
		st := storetest.OpenFile(t, path, clk, storetest.CrashAt(2))
		ctx := context.Background()
		for _, id := range []model.TaskID{"t1", "t2", "t3"} {
			err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.CreateTask(ctx, model.Task{ID: id, Project: "p", Shape: model.ShapePR})
			})
			if crashed := errors.Is(err, storetest.ErrCrash); crashed != (id != "t1") {
				t.Errorf("create %s = %v", id, err)
			}
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		again := storetest.OpenFile(t, path, clk, nil)
		open, err := again.OpenTasks(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(open) != 1 || open[0].ID != "t1" {
			t.Errorf("tasks after the crash = %v, want only t1", open)
		}
		for _, id := range []model.TaskID{"t2", "t3"} {
			if evs, err := again.Events(ctx, id); err != nil || len(evs) != 0 {
				t.Errorf("events of %s after the crash = %v, %v; want none", id, evs, err)
			}
		}
	})
}

// see SCENARIOS SQ-26
func TestWriteCount(t *testing.T) {
	t.Run("SQ-26_counts_the_transactions_rows_events_and_signal_of_a_write", func(t *testing.T) {
		clk := clock.NewManual(time.Unix(0, 0))
		path := storetest.Path(t)
		wc := storetest.NewWriteCount(t, path)
		st := storetest.OpenFile(t, path, clk, wc.Hook)
		wc.Mark(t, st)
		if got := wc.Since(t); !got.Empty() {
			t.Fatalf("Since with no write = %s, want nothing", got)
		}
		err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t1", Project: "p", Shape: model.ShapePR})
		})
		if err != nil {
			t.Fatal(err)
		}
		got := wc.Since(t)
		want := storetest.Writes{Ops: map[string]int{"Transition(task_created)": 1},
			Rows: map[string]int{"event_types": 1, "events": 1, "project_latest": 1, "projects": 1, "queue_revisions": 1,
				"task_loop": 1, "tasks": 1}, Events: map[model.EventType]int{model.EventTaskCreated: 1},
			Signalled: true}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("Since (-want +got):\n%s", d)
		}
		for _, name := range []string{"task_created=1", "tasks=1", "Transition(task_created)=1"} {
			if !strings.Contains(got.String(), name) {
				t.Errorf("String() = %q, want it to name %s", got, name)
			}
		}
		wc.Mark(t, st)
		if got := wc.Since(t); !got.Empty() {
			t.Errorf("Since a fresh Mark = %s, want nothing", got)
		}
	})
}
