package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

const skeletonTitle = "feat(tui): skeleton"

const suspectPath = "internal/a/a_test.go"

// verifyRed is a blocked result that names suspectPath at line.
func verifyRed(line string) model.Result {
	return model.Result{Kind: model.ResultBlocked, Reason: model.ReasonVerifyRedOutsideDiff,
		Test: suspectPath + ":" + line, Text: "red on main too"}
}

// fixTasks lists the project's suspect-test fix tasks.
func (h *harness) fixTasks() []model.Task {
	h.t.Helper()
	tasks, err := h.st.ProjectTasks(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatal(err)
	}
	return slices.DeleteFunc(tasks, func(t model.Task) bool { return !strings.HasPrefix(t.Title, SuspectFixTitle) })
}

func TestBlockedOwnerClasses(t *testing.T) {
	parallel(t)
	for _, reason := range []model.BlockedReason{model.ReasonNeedsDecision, model.ReasonNeedsSecret} {
		t.Run("BR-3_"+string(reason)+"_asks_the_owner", func(t *testing.T) {
			r := prRig(t, mergeConfig())
			r.withOwner()
			r.start()
			run := r.startPR("a1", "")
			r.report(run, model.Result{Kind: model.ResultBlocked, Reason: reason, Text: "which key?"})
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			if got, want := r.lastDetail("a1"), BlockedDetail+run.Worker.Agent+": which key?"; got != want {
				t.Errorf("task detail = %q, want %q", got, want)
			}
			r.checkStuck(r.stuckQuestion("a1"), []string{owner.StuckResume, owner.StuckMarkDone, owner.StuckCancel},
				"which key?")
			if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
				t.Errorf("nudges = %q, want none", got)
			}
		})
	}
}

func TestBlockedEnvBroken(t *testing.T) {
	parallel(t)
	t.Run("BR-4_env_broken_pauses_the_task_with_only_the_stuck_question", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonEnvBroken, Text: "go is missing"})
		r.until(r.taskIn("a1", model.TaskPaused))
		want := PausedDetail + run.Worker.Agent + ": " + string(model.ReasonEnvBroken) + ": go is missing"
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		r.until(r.runIn(run.ID, model.RunCanceled))
		r.checkStuck(r.stuckQuestion("a1"), []string{owner.StuckResume, owner.StuckCancel}, "go is missing")
	})
}

// restartDrain records a drain_started event, the daemon's restart mark, at the current clock time.
func (h *harness) restartDrain() {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventDrainStarted, Detail: DrainStartedDetail})
		return err
	})
}

func TestBlockedEnvBrokenDaemonRestart(t *testing.T) {
	parallel(t)
	envBroken := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonEnvBroken, Text: "fanind refuses connections"}
	t.Run("BR-7_an_unreadable_event_log_is_an_error_not_no_restart", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		restarted, err := r.s.restartedSince(ctx, time.Time{})
		if !errors.Is(err, context.Canceled) || restarted {
			t.Fatalf("restartedSince = %t, %v, want false and context.Canceled", restarted, err)
		}
	})
	t.Run("BR-7_an_unreadable_task_log_is_an_error_not_a_resume", func(t *testing.T) {
		r := newLearnRig(t, nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		resumed, err := r.s.restartResume(ctx, config.Project{}, model.Task{ID: "a1"}, model.Run{}, model.Result{})
		if !errors.Is(err, context.Canceled) || resumed {
			t.Fatalf("restartResume = %t, %v, want false and context.Canceled", resumed, err)
		}
	})
	t.Run("BR-7_env_broken_in_a_restart_window_is_resumed_once_then_pauses", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.advance(time.Minute)
		r.restartDrain()
		r.report(run, envBroken)
		r.until(r.runIn(run.ID, model.RunCanceled))
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		resumed := r.events("a1", model.EventTaskResumed)
		if len(resumed) != 1 || !strings.HasPrefix(resumed[0], RestartResumeDetail) {
			t.Fatalf("task_resumed details = %q, want one starting %q", resumed, RestartResumeDetail)
		}
		run2 := r.run(RunID("a1", 2))
		r.advance(time.Minute)
		r.restartDrain()
		r.report(run2, envBroken)
		r.until(r.taskIn("a1", model.TaskPaused))
		want := PausedDetail + run2.Worker.Agent + ": " + string(model.ReasonEnvBroken) + ": " + envBroken.Text
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		if n := len(r.events("a1", model.EventTaskResumed)); n != 1 {
			t.Errorf("task_resumed events = %d, want still 1", n)
		}
	})
	t.Run("BR-7_env_broken_without_a_restart_in_the_run_still_pauses", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		r.restartDrain()
		r.advance(time.Minute)
		run := r.startPR("a1", "")
		r.report(run, envBroken)
		r.until(r.taskIn("a1", model.TaskPaused))
		if n := len(r.events("a1", model.EventTaskResumed)); n != 0 {
			t.Errorf("task_resumed events = %d, want 0", n)
		}
	})
}

