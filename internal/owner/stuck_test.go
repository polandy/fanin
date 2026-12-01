package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	nextID     = model.TaskID("t2")
	stuckWhy   = "budget raised"
	failDetail = "spawn failed: no herdr"
)

// to moves t1 through states with detail on the last one.
func (e *env) to(t *testing.T, detail string, states ...model.TaskState) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		for i, s := range states {
			d := ""
			if i == len(states)-1 {
				d = detail
			}
			if err := tx.SetTaskState(ctx, taskID, s, d); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// dependent adds t2 queued after t1.
func (e *env) dependent(t *testing.T) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: nextID, Project: proj, Title: "next", Shape: model.ShapePR,
			After: []model.TaskID{taskID}})
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) task(t *testing.T, id model.TaskID) model.Task {
	t.Helper()
	task, err := e.st.Task(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func (e *env) openOf(t *testing.T, id model.TaskID) []model.OwnerQuestion {
	t.Helper()
	qs, err := e.st.OpenQuestions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []model.OwnerQuestion
	for _, q := range qs {
		if q.TaskID == id {
			out = append(out, q)
		}
	}
	return out
}

func labelsOf(q model.OwnerQuestion) []string {
	out := make([]string, 0, len(q.Options))
	for _, o := range q.Options {
		out = append(out, o.Label)
	}
	return out
}

func TestResumeTask(t *testing.T) {
	for _, tc := range []struct {
		name   string
		states []model.TaskState
	}{
		{"OA-11_a_paused_task_is_queued_and_its_run_ends", []model.TaskState{model.TaskPaused}},
		{"OA-11_a_needs_owner_task_is_queued_and_its_run_ends", []model.TaskState{model.TaskNeedsOwner}},
		{"OA-11_a_failed_task_is_queued_and_its_run_ends", []model.TaskState{model.TaskFailed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.to(t, "", tc.states...)
			if err := e.svc.ResumeTask(context.Background(), taskID, stuckWhy); err != nil {
				t.Fatal(err)
			}
			if got := e.state(t); got != model.TaskQueued {
				t.Errorf("task state = %s, want %s", got, model.TaskQueued)
			}
			run, err := e.st.Run(context.Background(), runID)
			if err != nil || run.State != model.RunCanceled {
				t.Errorf("run = %v %v, want %s", run.State, err, model.RunCanceled)
			}
			want := []string{ResumeDetail + ": " + stuckWhy}
			if d := cmp.Diff(want, e.events(t, model.EventTaskResumed)); d != "" {
				t.Errorf("task_resumed events (-want +got):\n%s", d)
			}
		})
	}
	t.Run("OA-11_resume_closes_the_open_question_and_takes_the_default_reason", func(t *testing.T) {
		e := newEnv(t)
		e.ask(t, model.QuestionTranscript, true)
		if err := e.svc.ResumeTask(context.Background(), taskID, " "); err != nil {
			t.Fatal(err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 0 {
			t.Errorf("open questions = %v, want none", qs)
		}
		if d := cmp.Diff([]string{ResumeDetail}, e.events(t, model.EventTaskResumed)); d != "" {
			t.Errorf("task_resumed events (-want +got):\n%s", d)
		}
	})
	t.Run("OA-11_a_running_task_whose_run_never_started_is_queued_and_its_run_ends", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.ResumeTask(context.Background(), taskID, stuckWhy); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("task state = %s, want %s", got, model.TaskQueued)
		}
		if run, err := e.st.Run(context.Background(), runID); err != nil || run.State != model.RunCanceled {
			t.Errorf("run = %v %v, want %s", run.State, err, model.RunCanceled)
		}
	})
	t.Run("OA-11_a_running_task_with_a_worker_is_refused_and_nothing_is_logged", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunWorker(ctx, runID, model.Worker{Agent: "a-1", Pane: "p1"}); err != nil {
				return err
			}
			return tx.SetRunState(ctx, runID, model.RunWorking, "")
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.ResumeTask(context.Background(), taskID, stuckWhy); !errors.Is(err, ErrNotResumable) {
			t.Errorf("ResumeTask = %v, want ErrNotResumable", err)
		}
		if got := e.events(t, model.EventTaskResumed); len(got) != 0 {
			t.Errorf("task_resumed events %v, want none", got)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task state = %s, want %s", got, model.TaskRunning)
		}
	})
	t.Run("OA-11_an_unknown_task", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.ResumeTask(context.Background(), unknown, stuckWhy); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ResumeTask = %v, want ErrNotFound", err)
		}
	})
}

