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

const (
	optLater    = "Later"
	parkedText  = "alpha: fix-lane task t1 is parked"
	unparkLabel = "Unpark t1"
	blockerText = "alpha: the review of PR #7 needs your decision:\n"
	plainFile   = "internal/gate/gate.go"
)

// blockerAsk pauses t1 and asks its blocker question over the blockers of ids, recommending option rec.
func (e *env) blockerAsk(t *testing.T, rec int, ids ...string) string {
	t.Helper()
	text := blockerText
	for _, id := range ids {
		text += id + ": the name misleads (evidence: a.go; done when: renamed)\n"
	}
	if e.state(t) != model.TaskPaused {
		if e.state(t) == model.TaskQueued {
			e.to(t, "", model.TaskRunning)
		}
		e.stop(t, model.TaskPaused, model.StopBlocker)
	}
	var qid string
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		var err error
		qid, err = tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: taskID, RunID: runID, Project: proj,
			Kind: model.QuestionBlocker, Cause: model.StopBlocker, AllowText: true, Question: text,
			Options: []model.Option{{Label: model.BlockerFix}, {Label: model.BlockerAccept}}, Recommended: rec})
		return err
	})
	return qid
}

// stop moves t1 to state with a stop of cause.
func (e *env) stop(t *testing.T, state model.TaskState, cause model.StopCause) {
	t.Helper()
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		if cause == "" {
			return tx.SetTaskState(ctx, taskID, state, "stopped")
		}
		return tx.SetTaskStateCause(ctx, taskID, state, cause, "stopped")
	})
}

func (e *env) answeredAs(t *testing.T, qid, answer string) {
	t.Helper()
	q, err := e.st.Question(context.Background(), qid)
	if err != nil || q.Answer != answer || q.AnsweredBy != model.AnsweredByFanin {
		t.Errorf("question = %q by %q (%v), want %q by %q", q.Answer, q.AnsweredBy, err, answer, model.AnsweredByFanin)
	}
}

// see SCENARIOS AU-3
func TestAU3BlockerFix(t *testing.T) {
	e := newEnv(t)
	qid := e.blockerAsk(t, 0, "B1")
	if err := e.autoAnswer(qid); err != nil {
		t.Fatal(err)
	}
	e.answeredAs(t, qid, model.BlockerFix)
	if got := e.state(t); got != model.TaskQueued {
		t.Errorf("task = %s, want %s", got, model.TaskQueued)
	}
	if d := cmp.Diff([]string{BlockerFixDetail + ": " + AutoAnswerReason + qid}, e.events(t, model.EventTaskResumed)); d != "" {
		t.Errorf("task_resumed events (-want +got):\n%s", d)
	}
	if d := cmp.Diff([]string{"auto-answered t1: " + model.BlockerFix}, e.events(t, model.EventAutoAnswered)); d != "" {
		t.Errorf("auto_answered events (-want +got):\n%s", d)
	}
	ds := e.taskDecisions(t)
	if len(ds) != 1 || ds[0].DecidedBy != model.ActorFanind || ds[0].Why != "routine: blocker, 1 of 1" {
		t.Errorf("decisions = %+v, want one by fanind", ds)
	}
}

// see SCENARIOS AU-32
func TestAU32BlockerAcceptRefused(t *testing.T) {
	e := newEnv(t)
	qid := e.blockerAsk(t, 1, "B1")
	if err := e.autoAnswer(qid); !errors.Is(err, ErrAutoRefused) {
		t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
	}
	e.assertOpen(t, qid)
	if d := cmp.Diff([]string{string(model.StopClassGuard)}, e.refusedClasses(t)); d != "" {
		t.Errorf("auto_refused classes (-want +got):\n%s", d)
	}
	if got := e.state(t); got != model.TaskPaused {
		t.Errorf("task = %s, want it still %s", got, model.TaskPaused)
	}
}