// untrackedBranches answers that git tracks no path: a red outside the diff names fanin's own file.
type untrackedBranches struct{ fakeBranchWork }

func (*untrackedBranches) Tracked(context.Context, string, string) (bool, error) { return false, nil }

func TestBlockedVerifyRedUntracked(t *testing.T) {
	parallel(t)
	t.Run("VF-57_an_untracked_path_queues_no_project_task_however_often_it_is_named", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.branches = &untrackedBranches{}
		r.withOwner()
		r.start()
		a1 := r.startPR("a1", "")
		a2 := r.startPR("a2", "")
		r.report(a1, verifyRed("12"))
		r.nudgedWith(a1, 1)
		r.report(a2, verifyRed("40"))
		r.nudgedWith(a2, 1)
		if got := r.fixTasks(); len(got) != 0 {
			t.Errorf("fix tasks = %v, want none for a path git does not track", got)
		}
		if got := r.events("a1", model.EventSuspectTest); len(got) != 0 {
			t.Errorf("suspect_test events = %q, want none", got)
		}
	})
}

func TestBlockedVerifyRed(t *testing.T) {
	parallel(t)
	t.Run("BR-2_a_first_naming_records_the_test_and_nudges_the_worker_to_open_the_PR", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, verifyRed("12"))
		text := r.nudgedWith(run, 1)
		want, err := prompt.Render(prompt.NudgeVerifyRed, prompt.Vars{Repo: pathAlpha, Base: baseMain,
			Hint: suspectPath})
		if err != nil {
			t.Fatal(err)
		}
		if text != want {
			t.Errorf("nudge = %q, want %q", text, want)
		}
		r.until(r.runIn(run.ID, model.RunWorking))
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want %s", got, model.TaskRunning)
		}
		if got := r.events("a1", model.EventSuspectTest); !slices.Equal(got, []string{suspectPath}) {
			t.Errorf("suspect_test events = %q, want one for %s", got, suspectPath)
		}
		if got := r.fixTasks(); len(got) != 0 {
			t.Errorf("fix tasks = %v, want none after one naming", got)
		}
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none: the forge CI decides", n)
		}
	})

	t.Run("BR-2_a_second_naming_queues_one_fix_task_and_a_third_none", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		a1 := r.startPR("a1", "")
		a2 := r.startPR("a2", "")
		r.report(a1, verifyRed("12"))
		r.nudgedWith(a1, 1)
		r.report(a2, verifyRed("40"))
		r.nudgedWith(a2, 1)
		fixes := r.fixTasks()
		if len(fixes) != 1 {
			t.Fatalf("fix tasks = %v, want one", fixes)
		}
		fix := fixes[0]
		if fix.Priority != model.PriorityHigh || fix.Shape != model.ShapePR ||
			!strings.Contains(fix.Title, suspectPath) || !strings.Contains(fix.Prompt, "a1") ||
			!strings.Contains(fix.Prompt, "a2") || !strings.Contains(fix.Prompt, digest.SuspectTimeoutHint) {
			t.Errorf("fix task = %+v, want a high PR task on %s naming a1 and a2 and the timeout hint", fix, suspectPath)
		}
		a3 := r.startPR("a3", "")
		r.report(a3, verifyRed("12"))
		r.nudgedWith(a3, 1)
		if got := r.fixTasks(); len(got) != 1 {
			t.Errorf("fix tasks = %v, want still the one", got)
		}
	})

	t.Run("BR-2_the_suspect_fix_spawns_its_own_prompt_and_never_asks_the_picker", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		a1 := r.startPR("a1", "")
		a2 := r.startPR("a2", "")
		r.report(a1, verifyRed("12"))
		r.nudgedWith(a1, 1)
		r.report(a2, verifyRed("40"))
		r.nudgedWith(a2, 1)
		fixes := r.fixTasks()
		if len(fixes) != 1 || !fixes[0].OwnerTask {
			t.Fatalf("fix tasks = %+v, want one with OwnerTask set", fixes)
		}
		fix := fixes[0]
		r.until(r.runIn(RunID(fix.ID, 1), model.RunWorking))
		var got []string
		for _, s := range r.rt.starts() {
			got = append(got, s.Prompt)
		}
		if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, fix.Prompt) }) {
			t.Errorf("spawn prompts = %q, want one carrying the fix text %q", got, fix.Prompt)
		}
		if n := r.pk.calls(); n != 0 {
			t.Errorf("picker calls = %d, want none: a fix task is never picked from TODO.md", n)
		}
	})

	t.Run("BR-5_a_second_verify_red_report_without_an_open_fix_pauses_the_task_with_only_the_stuck_question", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, verifyRed("12"))
		r.nudgedWith(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.addTask(model.Task{ID: "f1", Title: SuspectFixTitle + suspectPath, State: model.TaskCanceled})
		r.suspect("f1", suspectPath, "f1")
		r.report(run, verifyRed("12"))
		r.until(r.taskIn("a1", model.TaskPaused))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, PausedDetail+run.Worker.Agent+": ") ||
			!strings.Contains(got, suspectPath) {
			t.Errorf("task detail = %q, want paused on %s", got, suspectPath)
		}
		if got := r.fixTasks(); len(got) != 1 {
			t.Errorf("fix tasks = %v, want only the canceled one", got)
		}
		r.checkStuck(r.stuckQuestion("a1"), []string{owner.StuckResume, owner.StuckCancel}, suspectPath)
		if got := r.rt.sent(run.Worker.Agent); len(got) != 1 {
			t.Errorf("prompts = %d, want the one nudge", len(got))
		}
	})

	t.Run("BR-2_after_a_finished_fix_task_two_new_namings_queue_the_next", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			old := model.Task{ID: "f1", Project: projAlpha, Shape: model.ShapePR, Title: SuspectFixTitle + suspectPath,
				State: model.TaskCanceled}
			if err := tx.CreateTask(ctx, old); err != nil {
				return err
			}
			return tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: suspectPath, TaskID: "f1",
				FixTask: "f1"})
		})
		a1 := r.startPR("a1", "")
		r.report(a1, verifyRed("12"))
		r.nudgedWith(a1, 1)
		if got := r.fixTasks(); len(got) != 1 {
			t.Fatalf("fix tasks = %v, want only the finished one after one new naming", got)
		}
		a2 := r.startPR("a2", "")
		r.report(a2, verifyRed("12"))
		r.nudgedWith(a2, 1)
		got := r.fixTasks()
		if len(got) != 2 {
			t.Fatalf("fix tasks = %v, want a new one", got)
		}
		fix := got[slices.IndexFunc(got, func(t model.Task) bool { return t.ID != "f1" })]
		if !strings.Contains(fix.Prompt, "a1, a2") || strings.Contains(fix.Prompt, "f1") {
			t.Errorf("fix prompt = %q, want a1 and a2 only", fix.Prompt)
		}
	})

	t.Run("BR-5_an_analysis_task_naming_a_red_test_is_paused_without_a_nudge", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startAnalysis("a1")
		r.report(run, verifyRed("12"))
		r.until(r.taskIn("a1", model.TaskPaused))
		if got := r.lastDetail("a1"); !strings.Contains(got, suspectPath) {
			t.Errorf("task detail = %q, want it to name %s", got, suspectPath)
		}
		if got := r.events("a1", model.EventSuspectTest); !slices.Equal(got, []string{suspectPath}) {
			t.Errorf("suspect_test events = %q, want one", got)
		}
		r.checkStuck(r.stuckQuestion("a1"), []string{owner.StuckResume, owner.StuckCancel}, suspectPath)
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("nudges = %q, want none", got)
		}
	})

	for _, table := range []string{"suspect_tests", tableTimers} {
		t.Run("BR-2_an_unwritable_"+table+"_neither_nudges_nor_pauses", func(t *testing.T) {
			r := prRig(t, mergeConfig())
			r.withOwner()
			r.start()
			run := r.startPR("a1", "")
			r.fault(table, "INSERT")
			r.report(run, verifyRed("12"))
			r.until(r.logged("record suspect test"))
			if got := r.task("a1").State; got != model.TaskRunning {
				t.Errorf("task = %s, want %s", got, model.TaskRunning)
			}
			if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
				t.Errorf("nudges = %q, want none", got)
			}
		})
	}

	t.Run("BR-2_an_unwritable_fix_task_records_nothing", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		a1 := r.startPR("a1", "")
		r.report(a1, verifyRed("12"))
		r.nudgedWith(a1, 1)
		a2 := r.startPR("a2", "")
		r.fault("tasks", "INSERT")
		r.report(a2, verifyRed("12"))
		r.until(r.logged("record suspect test " + suspectPath + " of a2"))
		if got := r.events("a2", model.EventSuspectTest); len(got) != 0 {
			t.Errorf("suspect_test events of a2 = %q, want none", got)
		}
		if got := r.fixTasks(); len(got) != 0 {
			t.Errorf("fix tasks = %v, want none", got)
		}
	})

	t.Run("BR-6_two_tasks_paused_on_the_same_red_test_resume_once_when_its_fix_merges", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		r.report(r.startAnalysis("a1"), verifyRed("12"))
		r.until(r.taskIn("a1", model.TaskPaused))
		r.addTask(model.Task{ID: "a2", Title: "paused before", OwnerTask: true, State: model.TaskPaused})
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.AddSuspectWait(ctx, projAlpha, suspectPath, "a2")
		})
		r.nudgedOnce("a3")
		for _, id := range []model.TaskID{"a1", "a2"} {
			if got := r.events(id, model.EventSuspectWait); !slices.Equal(got, []string{suspectPath}) {
				t.Errorf("suspect_wait events of %s = %q, want the test", id, got)
			}
		}
		fixes := r.fixTasks()
		if len(fixes) != 1 {
			t.Fatalf("fix tasks = %v, want one", fixes)
		}
		fix := fixes[0].ID
		merge := func() {
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: projAlpha, TaskID: fix,
					Detail: MergedDetail + "#9"})
				return err
			})
		}
		merge()
		want := []string{fmt.Sprintf(FixMergedDetail, fix, suspectPath)}
		for _, id := range []model.TaskID{"a1", "a2"} {
			r.until(func() bool { return len(r.events(id, model.EventTaskResumed)) > 0 })
			if got := r.events(id, model.EventTaskResumed); !slices.Equal(got, want) {
				t.Errorf("task_resumed events of %s = %q, want %q", id, got, want)
			}
		}
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			got, err := tx.SuspectWaiters(ctx, projAlpha, suspectPath)
			if err != nil || len(got) != 0 {
				t.Errorf("waiters = %v, %v; want none", got, err)
			}
			return nil
		})
		merge()
		r.quiet()
		for _, id := range []model.TaskID{"a1", "a2"} {
			if got := r.events(id, model.EventTaskResumed); len(got) != 1 {
				t.Errorf("task_resumed events of %s = %q after a second merge, want still one", id, got)
			}
		}
	})

	t.Run("BR-6_a_task_the_owner_resumed_is_not_resumed_again", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startAnalysis("a1")
		r.report(run, verifyRed("12"))
		r.until(r.taskIn("a1", model.TaskPaused))
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "f1", Project: projAlpha, Shape: model.ShapePR,
				State: model.TaskDone, Title: fixTitle}); err != nil {
				return err
			}
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: suspectPath, TaskID: "a9",
				FixTask: "f1"}); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskQueued, "by hand")
		})
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: projAlpha, TaskID: "f1"})
			return err
		})
		r.quiet()
		if got := r.events("a1", model.EventTaskResumed); len(got) != 0 {
			t.Errorf("task_resumed events = %q, want none", got)
		}
	})
}

