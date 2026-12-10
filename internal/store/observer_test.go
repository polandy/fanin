package store

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// stateLeft is one TaskStateLeft call of a recordingObserver.
type stateLeft struct {
	State model.TaskState
	For   time.Duration
}

type recordingObserver struct {
	mu    sync.Mutex
	waits []time.Duration
	left  []stateLeft
}

func (o *recordingObserver) StoreWait(d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.waits = append(o.waits, d)
}

func (o *recordingObserver) TaskStateLeft(state model.TaskState, d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.left = append(o.left, stateLeft{state, d})
}

func (o *recordingObserver) states() []stateLeft {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]stateLeft(nil), o.left...)
}

// steppingClock moves step forward on each Now, so the time between two reads is exactly step.
type steppingClock struct {
	mu   sync.Mutex
	now  time.Time
	step time.Duration
}

func (c *steppingClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(c.step)
	return c.now
}

func (c *steppingClock) After(d time.Duration) <-chan time.Time { return c.At(c.Now().Add(d)) }

func (c *steppingClock) At(t time.Time) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- t
	return ch
}

// see SCENARIOS OB-33
func TestTaskStateSecondsOB33(t *testing.T) {
	t.Run("OB-33_each_transition_observes_the_time_spent_in_the_state_it_leaves", func(t *testing.T) {
		s, clk := newStore(t)
		obs := &recordingObserver{}
		s.SetObserver(obs)
		createTasks(t, s, "t1")
		move := func(to model.TaskState, after time.Duration) {
			clk.Advance(after)
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskState(ctx, "t1", to, "") })
		}
		move(model.TaskRunning, 2*time.Minute)
		move(model.TaskGating, 30*time.Minute)
		move(model.TaskRunning, 3*time.Hour)
		move(model.TaskGating, 10*time.Minute)
		want := []stateLeft{
			{model.TaskQueued, 2 * time.Minute},
			{model.TaskRunning, 30 * time.Minute},
			{model.TaskGating, 3 * time.Hour},
			{model.TaskRunning, 10 * time.Minute},
		}
		if diff := cmp.Diff(want, obs.states()); diff != "" {
			t.Errorf("states left (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-33_a_rolled_back_transition_observes_nothing", func(t *testing.T) {
		s, clk := newStore(t)
		obs := &recordingObserver{}
		s.SetObserver(obs)
		createTasks(t, s, "t1")
		clk.Advance(time.Minute)
		errStop := errors.New("stop")
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
				return err
			}
			return errStop
		})
		if !errors.Is(err, errStop) {
			t.Fatalf("Transition = %v, want %v", err, errStop)
		}
		if got := obs.states(); len(got) != 0 {
			t.Errorf("states left after a rollback = %v, want none", got)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskState(ctx, "t1", model.TaskRunning, "") })
		if diff := cmp.Diff([]stateLeft{{model.TaskQueued, time.Minute}}, obs.states()); diff != "" {
			t.Errorf("states left after the commit (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS OB-35
func TestStoreWaitOB35(t *testing.T) {
	t.Run("OB-35_each_transaction_observes_its_wait_for_the_write_connection", func(t *testing.T) {
		clk := &steppingClock{now: t0, step: 3 * time.Millisecond}
		s := openStore(t, filepath.Join(t.TempDir(), "fanin.db"), clk)
		obs := &recordingObserver{}
		s.SetObserver(obs)
		createTasks(t, s, "t1", "t2")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskState(ctx, "t1", model.TaskRunning, "") })
		obs.mu.Lock()
		defer obs.mu.Unlock()
		if diff := cmp.Diff([]time.Duration{3 * time.Millisecond, 3 * time.Millisecond}, obs.waits); diff != "" {
			t.Errorf("store waits (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS OB-36
func TestRowCountsOB36(t *testing.T) {
	t.Run("OB-36_row_counts_count_tasks_events_telemetry_and_runs", func(t *testing.T) {
		ctx := context.Background()
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Branch: "feat/x"})
		})
		var events int64
		for _, id := range []model.TaskID{"t1", "t2"} {
			evs, err := s.Events(ctx, id)
			if err != nil {
				t.Fatalf("Events: %v", err)
			}
			events += int64(len(evs))
		}
		got, err := s.RowCounts(ctx)
		if err != nil {
			t.Fatalf("RowCounts: %v", err)
		}
		want := map[string]int64{"tasks": 2, "events": events, "telemetry": 0, "runs": 1}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("RowCounts (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-36_a_closed_store_answers_an_error", func(t *testing.T) {
		s, err := Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RowCounts(context.Background()); err == nil {
			t.Error("RowCounts on a closed store = nil error, want one")
		}
	})
}
