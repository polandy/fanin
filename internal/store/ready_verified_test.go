package store

import (
	"context"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// verifiedRig creates predecessor a, finished like a merged task, with the hook events given after its merge, and a
// dependent b that waits on it at the given level.
func verifiedRig(t *testing.T, verified bool, hook ...model.EventType) *Store {
	t.Helper()
	s, _ := newStore(t)
	dep := model.Task{ID: "b", Project: project, Title: "b", Shape: model.ShapePR, After: []model.TaskID{"a"}}
	if verified {
		dep.AfterVerified = []model.TaskID{"a"}
	}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, tk := range []model.Task{task("a"), dep} {
			if err := tx.CreateTask(ctx, tk); err != nil {
				return err
			}
		}
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPostMerge} {
			if err := tx.SetTaskState(ctx, "a", st, ""); err != nil {
				return err
			}
		}
		for _, typ := range append([]model.EventType{model.EventMerged}, hook...) {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: project, TaskID: "a"}); err != nil {
				return err
			}
		}
		return tx.SetTaskState(ctx, "a", model.TaskDone, "")
	})
	return s
}

func TestReadyVerified(t *testing.T) {
	cases := []struct {
		name     string
		verified bool
		hook     []model.EventType
		ready    bool
	}{
		{"CH-65_a_passed_hook_starts_the_verified_dependent", true,
			[]model.EventType{model.EventHookStarted, model.EventHookFinished}, true},
		{"CH-66_a_failed_hook_keeps_the_verified_dependent_waiting", true,
			[]model.EventType{model.EventHookStarted, model.EventHookFailed}, false},
		{"CH-66_a_merge_without_a_hook_event_is_unknown_and_waits", true, nil, false},
		{"CH-66_a_hook_that_only_started_is_unknown_and_waits", true, []model.EventType{model.EventHookStarted}, false},
		{"CH-66_a_failed_hook_after_a_pass_waits", true,
			[]model.EventType{model.EventHookFinished, model.EventHookFailed}, false},
		{"CH-68_plain_after_starts_whatever_the_hook_said", false,
			[]model.EventType{model.EventHookStarted, model.EventHookFailed}, true},
		{"CH-68_plain_after_starts_without_a_hook_event", false, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := verifiedRig(t, c.verified, c.hook...)
			if got := slices.Contains(readyIDs(t, s), "b"); got != c.ready {
				t.Errorf("b ready = %v; want %v", got, c.ready)
			}
		})
	}
	t.Run("CH-64_the_verified_level_survives_a_store_round_trip", func(t *testing.T) {
		s := verifiedRig(t, true)
		got, err := s.Task(context.Background(), "b")
		if err != nil || !slices.Equal(got.AfterVerified, []model.TaskID{"a"}) {
			t.Fatalf("Task(b).AfterVerified = %v, %v; want [a]", got.AfterVerified, err)
		}
	})
}
