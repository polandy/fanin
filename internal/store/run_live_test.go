package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

func TestCreateRunLive(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		prev model.Run
		next model.Run
		end  bool
		want error
	}{
		{"SP-31_second_live_run_of_a_task_on_its_slot_is_refused", model.Run{ID: "r1", TaskID: "t1", Number: 1, Slot: 1,
			State: model.RunWorking}, model.Run{ID: "r2", TaskID: "t1", Number: 2, Slot: 1}, false, ErrRunLive},
		{"SP-31_live_run_of_another_task_on_the_slot_is_refused", model.Run{ID: "r1", TaskID: "t2", Number: 1, Slot: 1,
			State: model.RunWorking}, model.Run{ID: "r2", TaskID: "t1", Number: 1, Slot: 1}, false, ErrRunLive},
		{"SP-31_ended_run_frees_task_and_slot", model.Run{ID: "r1", TaskID: "t1", Number: 1, Slot: 1,
			State: model.RunWorking}, model.Run{ID: "r2", TaskID: "t1", Number: 2, Slot: 1}, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1", "t2")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateRun(ctx, tc.prev) })
			if tc.end {
				mustTx(t, s, func(ctx context.Context, tx *Tx) error {
					return tx.SetRunState(ctx, tc.prev.ID, model.RunCanceled, "")
				})
			}
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.CreateRun(ctx, tc.next) })
			if !errors.Is(err, tc.want) {
				t.Fatalf("CreateRun = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestEndedTaskSlots(t *testing.T) {
	ctx := context.Background()
	t.Run("SP-31_a_live_run_of_an_ended_task_holds_its_slot_even_when_its_result_is_unreadable", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Slot: 2, State: model.RunWorking}); err != nil {
				return err
			}
			return tx.CreateRun(ctx, model.Run{ID: "r2", TaskID: "t2", Number: 1, Slot: 3, State: model.RunWorking})
		})
		if _, err := s.db.ExecContext(ctx, `UPDATE runs SET result = '{' WHERE id = 'r1'`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET state = 'done' WHERE id = 't1'`); err != nil {
			t.Fatal(err)
		}
		got, err := s.EndedTaskSlots(ctx, task("t1").Project)
		if err != nil || len(got) != 1 || got[0] != 2 {
			t.Errorf("EndedTaskSlots = %v, %v, want [2]", got, err)
		}
	})
	t.Run("SP-31_an_unreadable_runs_table_is_an_error_never_a_free_slot", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.db.ExecContext(ctx, `DROP TABLE runs`); err != nil {
			t.Fatal(err)
		}
		if got, err := s.EndedTaskSlots(ctx, task("t1").Project); err == nil {
			t.Errorf("EndedTaskSlots = %v, nil, want an error", got)
		}
	})
}