func TestReleaseTask(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state model.TaskState
	}{
		{"OA-12_a_wait_on_a_failed_task_is_dropped", model.TaskFailed},
		{"OA-12_a_wait_on_a_canceled_task_is_dropped", model.TaskCanceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.dependent(t)
			e.to(t, "", tc.state)
			if err := e.svc.ReleaseTask(context.Background(), nextID, "", stuckWhy); err != nil {
				t.Fatal(err)
			}
			if got := e.task(t, nextID).After; len(got) != 0 {
				t.Errorf("after = %v, want none", got)
			}
			want := []string{ReleaseDetail + string(taskID) + ": " + stuckWhy}
			if d := cmp.Diff(want, e.events(t, model.EventTaskReleased)); d != "" {
				t.Errorf("task_released events (-want +got):\n%s", d)
			}
		})
	}
	t.Run("OA-12_a_wait_on_an_open_task_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		if err := e.svc.ReleaseTask(context.Background(), nextID, "", stuckWhy); !errors.Is(err, ErrNotStranded) {
			t.Errorf("ReleaseTask = %v, want ErrNotStranded", err)
		}
		if got := e.task(t, nextID).After; len(got) != 1 {
			t.Errorf("after = %v, want the wait on %s", got, taskID)
		}
		if got := e.events(t, model.EventTaskReleased); len(got) != 0 {
			t.Errorf("task_released events %v, want none", got)
		}
	})
	t.Run("OA-12_drop_after_drops_only_the_named_dead_wait", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		const other = model.TaskID("t3")
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: other, Project: proj, Title: "other", Shape: model.ShapePR}); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, other, model.TaskCanceled, ""); err != nil {
				return err
			}
			return tx.SetTaskAfter(ctx, nextID, []model.TaskID{taskID, other})
		}); err != nil {
			t.Fatal(err)
		}
		e.to(t, "", model.TaskCanceled)
		if err := e.svc.ReleaseTask(context.Background(), nextID, taskID, stuckWhy); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]model.TaskID{other}, e.task(t, nextID).After); diff != "" {
			t.Errorf("after (-want +got):\n%s", diff)
		}
		evs := e.events(t, model.EventTaskReleased)
		if len(evs) != 1 || evs[0] != ReleaseDetail+string(taskID)+": "+stuckWhy {
			t.Errorf("task_released events %+v, want one dropping only %s", evs, taskID)
		}
	})
	t.Run("OA-12_drop_after_of_a_live_wait_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		err := e.svc.ReleaseTask(context.Background(), nextID, taskID, stuckWhy)
		if !errors.Is(err, ErrNotStranded) {
			t.Errorf("ReleaseTask = %v, want ErrNotStranded", err)
		}
		if got := e.task(t, nextID).After; len(got) != 1 {
			t.Errorf("after = %v, want the wait on %s", got, taskID)
		}
		if got := e.events(t, model.EventTaskReleased); len(got) != 0 {
			t.Errorf("task_released events %v, want none", got)
		}
	})
	t.Run("OA-12_drop_after_of_a_task_not_waited_on_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.to(t, "", model.TaskCanceled)
		if err := e.svc.ReleaseTask(context.Background(), nextID, unknown, stuckWhy); !errors.Is(err, ErrNotStranded) {
			t.Errorf("ReleaseTask = %v, want ErrNotStranded", err)
		}
	})
	t.Run("OA-12_a_task_that_is_not_queued_is_refused", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.ReleaseTask(context.Background(), taskID, "", stuckWhy); !errors.Is(err, ErrNotStranded) {
			t.Errorf("ReleaseTask = %v, want ErrNotStranded", err)
		}
	})
	t.Run("OA-12_an_unknown_task", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.ReleaseTask(context.Background(), unknown, "", stuckWhy); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ReleaseTask = %v, want ErrNotFound", err)
		}
	})
}