func TestBlockedOpenPredecessor(t *testing.T) {
	parallel(t)
	const why = "predecessor not on main: feat(tui): skeleton is not merged"
	blocked := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: why}
	t.Run("BR-8_a_task_blocked_on_an_open_predecessor_is_parked_after_it_without_a_question", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		r.addTask(model.Task{ID: "a0", Title: skeletonTitle, Prompt: skeletonTitle,
			State: model.TaskPaused, OwnerTask: true})
		task := ownerTask("a1")
		task.Prompt = "slice 2\n\nNeeds slice 1 (feat(tui): skeleton) on main."
		r.addTask(task)
		r.until(r.runIn(RunID("a1", 1), model.RunWorking))
		run := r.run(RunID("a1", 1))
		r.report(run, blocked)
		r.until(r.runIn(run.ID, model.RunCanceled))
		r.until(r.taskIn("a1", model.TaskQueued))
		if diff := cmp.Diff([]model.TaskID{"a0"}, r.task("a1").After); diff != "" {
			t.Errorf("after mismatch (-want +got):\n%s", diff)
		}
		if n := len(r.events("a1", model.EventTaskResumed)); n != 1 {
			t.Errorf("task_resumed events = %d, want 1", n)
		}
		if qs, err := r.st.OpenTaskQuestions(t.Context(), "a1"); err != nil || len(qs) != 0 {
			t.Errorf("open questions of a1 = %v (err %v), want none", qs, err)
		}
	})
	t.Run("BR-8_a_predecessor_that_is_done_still_asks_the_owner", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		r.addTask(model.Task{ID: "a0", Title: skeletonTitle, State: model.TaskDone, OwnerTask: true})
		task := ownerTask("a1")
		task.Prompt = "Needs slice 1 (feat(tui): skeleton) on main."
		r.addTask(task)
		r.until(r.runIn(RunID("a1", 1), model.RunWorking))
		r.report(r.run(RunID("a1", 1)), blocked)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
	})
}

