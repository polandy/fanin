package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// startRig has the queued tasks a, r and c and task b, which waits for the start of a.
func startRig(t *testing.T) *Store {
	t.Helper()
	s, _ := newStore(t)
	createTasks(t, s, "a", "r", "c")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		b := task("b")
		b.After, b.AfterStarted = []model.TaskID{"a"}, []model.TaskID{"a"}
		return tx.CreateTask(ctx, b)
	})
	return s
}

func moveTo(t *testing.T, s *Store, id model.TaskID, states ...model.TaskState) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, st := range states {
			if err := tx.SetTaskState(ctx, id, st, ""); err != nil {
				return err
			}
		}
		return nil
	})
}

func wantWaits(t *testing.T, s *Store, id model.TaskID, after, verified, started []model.TaskID) {
	t.Helper()
	got, err := s.Task(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.After, after) || !slices.Equal(got.AfterVerified, verified) ||
		!slices.Equal(got.AfterStarted, started) {
		t.Errorf("waits of %s = %v, verified %v, started %v; want %v, %v, %v", id, got.After, got.AfterVerified,
			got.AfterStarted, after, verified, started)
	}
}

func TestStartedWait(t *testing.T) {
	on := []model.TaskID{"a"}
	t.Run("CH-95_the_start_drops_the_wait_and_logs_it", func(t *testing.T) {
		s := startRig(t)
		wantWaits(t, s, "b", on, nil, on)
		if got := readyIDs(t, s); slices.Contains(got, "b") || !slices.Contains(got, "a") {
			t.Errorf("ready = %v before the start; want a without b", got)
		}
		moveTo(t, s, "a", model.TaskRunning)
		wantWaits(t, s, "b", nil, nil, nil)
		if got := readyIDs(t, s); !slices.Contains(got, "b") {
			t.Errorf("ready = %v after the start; want b", got)
		}
		evs, err := s.Events(context.Background(), "b")
		if err != nil {
			t.Fatal(err)
		}
		last := evs[len(evs)-1]
		if last.Type != model.EventTaskReleased || last.Actor != model.ActorFanind ||
			last.Detail != "fanin dropped the wait for the start of a: it has started" {
			t.Errorf("last event = %+v; want task_released by fanind naming a", last)
		}
	})
	for _, c := range []struct {
		name  string
		move  []model.TaskState
		ready bool
	}{
		{"CH-96_backlog_keeps_the_wait", []model.TaskState{model.TaskBacklog}, false},
		{"CH-96_a_pause_before_the_first_run_keeps_the_wait", []model.TaskState{model.TaskPaused}, false},
		{"CH-97_a_retry_after_a_run_does_not_arm_it_again", []model.TaskState{model.TaskRunning, model.TaskFailed, model.TaskQueued}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := startRig(t)
			moveTo(t, s, "a", c.move...)
			if got := readyIDs(t, s); slices.Contains(got, "b") != c.ready || !slices.Contains(got, "c") {
				t.Errorf("ready = %v; want c, and b = %v", got, c.ready)
			}
		})
	}
	t.Run("CH-97_a_new_wait_on_a_requeued_task_that_ran_is_met", func(t *testing.T) {
		s := startRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "a-run-1", TaskID: "a", Number: 1, Slot: 1, Token: "tok"})
		})
		moveTo(t, s, "a", model.TaskRunning, model.TaskFailed, model.TaskQueued)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			d := task("d")
			d.After, d.AfterStarted = on, on
			return tx.CreateTask(ctx, d)
		})
		wantWaits(t, s, "d", nil, nil, nil)
	})
	t.Run("CH-98_only_the_merge_of_the_other_wait_is_left", func(t *testing.T) {
		s := startRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskAfter(ctx, "b", []model.TaskID{"a", "c"}) })
		wantWaits(t, s, "b", []model.TaskID{"a", "c"}, nil, on)
		moveTo(t, s, "a", model.TaskRunning)
		moveTo(t, s, "c", model.TaskRunning)
		wantWaits(t, s, "b", []model.TaskID{"c"}, nil, nil)
		if got := readyIDs(t, s); slices.Contains(got, "b") || !slices.Contains(got, "r") {
			t.Errorf("ready = %v; want r without b, which waits for the merge of c", got)
		}
	})
	t.Run("CH-96_a_replacement_that_has_started_meets_the_wait", func(t *testing.T) {
		s := startRig(t)
		moveTo(t, s, "r", model.TaskRunning)
		moveTo(t, s, "a", model.TaskCanceled)
		wantWaits(t, s, "b", on, nil, on)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskSupersededBy(ctx, "a", "r") })
		wantWaits(t, s, "b", nil, nil, nil)
	})
}

