package store

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const seriesMig = `migrations/(\d{4})_`

func reserve(t *testing.T, s *Store, id string, above int) int {
	t.Helper()
	var n int
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		n, err = tx.ReserveNumber(ctx, project, seriesMig, model.TaskID(id), above)
		return err
	})
	return n
}

func held(t *testing.T, s *Store, id string) map[string][]int {
	t.Helper()
	got, err := s.Reservations(context.Background(), model.TaskID(id))
	if err != nil {
		t.Fatalf("Reservations: %v", err)
	}
	return got
}

func claim(t *testing.T, s *Store, id string, above int, further bool) Claim {
	t.Helper()
	var c Claim
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		c, err = tx.ClaimNumber(ctx, project, seriesMig, model.TaskID(id), above, further)
		return err
	})
	return c
}

// see SCENARIOS CH-102 to CH-105
func TestClaimNumber(t *testing.T) {
	steps := []struct {
		name    string
		task    string
		above   int
		further bool
		want    Claim
	}{
		{"CH-102_first_call_reserves", "a", 126, false, Claim{Number: 127, Numbers: []int{127}}},
		{"CH-102_second_call_answers_the_held_number", "a", 126, false, Claim{Number: 127, Held: true, Numbers: []int{127}}},
		{"CH-103_further_reserves_one_more", "a", 126, true, Claim{Number: 128, Numbers: []int{127, 128}}},
		{"CH-103_the_lowest_held_is_answered", "a", 126, false, Claim{Number: 127, Held: true, Numbers: []int{127, 128}}},
		{"CH-104_a_held_number_on_the_base_is_skipped", "a", 127, false, Claim{Number: 128, Held: true, Numbers: []int{127, 128}}},
		{"CH-104_all_held_on_the_base_reserves", "a", 128, false, Claim{Number: 129, Numbers: []int{127, 128, 129}}},
		{"CH-105_another_task_gets_its_own", "b", 128, false, Claim{Number: 130, Numbers: []int{130}}},
	}
	s, _ := newStore(t)
	createTasks(t, s, "a", "b")
	for _, tc := range steps {
		if diff := cmp.Diff(tc.want, claim(t, s, tc.task, tc.above, tc.further)); diff != "" {
			t.Fatalf("%s: claim (-want +got):\n%s", tc.name, diff)
		}
	}
	t.Run("CH-102_two_calls_at_the_same_moment_give_the_same_number", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a")
		got := make([]int, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range got {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
					c, err := tx.ClaimNumber(ctx, project, seriesMig, "a", 10, false)
					got[i] = c.Number
					return err
				})
			}()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("ClaimNumber: %v", err)
			}
		}
		if diff := cmp.Diff([]int{11, 11}, got); diff != "" {
			t.Errorf("numbers (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(map[string][]int{seriesMig: {11}}, held(t, s, "a")); diff != "" {
			t.Errorf("held by a (-want +got):\n%s", diff)
		}
	})
	t.Run("CH-102_a_claim_without_project_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			_, err := tx.ClaimNumber(ctx, "", seriesMig, "a", 10, false)
			return err
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("ClaimNumber = %v, want %v", err, ErrInvalid)
		}
	})
}