// see SCENARIOS AU-3, AU-8
func TestAU3BlockerOncePerBlocker(t *testing.T) {
	e := newEnv(t)
	if err := e.autoAnswer(e.blockerAsk(t, 0, "B1")); err != nil {
		t.Fatal(err)
	}
	again := e.blockerAsk(t, 0, "B2", "B1")
	if err := e.autoAnswer(again); !errors.Is(err, ErrAutoRefused) {
		t.Fatalf("AutoAnswer of B1 again = %v, want ErrAutoRefused", err)
	}
	e.assertOpen(t, again)
	q, err := e.st.Question(context.Background(), again)
	if err != nil || !strings.Contains(q.Question, sameBlockerText) {
		t.Errorf("question = %q (%v), want it to name the limit", q.Question, err)
	}
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.AnswerQuestion(ctx, again, model.BlockerFix, model.AnsweredByOwner)
	})
	fresh := e.blockerAsk(t, 0, "B3")
	if err := e.autoAnswer(fresh); err != nil {
		t.Fatalf("AutoAnswer of a new blocker = %v", err)
	}
	e.answeredAs(t, fresh, model.BlockerFix)
}

// see SCENARIOS AU-3
func TestAU3BlockerWithoutIDsRefused(t *testing.T) {
	e := newEnv(t)
	qid := e.blockerAsk(t, 0)
	if err := e.autoAnswer(qid); !errors.Is(err, ErrAutoRefused) {
		t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
	}
	e.assertOpen(t, qid)
}

// see SCENARIOS AU-3
func TestAU3BlockerThatCannotBeQueuedIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, e *env)
	}{
		{"a_moved_task", func(t *testing.T, e *env) { e.to(t, "", model.TaskRunning) }},
		{"another_open_question", func(t *testing.T, e *env) {
			e.edit(t, func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: taskID, Project: proj, Kind: model.QuestionStalled,
					Cause: model.StopOther, Question: "alpha: the loop stalled",
					Options: []model.Option{{Label: "Ok"}, {Label: optLater}}})
				return err
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			qid := e.blockerAsk(t, 0, "B1")
			tc.change(t, e)
			if err := e.autoAnswer(qid); !errors.Is(err, ErrAutoRefused) {
				t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
			}
			e.assertOpen(t, qid)
			if d := cmp.Diff([]string{string(model.StopClassBlocker)}, e.refusedClasses(t)); d != "" {
				t.Errorf("auto_refused classes (-want +got):\n%s", d)
			}
			if ds := e.taskDecisions(t); len(ds) != 0 {
				t.Errorf("decisions = %+v, want none", ds)
			}
		})
	}
}

// see SCENARIOS AU-3, CH-8
func TestAU3Parked(t *testing.T) {
	for _, tc := range []struct {
		name string
		rec  int
		want model.TaskState
	}{
		{"keep_waiting_closes_the_question_and_moves_nothing", 1, model.TaskPaused},
		{"unpark_queues_the_fix_task", 0, model.TaskQueued},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			qid := e.parkedAsk(t, tc.rec)
			q, err := e.st.Question(context.Background(), qid)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.autoAnswer(qid); err != nil {
				t.Fatal(err)
			}
			e.answeredAs(t, qid, q.Options[tc.rec].Label)
			if got := e.state(t); got != tc.want {
				t.Errorf("task = %s, want %s", got, tc.want)
			}
			if got := e.events(t, model.EventAutoAnswered); len(got) != 1 {
				t.Errorf("auto_answered events = %v, want one", got)
			}
			if ds := e.taskDecisions(t); len(ds) != 1 || ds[0].Why != "routine: parked, 1 of 1" {
				t.Errorf("decisions = %+v, want one", ds)
			}
		})
	}
	t.Run("once_per_task", func(t *testing.T) {
		e := newEnv(t)
		if err := e.autoAnswer(e.parkedAsk(t, 1)); err != nil {
			t.Fatal(err)
		}
		again := e.parkedAsk(t, 1)
		if err := e.autoAnswer(again); !errors.Is(err, ErrAutoRefused) {
			t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
		}
		e.assertOpen(t, again)
	})
}

