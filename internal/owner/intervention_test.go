package owner

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const fixTwo = model.TaskID("fix2")

// interventions lists the owner_intervened events as "kind task" lines.
func (e *env) interventions(t *testing.T) []string {
	t.Helper()
	evs, err := e.st.EventsAfter(context.Background(), 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventOwnerIntervened {
			out = append(out, ev.Attrs[model.AttrKind]+" "+string(ev.TaskID))
		}
	}
	return out
}

func (e *env) fixTasks(t *testing.T, ids ...model.TaskID) {
	t.Helper()
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		for _, id := range ids {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Title: string(id), Shape: model.ShapePR}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *env) mergeHold(t *testing.T) string {
	t.Helper()
	var id string
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		var err error
		id, err = tx.SetHold(ctx, model.Hold{Project: proj, Kind: model.HoldMerge, Reason: "failed: hook"})
		return err
	})
	return id
}

// TestOwnerInterventionOA52 covers SCENARIOS OA-52: each owner workaround logs one owner_intervened event with its
// kind key and task in the transaction of the command; commands that fail, and fanin's own steps, log none.
func TestOwnerInterventionOA52(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		run  func(t *testing.T, e *env) error
		want []string
	}{
		{"hold_add", func(t *testing.T, e *env) error {
			e.fixTasks(t, fixTask)
			_, err := e.svc.AddCIHold(ctx, proj, fixTask, "red base")
			return err
		}, []string{model.InterventionHoldAdd + " " + fixTask}},
		{"hold_lift", func(t *testing.T, e *env) error {
			return e.svc.LiftHold(ctx, e.mergeHold(t))
		}, []string{model.InterventionHoldLift + " "}},
		{"hold_lift_names_the_fix_task", func(t *testing.T, e *env) error {
			e.fixTasks(t, fixTask)
			id, err := e.svc.AddCIHold(ctx, proj, fixTask, "red base")
			if err != nil {
				return err
			}
			return e.svc.LiftHold(ctx, id)
		}, []string{model.InterventionHoldAdd + " " + fixTask, model.InterventionHoldLift + " " + fixTask}},
		{"hold_fix", func(t *testing.T, e *env) error {
			e.fixTasks(t, fixTask, fixTwo)
			id, err := e.svc.AddCIHold(ctx, proj, fixTask, "red base")
			if err != nil {
				return err
			}
			return e.svc.SetCIHoldFix(ctx, id, fixTwo)
		}, []string{model.InterventionHoldAdd + " " + fixTask, model.InterventionHoldFix + " " + string(fixTwo)}},
		{"task_resume", func(t *testing.T, e *env) error {
			e.to(t, "token budget spent", model.TaskPaused)
			return e.svc.ResumeTask(ctx, taskID, stuckWhy)
		}, []string{model.InterventionTaskResume + " " + string(taskID)}},
		{"task_cancel_with_replacement", func(t *testing.T, e *env) error {
			e.queue(t, map[model.TaskID][]model.TaskID{replID: nil})
			return e.svc.Cancel(ctx, taskID, replID, cancelWhy)
		}, []string{model.InterventionTaskCancelReplace + " " + string(taskID)}},
		{"task_cancel_without_replacement_logs_none", func(t *testing.T, e *env) error {
			return e.svc.Cancel(ctx, taskID, "", cancelWhy)
		}, nil},
		{"task_scope_add", func(t *testing.T, e *env) error {
			e.setScope(t, scopeBase)
			return e.svc.WidenScope(ctx, taskID, []string{docsAll}, "schema")
		}, []string{model.InterventionTaskScopeAdd + " " + string(taskID)}},
		{"task_expedite", func(t *testing.T, e *env) error {
			e.laneTask(t, nextID, laneText, false)
			return e.svc.Expedite(ctx, nextID, whyLane)
		}, []string{model.InterventionTaskExpedite + " " + string(nextID)}},
		{"answer_off_recommendation", func(t *testing.T, e *env) error {
			e.ask(t, model.QuestionDialog, false)
			_, err := e.svc.Answer(ctx, taskID, "2", Ref{})
			return err
		}, []string{model.InterventionAnswerOffRecommendation + " " + string(taskID)}},
		{"answer_matching_the_recommendation_logs_none", func(t *testing.T, e *env) error {
			e.ask(t, model.QuestionDialog, false)
			_, err := e.svc.Answer(ctx, taskID, "1", Ref{})
			return err
		}, nil},
		{"answer_by_fanin_logs_none", func(t *testing.T, e *env) error {
			qid := e.ask(t, model.QuestionDialog, false)
			e.edit(t, func(ctx context.Context, tx *store.Tx) error {
				return tx.AnswerQuestion(ctx, qid, optWait, model.AnsweredByFanin)
			})
			return nil
		}, nil},
		{"auto_answer_logs_none", func(t *testing.T, e *env) error {
			e.to(t, "token budget spent", model.TaskPaused)
			return e.svc.AutoAnswer(ctx, e.stuckOf(t), BuiltinAutonomy().Limits)
		}, nil},
		{"a_refused_command_logs_none", func(t *testing.T, e *env) error {
			e.to(t, "", model.TaskCanceled)
			if err := e.svc.Cancel(ctx, taskID, replID, cancelWhy); err == nil {
				t.Error("Cancel of a canceled task succeeded, want ErrNotCancellable")
			}
			return nil
		}, nil},
	} {
		t.Run("OA-52_"+tc.name, func(t *testing.T) {
			e := newEnv(t)
			if err := tc.run(t, e); err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(tc.want, e.interventions(t)); d != "" {
				t.Errorf("owner_intervened events (-want +got):\n%s", d)
			}
		})
	}
}