// see SCENARIOS CH-48, CH-49, CH-50
func TestReserveNumber(t *testing.T) {
	t.Run("CH-48_a_number_is_above_main_and_every_live_reservation", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a", "b")
		if got := reserve(t, s, "a", 78); got != 79 {
			t.Fatalf("first reservation = %d, want 79", got)
		}
		if got := reserve(t, s, "b", 78); got != 80 {
			t.Fatalf("second reservation = %d, want 80", got)
		}
		if got := reserve(t, s, "a", 78); got != 81 {
			t.Fatalf("further reservation = %d, want 81", got)
		}
		if diff := cmp.Diff(map[string][]int{seriesMig: {79, 81}}, held(t, s, "a")); diff != "" {
			t.Errorf("held by a (-want +got):\n%s", diff)
		}
		if got := reserve(t, s, "b", 90); got != 91 {
			t.Errorf("reservation above a higher main = %d, want 91", got)
		}
	})
	t.Run("CH-49_two_tasks_reserving_at_once_get_different_numbers", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a", "b")
		got := make([]int, 2)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, id := range []string{"a", "b"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
					var err error
					got[i], err = tx.ReserveNumber(ctx, project, seriesMig, model.TaskID(id), 10)
					return err
				})
			}()
		}
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("ReserveNumber: %v", err)
			}
		}
		if got[0] == got[1] || min(got[0], got[1]) != 11 || max(got[0], got[1]) != 12 {
			t.Errorf("concurrent reservations = %v, want 11 and 12 once each", got)
		}
	})
	t.Run("CH-50_cancel_and_done_release_a_failed_task_keeps_its_numbers", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a", "b", "c")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, id := range []model.TaskID{"a", "b", "c"} {
				if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
					return err
				}
			}
			return nil
		})
		reserve(t, s, "a", 4)
		reserve(t, s, "b", 4)
		reserve(t, s, "c", 4)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, "a", model.TaskCanceled, ""); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "b", model.TaskDone, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "c", model.TaskFailed, "")
		})
		if got := held(t, s, "a"); len(got) != 0 {
			t.Errorf("canceled task still holds %v", got)
		}
		if got := held(t, s, "b"); len(got) != 0 {
			t.Errorf("done task still holds %v", got)
		}
		if diff := cmp.Diff(map[string][]int{seriesMig: {7}}, held(t, s, "c")); diff != "" {
			t.Errorf("failed task (-want +got):\n%s", diff)
		}
		createTasks(t, s, "d")
		if got := reserve(t, s, "d", 4); got != 5 {
			t.Errorf("reservation after the cancel = %d, want the released 5", got)
		}
		if got := reserve(t, s, "d", 4); got != 6 {
			t.Errorf("next reservation = %d, want the released 6", got)
		}
		if got := reserve(t, s, "d", 4); got != 8 {
			t.Errorf("next reservation = %d, want 8 above c's 7", got)
		}
	})
	t.Run("CH-50_an_unknown_task_or_empty_series_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			_, err := tx.ReserveNumber(ctx, project, seriesMig, "ghost", 1)
			return err
		})
		if err == nil {
			t.Error("reservation of an unknown task: no error")
		}
		createTasks(t, s, "a")
		err = s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			_, err := tx.ReserveNumber(ctx, project, "", "a", 1)
			return err
		})
		if err == nil {
			t.Error("reservation without a series: no error")
		}
	})
}

// see SCENARIOS CH-51
func TestPRReservations(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "a", "b")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetTaskState(ctx, "a", model.TaskRunning, ""); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "a", Number: 1, Token: "tok"}); err != nil {
			return err
		}
		return tx.SetRunResult(ctx, "r1", model.Result{Kind: model.ResultDonePR, PR: 42})
	})
	reserve(t, s, "a", 3)
	t.Run("CH-51_the_task_of_a_PR_and_its_numbers", func(t *testing.T) {
		task, got, err := s.PRReservations(context.Background(), project, 42)
		if err != nil {
			t.Fatalf("PRReservations: %v", err)
		}
		if task != "a" {
			t.Errorf("task = %q, want a", task)
		}
		if diff := cmp.Diff(map[string][]int{seriesMig: {4}}, got); diff != "" {
			t.Errorf("numbers (-want +got):\n%s", diff)
		}
	})
	t.Run("CH-51_a_PR_of_no_task_has_none", func(t *testing.T) {
		task, got, err := s.PRReservations(context.Background(), project, 7)
		if err != nil {
			t.Fatalf("PRReservations: %v", err)
		}
		if task != "" || len(got) != 0 {
			t.Errorf("PR of no task = %q %v, want none", task, got)
		}
	})
}

