package owner

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

func (e *env) taskDecisions(t *testing.T) []model.Decision {
	t.Helper()
	ds, err := e.st.TaskDecisions(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	return ds
}

func (e *env) assertOpen(t *testing.T, qid string) {
	t.Helper()
	q, err := e.st.Question(context.Background(), qid)
	if err != nil || !q.AnsweredAt.IsZero() {
		t.Errorf("question = %+v (%v), want it open", q, err)
	}
}

func (e *env) autoAnswer(qid string) error {
	return e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits)
}

// see SCENARIOS AU-3
func TestAU3AutoAnswerStoresDecision(t *testing.T) {
	for _, tc := range []struct {
		class     model.StopClass
		state     model.TaskState
		cause     model.StopCause
		pr        bool
		option    string
		after     model.TaskState
		wantEvent model.EventType
		why       string
	}{
		{model.StopClassTransient, model.TaskPaused, model.StopTransient, false, StuckResume, model.TaskQueued,
			model.EventTaskResumed, "routine: transient, 1 of 2"},
		{model.StopClassBudget, model.TaskPaused, model.StopBudget, false, StuckResume, model.TaskQueued,
			model.EventTaskResumed, "routine: budget, 1 of 1"},
		{model.StopClassWorker, model.TaskPaused, model.StopWorker, false, StuckResume, model.TaskQueued,
			model.EventTaskResumed, "routine: worker, 1 of 1"},
		{model.StopClassUndecided, model.TaskNeedsOwner, model.StopUndecided, false, StuckResume, model.TaskQueued,
			model.EventTaskResumed, "routine: undecided, 1 of 1"},
		{model.StopClassEnv, model.TaskNeedsOwner, model.StopEnv, false, StuckResume, model.TaskQueued,
			model.EventTaskResumed, "routine: env, 1 of 1"},
		{model.StopClassOwnRed, model.TaskPaused, model.StopOwnRed, false, StuckResume, model.TaskQueued,
			model.EventTaskResumed, "routine: own_red, 1 of 1"},
		{model.StopClassGate, model.TaskNeedsOwner, model.StopGate, true, StuckRetryGate, model.TaskRunning,
			model.EventGateRetried, "routine: gate, 1 of 2"},
		{model.StopClassFailed, model.TaskFailed, model.StopWorker, false, StuckResume, model.TaskQueued,
			model.EventTaskResumed, "routine: failed, 1 of 1"},
	} {
		t.Run(string(tc.class), func(t *testing.T) {
			e := newEnv(t)
			e.dependent(t)
			if tc.pr {
				e.reportPR(t)
			}
			qid := e.stoppedOn(t, tc.state, tc.cause)
			q, err := e.st.Question(context.Background(), qid)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.autoAnswer(qid); err != nil {
				t.Fatal(err)
			}
			if got := e.state(t); got != tc.after {
				t.Errorf("task = %s, want %s", got, tc.after)
			}
			if got := e.events(t, tc.wantEvent); len(got) != 1 {
				t.Errorf("%s events = %v, want one", tc.wantEvent, got)
			}
			evs, err := e.st.TaskEventsOfType(context.Background(), taskID, model.EventAutoAnswered)
			if err != nil || len(evs) != 1 || evs[0].Attrs[model.AttrClass] != string(tc.class) ||
				evs[0].Attrs[model.AttrStopCause] != string(tc.cause) || evs[0].Attrs[model.AttrOption] != tc.option {
				t.Errorf("auto_answered = %+v (%v), want class %s, cause %s, option %s", evs, err, tc.class, tc.cause,
					tc.option)
			}
			ds := e.taskDecisions(t)
			if len(ds) != 1 {
				t.Fatalf("decisions = %+v, want one", ds)
			}
			d := ds[0]
			// The stuck question names no run; the answer takes the task's latest.
			want := model.Decision{TaskID: taskID, RunID: runID, Question: q.Question, Options: q.Options,
				Chosen: q.Recommended, Why: tc.why, DecidedBy: model.ActorFanind, State: model.DecisionPending}
			got := model.Decision{TaskID: d.TaskID, RunID: d.RunID, Question: d.Question, Options: d.Options,
				Chosen: d.Chosen, Why: d.Why, DecidedBy: d.DecidedBy, State: d.State}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("decision (-want +got):\n%s", diff)
			}
			if d.Options[d.Chosen].Label != tc.option {
				t.Errorf("chosen = %q, want %q", d.Options[d.Chosen].Label, tc.option)
			}
		})
	}
	t.Run("the_count_includes_this_answer", func(t *testing.T) {
		e := newEnv(t)
		e.earlier(t, model.EventAutoAnswered,
			answered(model.StopClassTransient, model.StopTransient, StuckRetryGate), 1)
		e.to(t, "", model.TaskPaused)
		if err := e.autoAnswer(e.stuckOf(t)); err != nil {
			t.Fatal(err)
		}
		if ds := e.taskDecisions(t); len(ds) != 1 || ds[0].Why != "routine: transient, 2 of 2" {
			t.Errorf("decisions = %+v, want one that is 2 of 2", ds)
		}
	})
	t.Run("a_stale_question_stores_none", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.to(t, "", model.TaskPaused)
		qid := e.stuckOf(t)
		// The task now waits only on a ci hold, so it is no longer stuck while its state stays paused.
		e.edit(t, func(ctx context.Context, tx *store.Tx) error {
			if _, err := tx.SetHold(ctx, model.Hold{Project: proj, Kind: model.HoldCI, FixTask: nextID,
				Reason: "red base"}); err != nil {
				return err
			}
			return tx.AddSuspectWait(ctx, proj, model.HoldCheckKey+"build", taskID)
		})
		if err := e.autoAnswer(qid); !errors.Is(err, ErrAutoRefused) || !strings.Contains(err.Error(), "is stale") {
			t.Fatalf("AutoAnswer = %v, want ErrAutoRefused for a stale question", err)
		}
		if ds := e.taskDecisions(t); len(ds) != 0 {
			t.Errorf("decisions = %+v, want none", ds)
		}
	})
}

