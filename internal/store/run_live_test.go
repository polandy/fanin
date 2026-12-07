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