// see SCENARIOS CH-50, CH-51: an unreadable or unwritable table is an error, never a number or an empty answer.
func TestReservationFailures(t *testing.T) {
	ctx := context.Background()
	broken := func(t *testing.T) *Store {
		t.Helper()
		s, _ := newStore(t)
		createTasks(t, s, "a")
		if _, err := s.db.ExecContext(ctx, `DROP TABLE number_reservations`); err != nil {
			t.Fatal(err)
		}
		return s
	}
	t.Run("CH-50_unreadable_reservations_refuse_a_number", func(t *testing.T) {
		err := broken(t).Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.ReserveNumber(ctx, project, seriesMig, "a", 1)
			return err
		})
		if err == nil {
			t.Error("ReserveNumber over a missing table: no error")
		}
	})
	t.Run("CH-50_an_unwritable_release_fails_the_cancel", func(t *testing.T) {
		err := broken(t).Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "a", model.TaskCanceled, "")
		})
		if err == nil {
			t.Error("cancel over a missing table: no error")
		}
	})
	t.Run("CH-51_unreadable_reservations_are_an_error", func(t *testing.T) {
		s := broken(t)
		if _, err := s.Reservations(ctx, "a"); err == nil {
			t.Error("Reservations over a missing table: no error")
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET pr = 9 WHERE id = 'a'`); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.PRReservations(ctx, project, 9); err == nil {
			t.Error("PRReservations over a missing table: no error")
		}
	})
	t.Run("CH-51_an_unreadable_task_table_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.db.ExecContext(ctx, `ALTER TABLE tasks RENAME TO tasks_gone`); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.PRReservations(ctx, project, 9); err == nil {
			t.Error("PRReservations over a missing tasks table: no error")
		}
	})
}

// see SCENARIOS CH-74
func TestSeriesReservations(t *testing.T) {
	ctx := context.Background()
	t.Run("CH-74_the_holders_of_a_series_are_listed_by_number_and_a_number_moves_to_a_free_one", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a", "b", "c")
		for _, id := range []string{"a", "b", "c"} {
			reserve(t, s, id, 104)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskState(ctx, "a", model.TaskCanceled, "") })
		want := []Reservation{{Number: 106, Task: "b"}, {Number: 107, Task: "c"}}
		got, err := s.SeriesReservations(ctx, project, seriesMig)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("holders (-want +got):\n%s", diff)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			in, err := tx.SeriesReservations(ctx, project, seriesMig)
			if err != nil {
				return err
			}
			if diff := cmp.Diff(want, in); diff != "" {
				t.Errorf("holders in the transaction (-want +got):\n%s", diff)
			}
			return tx.MoveReservation(ctx, project, seriesMig, 106, 105)
		})
		if diff := cmp.Diff(map[string][]int{seriesMig: {105}}, held(t, s, "b")); diff != "" {
			t.Errorf("held by b (-want +got):\n%s", diff)
		}
	})
	t.Run("CH-74_a_move_onto_a_held_number_or_from_a_free_one_fails", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "a", "b")
		reserve(t, s, "a", 104)
		reserve(t, s, "b", 104)
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.MoveReservation(ctx, project, seriesMig, 106, 105)
		}); err == nil {
			t.Error("move onto a held number: no error")
		}
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.MoveReservation(ctx, project, seriesMig, 109, 108)
		}); !errors.Is(err, ErrNotFound) {
			t.Errorf("move of a free number = %v, want ErrNotFound", err)
		}
	})
	t.Run("CH-74_unreadable_holders_are_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.db.ExecContext(ctx, `DROP TABLE number_reservations`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SeriesReservations(ctx, project, seriesMig); err == nil {
			t.Error("SeriesReservations over a missing table: no error")
		}
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.SeriesReservations(ctx, project, seriesMig)
			return err
		}); err == nil {
			t.Error("Tx.SeriesReservations over a missing table: no error")
		}
	})
}