// openNaming seeds a task of the given state whose title and text name suspectPath; a running one is started for
// real, any other non-terminal state is set directly.
func (h *harness) openNaming(id model.TaskID, state model.TaskState) {
	h.t.Helper()
	task := model.Task{ID: id, Shape: model.ShapePR, Title: "fix(test): stabilise " + suspectPath,
		Prompt: "make " + suspectPath + " deterministic", OwnerTask: true}
	if state.Terminal() {
		task.State = state
	}
	h.addTask(task)
	if state != model.TaskRunning && !state.Terminal() && state != model.TaskQueued {
		h.sql(`UPDATE tasks SET state = '` + string(state) + `' WHERE id = '` + string(id) + `'`)
	}
}

func TestSuspectFixSkipsOpenNamingTask(t *testing.T) {
	parallel(t)
	name := func(t *testing.T, existing model.TaskState) *mergeRig {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		r.openNaming("x1", existing)
		if existing == model.TaskRunning {
			r.until(r.runIn(RunID("x1", 1), model.RunWorking))
		}
		a1 := r.startPR("a1", "")
		a2 := r.startPR("a2", "")
		r.report(a1, verifyRed("12"))
		r.nudgedWith(a1, 1)
		r.report(a2, verifyRed("40"))
		r.nudgedWith(a2, 1)
		return r
	}
	for _, state := range []model.TaskState{model.TaskQueued, model.TaskRunning} {
		t.Run("BR-11_an_open_"+string(state)+"_task_naming_the_test_suppresses_the_fix_task", func(t *testing.T) {
			r := name(t, state)
			if got := r.fixTasks(); len(got) != 0 {
				t.Errorf("fix tasks = %v, want none", got)
			}
			want := []string{fmt.Sprintf(SuspectFixExistsDetail, "x1", suspectPath), suspectPath}
			if got := r.events("a2", model.EventSuspectTest); !slices.Equal(got, want) {
				t.Errorf("suspect_test events of a2 = %q, want %q", got, want)
			}
			if got := r.events("a2", model.EventSuspectWait); !slices.Equal(got, []string{suspectPath}) {
				t.Errorf("suspect_wait events of a2 = %q, want one for %s", got, suspectPath)
			}
		})
	}
	for _, state := range []model.TaskState{model.TaskDone, model.TaskCanceled} {
		t.Run("BR-11_a_"+string(state)+"_task_naming_the_test_does_not_suppress_the_fix_task", func(t *testing.T) {
			r := name(t, state)
			if got := r.fixTasks(); len(got) != 1 {
				t.Errorf("fix tasks = %v, want one", got)
			}
		})
	}
}