func TestMoveTaskWait(t *testing.T) {
	a, r := []model.TaskID{"a"}, []model.TaskID{"r"}
	both := []model.TaskID{"a", "r"}
	for _, c := range []struct {
		name                      string
		after, verified, started  []model.TaskID
		wantVerified, wantStarted []model.TaskID
		wantAfter                 []model.TaskID
	}{
		{"started_stays_started", a, nil, a, nil, r, r},
		{"plain_stays_plain", a, nil, nil, nil, nil, r},
		{"verified_stays_verified", a, a, nil, r, nil, r},
		{"started_onto_a_plain_wait_is_plain", both, nil, a, nil, nil, r},
		{"plain_onto_a_started_wait_is_plain", both, nil, r, nil, nil, r},
		{"both_started_stay_started", both, nil, both, nil, r, r},
		{"verified_onto_a_started_wait_is_verified", both, a, r, r, nil, r},
		{"a_task_without_the_wait_stays_as_it_is", []model.TaskID{"c"}, nil, nil, nil, nil, []model.TaskID{"c"}},
	} {
		t.Run("CH-96_"+c.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "a", "r", "c")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				b := task("b")
				b.After, b.AfterVerified, b.AfterStarted = c.after, c.verified, c.started
				if err := tx.CreateTask(ctx, b); err != nil {
					return err
				}
				return tx.MoveTaskWait(ctx, "b", "a", "r")
			})
			wantWaits(t, s, "b", c.wantAfter, c.wantVerified, c.wantStarted)
		})
	}
}

func TestStartedWaitFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("CH-101_a_stored_unknown_level_is_corrupt_and_frees_nothing", func(t *testing.T) {
		s := startRig(t)
		if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET after_ids = '["a@begun"]' WHERE id = 'b'`); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Ready(ctx, project); !errors.Is(err, ErrCorrupt) || len(got) != 0 ||
			!strings.Contains(err.Error(), "begun") {
			t.Errorf("Ready = %v, %v; want ErrCorrupt naming the level and no task", got, err)
		}
	})
	t.Run("CH-101_an_unreadable_predecessor_fails_the_start_and_keeps_the_wait", func(t *testing.T) {
		s := startRig(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			d := task("d")
			d.After, d.AfterStarted = []model.TaskID{"c"}, []model.TaskID{"c"}
			return tx.CreateTask(ctx, d)
		})
		if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET state = 'odd' WHERE id = 'c'`); err != nil {
			t.Fatal(err)
		}
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "a", model.TaskRunning, "")
		})
		if !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "wait for the start of c") {
			t.Errorf("SetTaskState = %v; want ErrCorrupt naming the wait on c", err)
		}
		a, err := s.Task(ctx, "a")
		if err != nil || a.State != model.TaskQueued {
			t.Errorf("a = %s, %v; want it still queued", a.State, err)
		}
		wantWaits(t, s, "b", []model.TaskID{"a"}, nil, []model.TaskID{"a"})
	})
	t.Run("CH-101_a_new_wait_for_the_start_of_an_unknown_task_is_refused", func(t *testing.T) {
		s := startRig(t)
		cur, err := s.Task(ctx, "b")
		if err != nil {
			t.Fatal(err)
		}
		next := cur.Text()
		next.After, next.AfterStarted = []model.TaskID{"nowhere"}, []model.TaskID{"nowhere"}
		if _, err := editTx(t, s, ctx, "b", cur.Revision, next); !errors.Is(err, ErrNotFound) {
			t.Errorf("EditTask = %v; want ErrNotFound", err)
		}
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			d := task("d")
			d.After, d.AfterStarted = next.After, next.AfterStarted
			return tx.CreateTask(ctx, d)
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("CreateTask = %v; want ErrNotFound", err)
		}
		if d := cmp.Diff([]model.TaskID{"a"}, cur.After); d != "" {
			t.Errorf("waits of b (-want +got):\n%s", d)
		}
	})
}