func TestAskStuck(t *testing.T) {
	t.Run("OA-13_a_failed_task_gets_one_stuck_question_and_a_note", func(t *testing.T) {
		e := newEnv(t)
		fn := &fakeNotifier{}
		e.svc.SetNotifier(fn)
		e.to(t, failDetail, model.TaskFailed)
		asked, err := e.svc.AskStuck(context.Background(), taskID)
		if err != nil || !asked {
			t.Fatalf("AskStuck = %v %v, want asked", asked, err)
		}
		qs := e.openOf(t, taskID)
		if len(qs) != 1 {
			t.Fatalf("open questions = %v, want one", qs)
		}
		q := qs[0]
		if q.Kind != model.QuestionStuck || q.RunID != "" || q.AllowText || q.Recommended != 0 {
			t.Errorf("question = %+v, want a stuck question without run or text, resume recommended", q)
		}
		if want := "t1 is failed: " + failDetail; q.Question != want {
			t.Errorf("question = %q, want %q", q.Question, want)
		}
		if d := cmp.Diff([]string{StuckResume, StuckCancel}, labelsOf(q)); d != "" {
			t.Errorf("options (-want +got):\n%s", d)
		}
		if got := e.state(t); got != model.TaskFailed {
			t.Errorf("task state = %s, want it left %s", got, model.TaskFailed)
		}
		if len(fn.got) != 1 || fn.got[0].TaskID != taskID {
			t.Errorf("notes = %+v, want one for %s", fn.got, taskID)
		}
		if asked, err := e.svc.AskStuck(context.Background(), taskID); err != nil || asked {
			t.Errorf("second AskStuck = %v %v, want not asked", asked, err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 1 {
			t.Errorf("open questions = %d, want still one", len(qs))
		}
	})
	t.Run("OA-13_a_failed_task_with_dependents_offers_release_dependents", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.to(t, failDetail, model.TaskFailed)
		if _, err := e.svc.AskStuck(context.Background(), taskID); err != nil {
			t.Fatal(err)
		}
		want := []string{StuckResume, StuckReleaseDependents, StuckCancel}
		if qs := e.openOf(t, taskID); len(qs) != 1 || !cmp.Equal(want, labelsOf(qs[0])) {
			t.Errorf("questions = %+v, want one with %v", qs, want)
		}
	})
	t.Run("OA-13_a_paused_task_is_asked", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "paused r1: token budget spent", model.TaskPaused)
		if asked, err := e.svc.AskStuck(context.Background(), taskID); err != nil || !asked {
			t.Fatalf("AskStuck = %v %v, want asked", asked, err)
		}
		if qs := e.openOf(t, taskID); len(qs) != 1 || qs[0].Question != "t1 is paused: paused r1: token budget spent" {
			t.Errorf("questions = %+v", qs)
		}
	})
	t.Run("OA-13_a_running_task_is_not_stuck", func(t *testing.T) {
		e := newEnv(t)
		if asked, err := e.svc.AskStuck(context.Background(), taskID); err != nil || asked {
			t.Errorf("AskStuck = %v %v, want not asked", asked, err)
		}
	})
	t.Run("OA-14_a_dependent_of_a_canceled_task_is_asked_to_release", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.to(t, "", model.TaskCanceled)
		if asked, err := e.svc.AskStuck(context.Background(), nextID); err != nil || !asked {
			t.Fatalf("AskStuck = %v %v, want asked", asked, err)
		}
		qs := e.openOf(t, nextID)
		if len(qs) != 1 || qs[0].Question != "t2 waits on canceled t1" {
			t.Fatalf("questions = %+v", qs)
		}
		if d := cmp.Diff([]string{StuckRelease, StuckCancel}, labelsOf(qs[0])); d != "" {
			t.Errorf("options (-want +got):\n%s", d)
		}
		if got := e.task(t, nextID).State; got != model.TaskQueued {
			t.Errorf("t2 = %s, want it left %s", got, model.TaskQueued)
		}
	})
	t.Run("OA-14_a_wait_on_a_paused_task_is_not_stranded", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.to(t, "", model.TaskPaused)
		if asked, err := e.svc.AskStuck(context.Background(), nextID); err != nil || asked {
			t.Errorf("AskStuck = %v %v, want not asked", asked, err)
		}
	})
	t.Run("OA-13_an_unknown_task", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.AskStuck(context.Background(), unknown); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("AskStuck = %v, want ErrNotFound", err)
		}
	})
}