func TestOpenNamingTaskStates(t *testing.T) {
	parallel(t)
	states := []model.TaskState{model.TaskBacklog, model.TaskQueued, model.TaskRunning, model.TaskGating,
		model.TaskPostMerge, model.TaskNeedsOwner, model.TaskPaused, model.TaskDone, model.TaskFailed,
		model.TaskCanceled}
	open := map[model.TaskState]bool{model.TaskQueued: true, model.TaskRunning: true, model.TaskGating: true,
		model.TaskPaused: true}
	for _, state := range states {
		t.Run("BR-11_"+string(state), func(t *testing.T) {
			h := newHarness(t, mergeConfig())
			h.addTask(model.Task{ID: "x1", Title: "stabilise " + suspectPath, OwnerTask: true})
			h.addTask(model.Task{ID: "x2", Title: "unrelated", Prompt: "no path", OwnerTask: true})
			h.sql(`UPDATE tasks SET state = '` + string(state) + `' WHERE id IN ('x1', 'x2')`)
			var got, self model.TaskID
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				var err error
				if got, err = openNamingTask(ctx, tx, projAlpha, "a1", suspectPath); err != nil {
					return err
				}
				self, err = openNamingTask(ctx, tx, projAlpha, "x1", suspectPath)
				return err
			})
			if want := open[state]; (got == "x1") != want || (got != "" && got != "x1") {
				t.Errorf("state %s: openNamingTask = %q, want x1 only when open (%v)", state, got, want)
			}
			if self != "" {
				t.Errorf("state %s: the reporting task matched itself: %q", state, self)
			}
		})
	}
}