// see SCENARIOS AU-3
func TestAU3FailedCommandStoresNothing(t *testing.T) {
	ctx := context.Background()
	path := storetest.Path(t)
	st := storetest.OpenFile(t, path, clock.NewManual(time.Unix(0, 0)), nil)
	e := &env{st: st, svc: New(st, &fakeDeliverer{}, nil), retryable: true}
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: titleNext,
			Shape: model.ShapePR}); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, taskID, model.TaskRunning, "")
	})
	e.to(t, "", model.TaskPaused)
	qid := e.stuckOf(t)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER no_resume BEFORE UPDATE ON tasks
		BEGIN SELECT RAISE(ABORT, 'command refused'); END`); err != nil {
		t.Fatal(err)
	}
	if err := e.autoAnswer(qid); err == nil || !strings.Contains(err.Error(), "command refused") {
		t.Fatalf("AutoAnswer = %v, want the failed command", err)
	}
	e.assertOpen(t, qid)
	if got := e.events(t, model.EventAutoAnswered); len(got) != 0 {
		t.Errorf("auto_answered events = %v, want none", got)
	}
	if ds := e.taskDecisions(t); len(ds) != 0 {
		t.Errorf("decisions = %+v, want none", ds)
	}
}

// see SCENARIOS AU-5
func TestAU5PolicyAsk(t *testing.T) {
	for _, cause := range model.AllStopCauses {
		t.Run(string(cause), func(t *testing.T) {
			e := newEnv(t)
			ask := PolicyAsk
			if err := e.svc.SetAutonomy(context.Background(), proj, AutonomyChange{Policy: &ask}); err != nil {
				t.Fatal(err)
			}
			e.dependent(t)
			qid := e.stoppedOn(t, model.TaskPaused, cause)
			err := e.autoAnswer(qid)
			if !errors.Is(err, ErrAutoRefused) || !strings.Contains(err.Error(), "policy ask") {
				t.Fatalf("AutoAnswer = %v, want ErrAutoRefused: policy ask", err)
			}
			e.assertOpen(t, qid)
			if got := len(e.refusals(t)); got != 0 {
				t.Errorf("auto_refused events = %d, want none", got)
			}
			if ds := e.taskDecisions(t); len(ds) != 0 {
				t.Errorf("decisions = %+v, want none", ds)
			}
		})
	}
}

// see SCENARIOS AU-3
func TestAU3OverturnFanindDecision(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	fu := &fakeFollowUps{}
	e.svc.SetFollowUps(fu)
	e.to(t, "", model.TaskPaused)
	if err := e.autoAnswer(e.stuckOf(t)); err != nil {
		t.Fatal(err)
	}
	ds := e.taskDecisions(t)
	if len(ds) != 1 {
		t.Fatalf("decisions = %+v, want one", ds)
	}
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ConfirmMergedDecisions(ctx, taskID, 7)
		return err
	})
	e.to(t, "", model.TaskRunning, model.TaskDone)
	out, err := e.svc.OverturnDecision(ctx, ds[0].ID, "cancel it instead")
	if err != nil || out.FollowUp == "" || fu.calls != 1 {
		t.Fatalf("OverturnDecision = %+v, %v; follow-ups %d, want one", out, err, fu.calls)
	}
	if d := e.decision(t, ds[0].ID); d.State != model.DecisionOverturned || d.FollowUp != out.FollowUp {
		t.Errorf("decision = %+v, want overturned with the follow-up", d)
	}
}
