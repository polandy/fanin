package owner

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// parkFix puts t1 in the fix lane in state, with a parked question about it.
func (e *env) parkFix(t *testing.T, state model.TaskState) {
	t.Helper()
	ctx := context.Background()
	if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskFixLane(ctx, taskID, false); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, taskID, state, "parked")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AskNote(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, Project: proj, Kind: model.QuestionParked,
		Question: "alpha: fix-lane task t1 is parked", Recommended: 1,
		Options: []model.Option{{Label: "Unpark t1"}, {Label: model.ParkedKeep}}}); err != nil {
		t.Fatal(err)
	}
}

func TestParkedAnswer(t *testing.T) {
	for _, state := range []model.TaskState{model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed} {
		t.Run("CH-8_unpark_queues_a_"+string(state)+"_fix_lane_task", func(t *testing.T) {
			e := newEnv(t)
			e.parkFix(t, state)
			if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{}); err != nil {
				t.Fatal(err)
			}
			if got := e.state(t); got != model.TaskQueued {
				t.Errorf("state = %s, want queued after Unpark", got)
			}
			if n := len(e.openOf(t, taskID)); n != 0 {
				t.Errorf("open questions = %d, want none", n)
			}
		})
		t.Run("CH-8_keep_waiting_leaves_a_"+string(state)+"_fix_lane_task_as_it_is", func(t *testing.T) {
			e := newEnv(t)
			e.parkFix(t, state)
			if _, err := e.svc.Answer(context.Background(), taskID, "2", Ref{}); err != nil {
				t.Fatal(err)
			}
			if got := e.state(t); got != state {
				t.Errorf("state = %s, want %s after Keep waiting", got, state)
			}
		})
	}
}

func TestParkedUnparkWithOlderQuestion(t *testing.T) {
	t.Run("CH-8_unpark_leaves_the_task_running_when_an_older_question_is_open", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		if _, err := e.svc.AskNote(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, Project: proj, Kind: model.QuestionStalled,
			Question: "alpha: the loop stalled", Options: []model.Option{{Label: "Ok"}, {Label: "Later"}}}); err != nil {
			t.Fatal(err)
		}
		e.parkFix(t, model.TaskPaused)
		if _, err := e.svc.Answer(ctx, taskID, "1", Ref{QuestionID: e.open(t).ID}); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("state = %s, want queued after Unpark", got)
		}
		if n := len(e.openOf(t, taskID)); n != 0 {
			t.Errorf("open questions = %d, want none", n)
		}
		if got := e.events(t, model.EventQuestionAsked); len(got) != 2 {
			t.Errorf("question_asked events = %v, want exactly the stalled and the parked question", got)
		}
	})
}