// askStuck makes t1 failed with a dependent t2 and asks both; it returns the IDs of their questions.
func (e *env) askStuck(t *testing.T) (string, string) {
	t.Helper()
	e.dependent(t)
	e.to(t, failDetail, model.TaskFailed)
	ids := make([]string, 0, 2)
	for _, id := range []model.TaskID{taskID, nextID} {
		if _, err := e.svc.AskStuck(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		qs := e.openOf(t, id)
		if len(qs) != 1 {
			t.Fatalf("questions of %s = %v, want one", id, qs)
		}
		ids = append(ids, qs[0].ID)
	}
	return ids[0], ids[1]
}

func TestAnswerStuck(t *testing.T) {
	t.Run("OA-15_resume_queues_the_task_and_delivers_nothing", func(t *testing.T) {
		e := newEnv(t)
		q1, _ := e.askStuck(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{QuestionID: q1}); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskQueued {
			t.Errorf("task state = %s, want %s", got, model.TaskQueued)
		}
		want := []string{ResumeDetail + ": " + StuckAnswerReason + q1}
		if d := cmp.Diff(want, e.events(t, model.EventTaskResumed)); d != "" {
			t.Errorf("task_resumed events (-want +got):\n%s", d)
		}
		if len(e.del.got) != 0 {
			t.Errorf("deliveries = %v, want none", e.del.got)
		}
		if qs := e.openOf(t, taskID); len(qs) != 0 {
			t.Errorf("open questions = %v, want none", qs)
		}
	})
	t.Run("OA-15_release_dependents_releases_the_chain_and_closes_both_questions", func(t *testing.T) {
		e := newEnv(t)
		e.askStuck(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "2", Ref{}); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, nextID).After; len(got) != 0 {
			t.Errorf("t2 after = %v, want none", got)
		}
		if got := e.state(t); got != model.TaskFailed {
			t.Errorf("t1 = %s, want it left %s", got, model.TaskFailed)
		}
		for _, id := range []model.TaskID{taskID, nextID} {
			if qs := e.openOf(t, id); len(qs) != 0 {
				t.Errorf("open questions of %s = %v, want none", id, qs)
			}
		}
	})
	t.Run("OA-15_release_drops_the_wait_of_the_dependent", func(t *testing.T) {
		e := newEnv(t)
		_, q2 := e.askStuck(t)
		if _, err := e.svc.Answer(context.Background(), nextID, "1", Ref{QuestionID: q2}); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, nextID).After; len(got) != 0 {
			t.Errorf("t2 after = %v, want none", got)
		}
		want := []string{ReleaseDetail + string(taskID) + ": " + StuckAnswerReason + q2}
		if d := cmp.Diff(want, e.events(t, model.EventTaskReleased)); d != "" {
			t.Errorf("task_released events (-want +got):\n%s", d)
		}
	})
	t.Run("OA-15_cancel_cancels_the_task", func(t *testing.T) {
		e := newEnv(t)
		e.askStuck(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "3", Ref{}); err != nil {
			t.Fatal(err)
		}
		if got := e.state(t); got != model.TaskCanceled {
			t.Errorf("task state = %s, want %s", got, model.TaskCanceled)
		}
	})
	t.Run("OA-18_an_answer_to_a_dependent_whose_wait_is_gone_resolves_it_with_a_note", func(t *testing.T) {
		e := newEnv(t)
		_, q2 := e.askStuck(t)
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskAfter(ctx, nextID, nil)
		}); err != nil {
			t.Fatal(err)
		}
		d, err := e.svc.Answer(context.Background(), nextID, "1", Ref{QuestionID: q2})
		if err != nil {
			t.Fatalf("Answer = %v, want the question resolved", err)
		}
		if want := StaleAnswer + "t2 is queued"; d.Note != want {
			t.Errorf("note = %q, want %q", d.Note, want)
		}
		if qs := e.openOf(t, nextID); len(qs) != 0 {
			t.Errorf("open questions of t2 = %v, want none", qs)
		}
	})
	t.Run("OA-18_cancel_and_release_on_a_done_task_resolve_the_question_with_a_note", func(t *testing.T) {
		for _, opt := range []string{"1", "2"} {
			e := newEnv(t)
			_, q2 := e.askStuck(t)
			e.setState(t, nextID, model.TaskRunning)
			e.setState(t, nextID, model.TaskDone)
			d, err := e.svc.Answer(context.Background(), nextID, opt, Ref{QuestionID: q2})
			if err != nil {
				t.Fatalf("option %s: Answer = %v, want the question resolved", opt, err)
			}
			if want := StaleAnswer + "t2 is done"; d.Note != want {
				t.Errorf("option %s: note = %q, want %q", opt, d.Note, want)
			}
			if got := e.task(t, nextID).State; got != model.TaskDone {
				t.Errorf("option %s: t2 state = %s, want it left done", opt, got)
			}
			if qs := e.openOf(t, nextID); len(qs) != 0 {
				t.Errorf("option %s: open questions of t2 = %v, want none", opt, qs)
			}
		}
	})
	t.Run("OA-15_an_option_out_of_range_is_invalid", func(t *testing.T) {
		e := newEnv(t)
		e.askStuck(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "5", Ref{}); !errors.Is(err, ErrInvalidAnswer) {
			t.Errorf("Answer = %v, want ErrInvalidAnswer", err)
		}
	})
}

