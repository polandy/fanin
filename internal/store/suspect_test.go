package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const suspectFile = "internal/a/a_test.go"

func suspects(t *testing.T, s *Store, proj, test string) []model.SuspectTest {
	t.Helper()
	var out []model.SuspectTest
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		out, err = tx.SuspectTests(ctx, proj, test)
		return err
	})
	return out
}

func TestSuspectTests(t *testing.T) {
	t.Run("BR-2_namings_are_kept_per_project_and_test_oldest_first", func(t *testing.T) {
		s, clk := newStore(t)
		createTasks(t, s, "a1", "a2", "a3")
		first := model.SuspectTest{Project: project, Test: suspectFile, TaskID: "a1", RunID: "a1-run-1"}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.AddSuspectTest(ctx, first) })
		clk.Advance(time.Second)
		second := model.SuspectTest{Project: project, Test: suspectFile, TaskID: "a2", RunID: "a2-run-1",
			FixTask: "a3"}
		other := model.SuspectTest{Project: project, Test: "internal/b/b_test.go", TaskID: "a2", RunID: "a2-run-1"}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.AddSuspectTest(ctx, second); err != nil {
				return err
			}
			return tx.AddSuspectTest(ctx, other)
		})
		first.At, second.At = t0, t0.Add(time.Second)
		if diff := cmp.Diff([]model.SuspectTest{first, second}, suspects(t, s, project, suspectFile)); diff != "" {
			t.Errorf("suspects (-want +got):\n%s", diff)
		}
		if got := suspects(t, s, "beta", suspectFile); len(got) != 0 {
			t.Errorf("suspects of another project = %v, want none", got)
		}
		if diff := cmp.Diff([]model.EventType{model.EventTaskCreated, model.EventSuspectTest},
			eventTypes(t, s, "a1")); diff != "" {
			t.Errorf("events of a1 (-want +got):\n%s", diff)
		}
	})

	cases := []struct {
		name string
		in   model.SuspectTest
	}{
		{"no_project", model.SuspectTest{Test: suspectFile, TaskID: "a1"}},
		{"no_test", model.SuspectTest{Project: project, TaskID: "a1"}},
		{"no_task", model.SuspectTest{Project: project, Test: suspectFile}},
	}
	for _, tc := range cases {
		t.Run("BR-2_"+tc.name+"_is_refused", func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "a1")
			err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
				return tx.AddSuspectTest(ctx, tc.in)
			})
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			if got := suspects(t, s, project, suspectFile); len(got) != 0 {
				t.Errorf("suspects = %v, want none", got)
			}
		})
	}
}

func TestSuspectWaits(t *testing.T) {
	t.Run("BR-6_a_wait_is_kept_once_per_task_and_test_and_dropped_on_its_own", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a1", "a2", "f1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, id := range []model.TaskID{"a1", "a2", "a1"} {
				if err := tx.AddSuspectWait(ctx, project, suspectFile, id); err != nil {
					return err
				}
			}
			return tx.AddSuspectTest(ctx, model.SuspectTest{Project: project, Test: suspectFile, TaskID: "a2",
				FixTask: "f1"})
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			got, err := tx.SuspectWaiters(ctx, project, suspectFile)
			if err != nil {
				return err
			}
			if diff := cmp.Diff([]model.TaskID{"a1", "a2"}, got); diff != "" {
				t.Errorf("waiters (-want +got):\n%s", diff)
			}
			fixed, err := tx.FixedSuspects(ctx, project, "f1")
			if diff := cmp.Diff([]string{suspectFile}, fixed); diff != "" || err != nil {
				t.Errorf("fixed suspects (-want +got):\n%s err=%v", diff, err)
			}
			return tx.DropSuspectWait(ctx, suspectFile, "a1")
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			got, err := tx.SuspectWaiters(ctx, project, suspectFile)
			if diff := cmp.Diff([]model.TaskID{"a2"}, got); diff != "" || err != nil {
				t.Errorf("waiters after a drop (-want +got):\n%s err=%v", diff, err)
			}
			return nil
		})
		if diff := cmp.Diff([]model.EventType{model.EventTaskCreated, model.EventSuspectWait},
			eventTypes(t, s, "a1")); diff != "" {
			t.Errorf("events of a1 (-want +got):\n%s", diff)
		}
	})

	t.Run("BR-6_a_wait_without_project_test_or_task_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		for _, c := range [][3]string{{"", suspectFile, "a1"}, {project, "", "a1"}, {project, suspectFile, ""}} {
			err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
				return tx.AddSuspectWait(ctx, c[0], c[1], model.TaskID(c[2]))
			})
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("wait %q: err = %v, want ErrInvalid", c, err)
			}
		}
	})
}