// parkedAsk puts t1 as a paused fix-lane task with a parked question recommending option rec.
func (e *env) parkedAsk(t *testing.T, rec int) string {
	t.Helper()
	if e.state(t) != model.TaskPaused {
		e.edit(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskFixLane(ctx, taskID, false)
		})
		e.pause(t)
	}
	id, err := e.svc.AskNote(context.Background(), model.OwnerQuestion{Cause: model.StopParked, TaskID: taskID,
		Project: proj, Kind: model.QuestionParked, Question: parkedText, Recommended: rec,
		Options: []model.Option{{Label: unparkLabel}, {Label: model.ParkedKeep}}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// see SCENARIOS AU-3
func TestAU3FailedCommandLeavesTheQuestionOpen(t *testing.T) {
	for _, tc := range []struct {
		name string
		ask  func(t *testing.T, e *env) string
	}{
		{string(model.QuestionBlocker), func(t *testing.T, e *env) string { return e.blockerAsk(t, 0, "B1") }},
		{string(model.QuestionParked), func(t *testing.T, e *env) string { return e.parkedAsk(t, 0) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			path := storetest.Path(t)
			st := storetest.OpenFile(t, path, clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)), nil)
			e := &env{st: st, svc: New(st, &fakeDeliverer{}, nil), retryable: true}
			e.edit(t, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: titleNext,
					Shape: model.ShapePR}); err != nil {
					return err
				}
				if err := tx.SetTaskState(ctx, taskID, model.TaskRunning, ""); err != nil {
					return err
				}
				return tx.CreateRun(ctx, model.Run{ID: runID, TaskID: taskID, Number: 1})
			})
			qid := tc.ask(t, e)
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
			if ds := e.taskDecisions(t); len(ds) != 0 {
				t.Errorf("decisions = %+v, want none", ds)
			}
		})
	}
}

// see SCENARIOS AU-31
func TestAU31SharedPathIsGuard(t *testing.T) {
	const shared = "scripts/scenario-open.txt"
	for _, tc := range []struct {
		name    string
		paths   []string
		routine bool
	}{
		{"a_shared_file", []string{shared}, false},
		{"a_shared_file_beside_a_plain_one", []string{plainFile, shared}, false},
		{"a_plain_file", []string{plainFile}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(model.OwnerQuestion{Kind: model.QuestionScope, Cause: model.StopScope, WidenPaths: tc.paths,
				Options: []model.Option{{Label: model.ScopeWiden}}}, model.Task{}, ClassProject{SharedPaths: []string{shared}})
			want := model.StopClassGuard
			if tc.routine {
				want = model.StopClassScope
			}
			if got.Class != want || got.Routine != tc.routine {
				t.Errorf("Classify = %+v, want class %s routine %v", got, want, tc.routine)
			}
		})
	}
}

