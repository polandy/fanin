package owner

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	laneID   = model.TaskID("t3")
	whyLane  = "unblocks the release"
	laneText = "fix the red base"
)

// laneTask adds queued task id with the prompt text; a lane task is one that already holds the fix lane.
func (e *env) laneTask(t *testing.T, id model.TaskID, text string, lane bool, states ...model.TaskState) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Title: string(id), Prompt: text, Shape: model.ShapePR,
			OwnerTask: lane, FixLane: lane}); err != nil {
			return err
		}
		for _, s := range states {
			if err := tx.SetTaskState(ctx, id, s, ""); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestExpedite(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-32_a_queued_task_with_its_own_text_joins_the_fix_lane_as_an_owner_task", func(t *testing.T) {
		e := newEnv(t)
		e.laneTask(t, nextID, laneText, false)
		if err := e.svc.Expedite(ctx, nextID, whyLane); err != nil {
			t.Fatal(err)
		}
		got := e.task(t, nextID)
		if !got.FixLane || !got.OwnerTask || got.State != model.TaskQueued {
			t.Errorf("task = lane %v owner %v state %s, want a queued owner task in the fix lane", got.FixLane,
				got.OwnerTask, got.State)
		}
		want := []string{model.ExpediteDetail + whyLane}
		if d := cmp.Diff(want, e.events(t, model.EventTaskExpedited)); d != "" {
			t.Errorf("task_expedited events (-want +got):\n%s", d)
		}
	})
	t.Run("OA-32_a_queued_task_without_text_stays_a_picked_task", func(t *testing.T) {
		e := newEnv(t)
		e.laneTask(t, nextID, "", false)
		if err := e.svc.Expedite(ctx, nextID, whyLane); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, nextID); !got.FixLane || got.OwnerTask {
			t.Errorf("task = lane %v owner %v, want lane without owner", got.FixLane, got.OwnerTask)
		}
	})
	t.Run("OA-32_a_paused_task_is_queued_again_in_the_lane", func(t *testing.T) {
		e := newEnv(t)
		e.laneTask(t, nextID, laneText, false, model.TaskRunning, model.TaskPaused)
		if err := e.svc.Expedite(ctx, nextID, whyLane); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, nextID); !got.FixLane || got.State != model.TaskQueued {
			t.Errorf("task = lane %v state %s, want queued in the lane", got.FixLane, got.State)
		}
	})
	t.Run("OA-32_the_lane_task_itself_may_be_expedited_again", func(t *testing.T) {
		e := newEnv(t)
		e.laneTask(t, laneID, laneText, true)
		if err := e.svc.Expedite(ctx, laneID, whyLane); err != nil {
			t.Errorf("Expedite = %v, want nil: no other task holds the lane", err)
		}
	})
	for _, tc := range []struct {
		name   string
		states []model.TaskState
		id     model.TaskID
		reason string
		want   error
	}{
		{"a_running_task_is_refused", nil, taskID, whyLane, ErrNotExpeditable},
		{"a_done_task_is_refused", []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPostMerge,
			model.TaskDone}, nextID, whyLane, ErrNotExpeditable},
		{"a_cancelled_task_is_refused", []model.TaskState{model.TaskCanceled}, nextID, whyLane, ErrNotExpeditable},
		{"an_unknown_task_is_not_found", nil, "nope", whyLane, store.ErrNotFound},
		{"a_missing_reason_is_refused", nil, nextID, " ", ErrReasonRequired},
	} {
		t.Run("OA-32_"+tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.laneTask(t, nextID, laneText, false, tc.states...)
			if err := e.svc.Expedite(ctx, tc.id, tc.reason); !errors.Is(err, tc.want) {
				t.Errorf("Expedite = %v, want %v", err, tc.want)
			}
			for _, id := range []model.TaskID{taskID, nextID} {
				if e.task(t, id).FixLane {
					t.Errorf("%s is in the fix lane, want it unchanged", id)
				}
			}
			if got := e.events(t, model.EventTaskExpedited); len(got) != 0 {
				t.Errorf("task_expedited events %v, want none", got)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		states []model.TaskState
	}{
		{"a_running_lane_task", []model.TaskState{model.TaskRunning}},
		{"a_queued_lane_task_that_waits_for_a_slot", nil},
		{"a_paused_lane_task", []model.TaskState{model.TaskRunning, model.TaskPaused}},
	} {
		t.Run("CH-21_a_busy_lane_with_"+tc.name+"_queues_the_expedite_after_it", func(t *testing.T) {
			e := newEnv(t)
			e.laneTask(t, laneID, laneText, true, tc.states...)
			e.laneTask(t, nextID, laneText, false)
			if err := e.svc.Expedite(ctx, nextID, whyLane); err != nil {
				t.Fatalf("Expedite = %v, want it queued, not refused", err)
			}
			next, first := e.task(t, nextID), e.task(t, laneID)
			if !next.FixLane || next.FixLaneSeq <= first.FixLaneSeq {
				t.Errorf("lane order = %s %d, %s %d, want %s after %s", laneID, first.FixLaneSeq, nextID, next.FixLaneSeq,
					nextID, laneID)
			}
			if got := e.events(t, model.EventTaskExpedited); len(got) != 1 {
				t.Errorf("task_expedited events %v, want one", got)
			}
		})
	}
	t.Run("CH-21_expediting_again_keeps_the_place_in_the_lane", func(t *testing.T) {
		e := newEnv(t)
		e.laneTask(t, laneID, laneText, false)
		e.laneTask(t, nextID, laneText, false)
		for _, id := range []model.TaskID{laneID, nextID, laneID} {
			if err := e.svc.Expedite(ctx, id, whyLane); err != nil {
				t.Fatal(err)
			}
		}
		if a, b := e.task(t, laneID).FixLaneSeq, e.task(t, nextID).FixLaneSeq; a == 0 || a >= b {
			t.Errorf("lane order = %s %d, %s %d, want the first expedite first", laneID, a, nextID, b)
		}
	})
	t.Run("CH-23_a_store_error_while_queueing_is_reported_and_changes_nothing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		st, err := store.Open(ctx, path, clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		e := &env{st: st, svc: New(st, &fakeDeliverer{}, nil)}
		e.laneTask(t, laneID, laneText, true)
		e.laneTask(t, nextID, laneText, false)
		db, err := sql.Open("sqlite", "file:"+path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if _, err := db.ExecContext(ctx, `CREATE TRIGGER lane_fault BEFORE UPDATE OF fix_lane ON tasks
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
			t.Fatal(err)
		}
		err = e.svc.Expedite(ctx, nextID, whyLane)
		if err == nil || !strings.Contains(err.Error(), "injected fault") {
			t.Errorf("Expedite = %v, want the store's error", err)
		}
		if e.task(t, nextID).FixLane {
			t.Errorf("%s is in the fix lane, want it unchanged", nextID)
		}
		if got := e.events(t, model.EventTaskExpedited); len(got) != 0 {
			t.Errorf("task_expedited events %v, want none", got)
		}
	})
	t.Run("OA-32_a_finished_lane_task_does_not_hold_a_slot", func(t *testing.T) {
		e := newEnv(t)
		e.laneTask(t, laneID, laneText, true, model.TaskRunning, model.TaskGating, model.TaskPostMerge, model.TaskDone)
		e.laneTask(t, nextID, laneText, false)
		if err := e.svc.Expedite(ctx, nextID, whyLane); err != nil {
			t.Errorf("Expedite = %v, want nil", err)
		}
	})
	t.Run("OA-32_a_store_write_error_is_returned_not_swallowed", func(t *testing.T) {
		st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		err = New(st, &fakeDeliverer{}, nil).Expedite(ctx, nextID, whyLane)
		if err == nil || errors.Is(err, store.ErrNotFound) || errors.Is(err, ErrNotExpeditable) {
			t.Errorf("Expedite on a closed store = %v, want the store's error", err)
		}
	})
}
