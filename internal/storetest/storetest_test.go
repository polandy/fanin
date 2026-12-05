package storetest_test

import (
	"context"
	"errors"
	"testing"
	"time"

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