func TestBlockedEnvBrokenRepeated(t *testing.T) {
	parallel(t)
	envBroken := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonEnvBroken, Text: "eslint: command not found"}
	t.Run("BR-14_a_second_env_broken_on_the_same_cause_asks_a_distinct_explained_question", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, envBroken)
		r.until(r.taskIn("a1", model.TaskPaused))
		first := r.lastDetail("a1")
		if strings.Contains(first, RepeatedEnvDetail) {
			t.Fatalf("first detail = %q, want the plain env_broken pause", first)
		}
		r.resumeTask("a1")
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		run2 := r.run(RunID("a1", 2))
		again := envBroken
		again.Text = "  ESLint: Command not found "
		r.report(run2, again)
		r.until(r.taskIn("a1", model.TaskPaused))
		want := PausedDetail + run2.Worker.Agent + ": " + RepeatedEnvDetail + strings.TrimSpace(again.Text)
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		q := r.stuckQuestion("a1")
		if !strings.Contains(q.Question, RepeatedEnvDetail) || !strings.Contains(q.Question, "ESLint") {
			t.Errorf("question = %q, want the repeated-cause explanation and the cause", q.Question)
		}
		if got := labels(q); !slices.Equal(got, []string{owner.StuckResume, owner.StuckCancel}) {
			t.Errorf("options = %q, want resume and cancel", got)
		}
	})
	t.Run("BR-14_a_second_env_broken_on_another_cause_pauses_plainly", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, envBroken)
		r.until(r.taskIn("a1", model.TaskPaused))
		r.resumeTask("a1")
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		run2 := r.run(RunID("a1", 2))
		other := envBroken
		other.Text = "go is missing"
		r.report(run2, other)
		r.until(r.taskIn("a1", model.TaskPaused))
		want := PausedDetail + run2.Worker.Agent + ": " + string(model.ReasonEnvBroken) + ": go is missing"
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
	})
}