// ciHeld cancels t1 under a ci hold whose fix task it is and asks about it; it returns the hold and question IDs.
func (e *env) ciHeld(t *testing.T) (string, string) {
	t.Helper()
	var hold string
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		var err error
		hold, err = tx.SetHold(ctx, model.Hold{Project: proj, Kind: model.HoldCI, Reason: "fix red CI on main",
			FixTask: taskID})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.to(t, "", model.TaskCanceled)
	if asked, err := e.svc.AskStuck(context.Background(), taskID); err != nil || !asked {
		t.Fatalf("AskStuck = %v %v, want asked", asked, err)
	}
	qs := e.openOf(t, taskID)
	if len(qs) != 1 {
		t.Fatalf("questions = %+v, want one", qs)
	}
	return hold, qs[0].ID
}

func (e *env) activeHolds(t *testing.T) []model.Hold {
	t.Helper()
	hs, err := e.st.Holds(context.Background(), proj)
	if err != nil {
		t.Fatal(err)
	}
	return hs
}

func TestStuckCIHold(t *testing.T) {
	t.Run("MG-8_a_canceled_fix_task_of_an_active_ci_hold_is_asked_keep_or_lift", func(t *testing.T) {
		e := newEnv(t)
		hold, _ := e.ciHeld(t)
		q := e.openOf(t, taskID)[0]
		if want := "t1 is canceled; ci hold " + hold + " still stands: fix red CI on main"; q.Question != want {
			t.Errorf("question = %q, want %q", q.Question, want)
		}
		if d := cmp.Diff([]string{StuckKeepCIHold, StuckLiftCIHold}, labelsOf(q)); d != "" {
			t.Errorf("options (-want +got):\n%s", d)
		}
		if closed, err := e.svc.CloseStale(context.Background(), taskID); err != nil || closed {
			t.Errorf("CloseStale = %v %v, want the question kept while the hold stands", closed, err)
		}
	})
	t.Run("MG-8_lift_ci_hold_lifts_the_hold", func(t *testing.T) {
		e := newEnv(t)
		hold, q := e.ciHeld(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "2", Ref{QuestionID: q}); err != nil {
			t.Fatal(err)
		}
		if hs := e.activeHolds(t); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
		if d := cmp.Diff([]string{"ci hold " + hold + " lifted"}, e.events(t, model.EventHoldLifted)); d != "" {
			t.Errorf("hold_lifted (-want +got):\n%s", d)
		}
	})
	t.Run("MG-8_keep_ci_hold_keeps_the_hold_and_closes_the_question", func(t *testing.T) {
		e := newEnv(t)
		_, q := e.ciHeld(t)
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{QuestionID: q}); err != nil {
			t.Fatal(err)
		}
		if hs := e.activeHolds(t); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept", hs)
		}
		if qs := e.openOf(t, taskID); len(qs) != 0 {
			t.Errorf("open questions = %+v, want none", qs)
		}
	})
	t.Run("MG-8_a_canceled_task_without_a_ci_hold_is_not_stuck", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "", model.TaskCanceled)
		if asked, err := e.svc.AskStuck(context.Background(), taskID); err != nil || asked {
			t.Errorf("AskStuck = %v %v, want not asked", asked, err)
		}
	})
}

// setState moves task id to state.
func (e *env) setState(t *testing.T, id model.TaskID, state model.TaskState) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, id, state, "")
	}); err != nil {
		t.Fatal(err)
	}
}