// see SCENARIOS AU-3
func TestAU3ParkedBesideTheOwnersStopStaysOpen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause model.StopCause
		// kind is the open owner-only question beside the parked one; empty seeds none, so the stop cause alone holds.
		kind model.QuestionKind
	}{
		{"secret", model.StopSecret, model.QuestionStuck},
		{"mockup", model.StopApproval, model.QuestionMockup},
		{"permission", model.StopOther, model.QuestionPermission},
		{"gated", model.StopRelease, model.QuestionGated},
		{"cause_other", model.StopOther, model.QuestionStuck},
		{"owner_only_cause_without_its_question", model.StopSecret, ""},
		{"cause_other_without_its_question", model.StopOther, ""},
		{"routine_cause_beside_an_open_question", model.StopTransient, model.QuestionMockup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			var parked, other string
			e.edit(t, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.SetTaskFixLane(ctx, taskID, false); err != nil {
					return err
				}
				if err := tx.SetTaskStateCause(ctx, taskID, model.TaskNeedsOwner, tc.cause, "stopped"); err != nil {
					return err
				}
				var err error
				if tc.kind != "" {
					if other, err = tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: taskID, Project: proj, Kind: tc.kind,
						Cause: tc.cause, Question: "alpha: yours to decide",
						Options: []model.Option{{Label: "Ok"}, {Label: optLater}}}); err != nil {
						return err
					}
				}
				parked, err = tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: taskID, Project: proj,
					Kind: model.QuestionParked, Cause: model.StopParked, Question: parkedText,
					Options: []model.Option{{Label: unparkLabel}, {Label: model.ParkedKeep}}})
				return err
			})
			if err := e.autoAnswer(parked); !errors.Is(err, ErrAutoRefused) {
				t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
			}
			e.assertOpen(t, parked)
			if other != "" {
				e.assertOpen(t, other)
			}
			if got := e.state(t); got != model.TaskNeedsOwner {
				t.Errorf("task = %s, want it still %s", got, model.TaskNeedsOwner)
			}
			if d := cmp.Diff([]string{string(model.StopClassParked)}, e.refusedClasses(t)); d != "" {
				t.Errorf("auto_refused classes (-want +got):\n%s", d)
			}
			if ds := e.taskDecisions(t); len(ds) != 0 {
				t.Errorf("decisions = %+v, want none", ds)
			}
		})
	}
}

// see SCENARIOS AU-3, AU-1
func TestAU3BlockerAfterALaterStopStaysOpen(t *testing.T) {
	for _, cause := range []model.StopCause{model.StopOther, model.StopBudget, model.StopSecret, ""} {
		t.Run("cause_"+string(cause), func(t *testing.T) {
			e := newEnv(t)
			qid := e.blockerAsk(t, 0, "B1")
			e.to(t, "", model.TaskQueued, model.TaskRunning)
			e.stop(t, model.TaskPaused, cause)
			if err := e.autoAnswer(qid); !errors.Is(err, ErrAutoRefused) {
				t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
			}
			e.assertOpen(t, qid)
			if d := cmp.Diff([]string{string(model.StopClassBlocker)}, e.refusedClasses(t)); d != "" {
				t.Errorf("auto_refused classes (-want +got):\n%s", d)
			}
			if got := e.state(t); got != model.TaskPaused {
				t.Errorf("task = %s, want it still %s", got, model.TaskPaused)
			}
		})
	}
}

// The stop can change after the check before the transaction, so these call the answer alone.
// see SCENARIOS AU-3
func TestAU3StopIsCheckedInTheAnswersTransaction(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ask    func(t *testing.T, e *env) string
		answer func(e *env, q model.OwnerQuestion) error
	}{
		{string(model.QuestionBlocker), func(t *testing.T, e *env) string { return e.blockerAsk(t, 0, "B1") },
			func(e *env, q model.OwnerQuestion) error {
				return e.svc.answerBlocker(context.Background(), q, Delivery{Text: model.BlockerFix}, "test")
			}},
		{string(model.QuestionParked), func(t *testing.T, e *env) string { return e.parkedAsk(t, 0) },
			func(e *env, q model.OwnerQuestion) error {
				_, err := e.svc.answerParked(context.Background(), q, Delivery{Text: unparkLabel},
					model.AnsweredByFanin, "test")
				return err
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			qid := tc.ask(t, e)
			e.to(t, "", model.TaskRunning)
			e.stop(t, model.TaskPaused, model.StopOther)
			q, err := e.st.Question(context.Background(), qid)
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.answer(e, q); !errors.Is(err, ErrAutoRefused) {
				t.Fatalf("answer = %v, want ErrAutoRefused", err)
			}
			e.assertOpen(t, qid)
			if got := e.state(t); got != model.TaskPaused {
				t.Errorf("task = %s, want it still %s", got, model.TaskPaused)
			}
		})
	}
}
