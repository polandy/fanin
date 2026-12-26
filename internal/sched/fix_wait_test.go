package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// redTestX is a failing test and fixRedTestX the title of a fix task that names it.
const redTestX, fixRedTestX = "TestX", "fix TestX"

// redJob is the failed check and CI job of goFail's log.
const redJob = "test"

// fixWaitText is the task_resumed detail of a task parked on fixes for key.
func fixWaitText(key, fixes string) string {
	return "fix wait: " + key + " is red outside the diff; waits for fix task " + fixes +
		" to merge, then merge origin/main, run verify and push"
}

// goFail is a red go test job in which each of tests fails.
func goFail(tests ...string) string {
	var b strings.Builder
	for _, name := range tests {
		fmt.Fprintf(&b, "test\tgo test\t2026-12-07T09:00:00Z --- FAIL: %s (0.01s)\n", name)
	}
	return b.String() + "test\tgo test\t2026-12-07T09:00:00Z FAIL\texample.com/p\t0.1s\n"
}

// verifyRedRig is a started rig with an owner service.
func verifyRedRig(t *testing.T) *mergeRig {
	t.Helper()
	r := prRig(t, mergeConfig())
	r.withOwner()
	r.start()
	return r
}

// verifyRedTwice reports the suspect test of run's task twice: the first report gets the nudge.
func (r *mergeRig) verifyRedTwice(run model.Run) {
	r.t.Helper()
	r.report(run, verifyRed("12"))
	r.nudgedWith(run, 1)
	r.until(r.runIn(run.ID, model.RunWorking))
	r.report(run, verifyRed("12"))
}

// parkedOn waits until id is queued behind fixes and checks its one task_resumed event and that nobody was asked.
func (r *mergeRig) parkedOn(id model.TaskID, key string, fixes ...model.TaskID) {
	r.t.Helper()
	r.until(func() bool { return r.task(id).State != model.TaskRunning && r.task(id).State != model.TaskGating })
	task := r.task(id)
	if task.State != model.TaskQueued {
		r.t.Fatalf("task %s = %s (%s), want queued behind %v", id, task.State, r.lastDetail(id), fixes)
	}
	if diff := cmp.Diff(fixes, task.After); diff != "" {
		r.t.Errorf("after of %s (-want +got):\n%s", id, diff)
	}
	want := []string{fixWaitText(key, joinIDs(fixes, ", "))}
	if diff := cmp.Diff(want, r.events(id, model.EventTaskResumed)); diff != "" {
		r.t.Errorf("task_resumed of %s (-want +got):\n%s", id, diff)
	}
	r.noQuestions(id)
}

// asked waits until id stops in state with one open question and checks that it was resumed only resumed times.
func (r *mergeRig) asked(id model.TaskID, state model.TaskState, resumed int) {
	r.t.Helper()
	r.until(func() bool { return r.task(id).State != model.TaskRunning && r.task(id).State != model.TaskGating })
	if got := r.task(id).State; got != state {
		r.t.Fatalf("task %s = %s, want %s with a question", id, got, state)
	}
	r.until(func() bool { return r.questionsOf(id) == 1 })
	if got := r.events(id, model.EventTaskResumed); len(got) != resumed {
		r.t.Errorf("task_resumed of %s = %q, want %d", id, got, resumed)
	}
}

// mergeFix lets the first run of fix report PR pr green and waits for its merge.
func (r *mergeRig) mergeFix(fix model.TaskID, pr int) {
	r.t.Helper()
	green := greenPR()
	green.Number, green.HeadBranch = pr, "fix/"+string(fix)
	r.f.answerFor(green)
	r.until(r.runIn(RunID(fix, 1), model.RunWorking))
	r.report(r.run(RunID(fix, 1)), model.Result{Kind: model.ResultDonePR, PR: pr})
	r.until(r.taskIn(fix, model.TaskDone))
}

func TestVerifyRedWaitsForItsFix(t *testing.T) {
	parallel(t)
	t.Run("BR-15_a_second_report_with_a_queued_fix_task_parks_behind_it_without_a_question", func(t *testing.T) {
		r := verifyRedRig(t)
		run := r.startPR("a1", "")
		r.verifyRedTwice(run)
		r.until(func() bool { return len(r.fixTasks()) == 1 })
		r.parkedOn("a1", suspectPath, r.fixTasks()[0].ID)
		if got := r.run(run.ID).State; got != model.RunCanceled {
			t.Errorf("run = %s, want %s", got, model.RunCanceled)
		}
	})

	t.Run("BR-15_an_open_task_naming_the_test_is_the_fix_the_task_waits_for", func(t *testing.T) {
		r := verifyRedRig(t)
		r.openNaming("x1", model.TaskRunning)
		r.verifyRedTwice(r.startPR("a1", ""))
		r.parkedOn("a1", suspectPath, "x1")
		if got := r.fixTasks(); len(got) != 0 {
			t.Errorf("fix tasks = %v, want none", got)
		}
	})

	t.Run("BR-15_an_earlier_resume_for_another_reason_and_an_ended_task_do_not_stop_the_wait", func(t *testing.T) {
		r := verifyRedRig(t)
		r.openNaming("x1", model.TaskRunning)
		run := r.startPR("a1", "")
		r.addTask(model.Task{ID: "b1", Title: "ended", State: model.TaskCanceled, After: []model.TaskID{"a1"}})
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: projAlpha, TaskID: "a1",
				Detail: "resumed: by hand"})
			return err
		})
		r.verifyRedTwice(run)
		r.until(r.taskIn("a1", model.TaskQueued))
		if diff := cmp.Diff([]model.TaskID{"x1"}, r.task("a1").After); diff != "" {
			t.Errorf("after of a1 (-want +got):\n%s", diff)
		}
		r.noQuestions("a1")
	})

	t.Run("BR-15_an_analysis_task_waits_for_the_fix_too", func(t *testing.T) {
		r := verifyRedRig(t)
		r.openNaming("x1", model.TaskRunning)
		r.nudgedOnce("a2")
		r.report(r.startAnalysis("a1"), verifyRed("12"))
		r.parkedOn("a1", suspectPath, "x1")
	})

	t.Run("BR-15_the_merge_of_the_fix_starts_a_new_run_that_merges_the_base", func(t *testing.T) {
		r := verifyRedRig(t)
		r.openNaming("x1", model.TaskRunning)
		r.verifyRedTwice(r.startPR("a1", ""))
		r.parkedOn("a1", suspectPath, "x1")
		r.mergeFix("x1", prSecond)
		if got := r.startedWith(RunID("a1", 2)); !strings.Contains(got, fixWaitText(suspectPath, "x1")) {
			t.Errorf("next prompt lacks the fix wait:\n%s", got)
		}
		r.noQuestions("a1")
	})

	t.Run("BR-15_without_an_open_fix_task_the_report_pauses_with_a_question", func(t *testing.T) {
		r := verifyRedRig(t)
		run := r.startPR("a1", "")
		r.report(run, verifyRed("12"))
		r.nudgedWith(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.addTask(model.Task{ID: "f1", Title: SuspectFixTitle + suspectPath, State: model.TaskCanceled})
		r.suspect("f1", suspectPath, "f1")
		r.report(run, verifyRed("12"))
		r.asked("a1", model.TaskPaused, 0)
	})

	t.Run("BR-15_the_same_test_red_after_its_fix_merged_asks_even_with_a_new_fix_task", func(t *testing.T) {
		r := verifyRedRig(t)
		r.openNaming("x1", model.TaskRunning)
		r.verifyRedTwice(r.startPR("a1", ""))
		r.parkedOn("a1", suspectPath, "x1")
		r.mergeFix("x1", prSecond)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		r.suspect("a9", suspectPath, "")
		r.report(r.run(RunID("a1", 2)), verifyRed("12"))
		r.asked("a1", model.TaskPaused, 1)
		if got := r.fixTasks(); len(got) != 1 {
			t.Errorf("fix tasks = %v, want the new one", got)
		}
	})

	t.Run("BR-15_a_task_waits_only_once_for_one_fix_task", func(t *testing.T) {
		r := verifyRedRig(t)
		r.openNaming("x1", model.TaskRunning)
		r.verifyRedTwice(r.startPR("a1", ""))
		r.parkedOn("a1", suspectPath, "x1")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskAfter(ctx, "a1", nil); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskEdited, Project: projAlpha, TaskID: "a1"})
			return err
		})
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		r.report(r.run(RunID("a1", 2)), verifyRed("12"))
		r.asked("a1", model.TaskPaused, 1)
	})

	for name, write := range map[string]string{
		"queueing_the_task":        "state ON tasks WHEN NEW.id = 'a1' AND NEW.state = 'queued'",
		"moving_the_fix_to_a_lane": "fix_lane ON tasks WHEN NEW.id = 'x1'",
	} {
		t.Run("BR-15_a_store_error_"+name+"_is_returned_and_leaves_no_half_written_wait", func(t *testing.T) {
			r := verifyRedRig(t)
			r.openNaming("x1", model.TaskRunning)
			run := r.startPR("a1", "")
			r.sql(`CREATE TRIGGER fault_park BEFORE UPDATE OF ` + write + ` BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
			r.verifyRedTwice(run)
			r.until(func() bool { return r.logged("park a1 on fix task x1")() || r.task("a1").State != model.TaskRunning })
			task := r.task("a1")
			if task.State != model.TaskRunning || len(task.After) != 0 {
				t.Errorf("a1 = %s after %v, want running without a wait", task.State, task.After)
			}
			if r.task("x1").FixLane {
				t.Error("x1 is in the fix lane, want it left out with the failed park")
			}
			if got := r.events("a1", model.EventTaskResumed); len(got) != 0 {
				t.Errorf("task_resumed = %q, want none", got)
			}
			r.noQuestions("a1")
		})
	}
}

// see SCENARIOS BR-17
func TestFixWaitNeverBlocksItsFix(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name   string
		serial bool
		before []model.TaskID // the unfinished tasks x1 waits after
	}{
		{"past_the_active_PR_limit", false, nil},
		{"in_a_serial_project", true, nil},
		{"after_the_task_it_waits_on", false, []model.TaskID{"b1"}},
		{"after_the_task_it_waits_on_in_a_serial_project", true, []model.TaskID{"b1"}},
	} {
		t.Run("BR-17_a_queued_fix_outside_the_lane_starts_"+tc.name+"_and_its_merge_resumes_the_waiter", func(t *testing.T) {
			cfg := mergeConfig()
			p := &cfg.Projects[0]
			p.MaxParallel, p.MaxActivePRs, p.Serial = 1, 1, tc.serial
			r := prRig(t, cfg)
			r.withOwner()
			r.start()
			run := r.startPR("a1", "")
			for _, id := range tc.before {
				r.addTask(ownerTask(id))
			}
			r.addTask(model.Task{ID: "x1", Title: "make " + suspectPath + " deterministic", OwnerTask: true, After: tc.before})
			r.assertQueued("x1")
			r.verifyRedTwice(run)
			r.parkedOn("a1", suspectPath, "x1")
			for i, id := range append(tc.before, "x1") {
				if !r.task(id).FixLane {
					t.Errorf("%s is outside the fix lane, want it in", id)
				}
				r.mergeFix(id, prSecond+i)
			}
			r.until(r.runIn(RunID("a1", 2), model.RunWorking))
			r.noQuestions("a1")
		})
	}

	t.Run("BR-17_a_duplicate_stays_behind_the_lane_task_it_duplicates", func(t *testing.T) {
		r := verifyRedRig(t)
		run := r.startPR("a1", "")
		r.setHold(model.HoldStop, "")
		r.addTask(model.Task{ID: "f1", Title: "fix it", FixLane: true, OwnerTask: true})
		r.addTask(model.Task{ID: "x1", Title: "make " + suspectPath + " deterministic", OwnerTask: true})
		r.sql(`UPDATE tasks SET duplicate_of = 'f1' WHERE id = 'x1'`)
		r.verifyRedTwice(run)
		r.parkedOn("a1", suspectPath, "x1")
		if got := r.task("x1"); got.FixLane || got.DuplicateOf != "f1" {
			t.Errorf("x1 lane = %t, duplicate of %q; want it still behind f1", got.FixLane, got.DuplicateOf)
		}
	})
}

// nudgedOnce starts PR task id and reports the suspect test once.
func (r *mergeRig) nudgedOnce(id model.TaskID) {
	r.t.Helper()
	run := r.startPR(id, "")
	r.report(run, verifyRed("40"))
	r.nudgedWith(run, 1)
}

// suspect records a report of test by task whose fix task is fix.
func (r *mergeRig) suspect(task model.TaskID, test string, fix model.TaskID) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: test, TaskID: task, FixTask: fix})
	})
}

func TestVerifyRedWaitCycleAsks(t *testing.T) {
	parallel(t)
	const names = "make " + suspectPath + " deterministic"
	for _, tc := range []struct {
		name string
		seed func(r *mergeRig)
	}{
		{"the_fix_waits_after_the_task", func(r *mergeRig) {
			r.addTask(model.Task{ID: "x1", Title: names, OwnerTask: true, After: []model.TaskID{"a1"}})
		}},
		{"the_fix_waits_through_a_chain", func(r *mergeRig) {
			r.addTask(model.Task{ID: "b1", Title: "between", OwnerTask: true, After: []model.TaskID{"a1"}})
			r.addTask(model.Task{ID: "x1", Title: names, OwnerTask: true, After: []model.TaskID{"b1"}})
		}},
		{"the_fix_waits_through_a_superseded_task", func(r *mergeRig) {
			r.addTask(model.Task{ID: "b1", Title: "replaced", OwnerTask: true, State: model.TaskCanceled})
			r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskSupersededBy(ctx, "b1", "a1") })
			r.addTask(model.Task{ID: "x1", Title: names, OwnerTask: true, After: []model.TaskID{"b1"}})
		}},
		{"the_fix_is_queued_behind_a_duplicate", func(r *mergeRig) {
			r.addTask(model.Task{ID: "b1", Title: "a duplicate", OwnerTask: true, State: model.TaskPaused})
			r.sql(`UPDATE tasks SET duplicate_of = 'a1' WHERE id = 'b1'`)
			r.addTask(model.Task{ID: "x1", Title: names, OwnerTask: true, After: []model.TaskID{"b1"}})
		}},
		{"the_fix_is_paused_on_a_test_the_task_fixes", func(r *mergeRig) {
			r.suspect("x1", "TestOther", "a1")
			r.openNaming("x1", model.TaskPaused)
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.AddSuspectWait(ctx, projAlpha, "TestOther", "x1")
			})
		}},
		{"a_ci_hold_keeps_the_fix_until_the_task_merges", func(r *mergeRig) {
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: "red main", FixTask: "a1"})
				return err
			})
			r.openNaming("x1", model.TaskQueued)
		}},
		{"a_ci_hold_behind_a_stop_hold_keeps_the_fix_until_the_task_merges", func(r *mergeRig) {
			r.setHold(model.HoldStop, "")
			r.setHold(model.HoldCI, "a1")
			r.openNaming("x1", model.TaskQueued)
		}},
		{"the_task_is_the_fix_itself", func(r *mergeRig) {
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				_, _, err := tx.EnterFixLane(ctx, "a1", true, model.FixCause{Tests: []string{suspectPath}}, true)
				return err
			})
		}},
	} {
		t.Run("BR-16_"+tc.name+"_so_the_owner_is_asked", func(t *testing.T) {
			r := verifyRedRig(t)
			run := r.startPR("a1", "")
			r.onLoop(func(context.Context) { tc.seed(r) }) // no step may see a half-seeded wait
			r.verifyRedTwice(run)
			r.asked("a1", model.TaskPaused, 0)
			if got := r.task("a1").After; len(got) != 0 {
				t.Errorf("after of a1 = %v, want none", got)
			}
		})
	}
}

// laneFix is an open fix-lane task with title whose recorded cause is tests, none when empty.
type laneFix struct {
	id    model.TaskID
	title string
	tests []string
}

// repeatRed drives a1 to a second red on the same cause, logged as log, while fixes are open.
func repeatRed(t *testing.T, log string, fixes ...laneFix) *mergeRig {
	t.Helper()
	r, _ := failuresRig(t, "", log)
	run := r.startPR("a1", "")
	for _, f := range fixes {
		r.addTask(model.Task{ID: f.id, Title: f.title, Prompt: f.title, FixLane: true, OwnerTask: true})
		if len(f.tests) > 0 {
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.SetFixCause(ctx, f.id, model.FixCause{Tests: f.tests})
			})
		}
	}
	r.causeRound(run, 1, redJob)
	r.f.answer(causePR(redJob, 2))
	r.report(run, donePR)
	return r
}

func TestBreakerWaitsForTheFix(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name  string
		log   string
		fixes []laneFix
		key   string
		after []model.TaskID
	}{
		{"by_its_cause", goFail("TestX/sub"), []laneFix{{"f1", "make it stable", []string{redTestX}}}, redTestX,
			[]model.TaskID{"f1"}},
		{"by_its_title", goFail(redTestX), []laneFix{{"f1", "after TestXtra, fix TestX.", []string{"TestOther"}}}, redTestX,
			[]model.TaskID{"f1"}},
		{"by_two_fix_tasks", goFail(redTestX, "TestY"), []laneFix{{"f1", fixRedTestX, nil}, {"f2", "fix TestY", nil}},
			"TestX, TestY", []model.TaskID{"f1", "f2"}},
		{"twice_by_one_fix_task", goFail(redTestX, "TestY"), []laneFix{{"f1", "fix TestX and TestY", nil}},
			"TestX, TestY", []model.TaskID{"f1"}},
	} {
		t.Run("GH-101_failing_tests_covered_"+tc.name+"_park_the_task", func(t *testing.T) {
			r := repeatRed(t, tc.log, tc.fixes...)
			r.parkedOn("a1", tc.key, tc.after...)
			if got := r.events("a1", model.EventBreakerOpened); len(got) != 0 {
				t.Errorf("breaker_opened = %q, want none for a wait", got)
			}
		})
	}

	many := make([]string, 25)
	for i := range many {
		many[i] = fmt.Sprintf("TestMany%02d", i)
	}
	for _, tc := range []struct {
		name string
		log  string
		fix  laneFix
	}{
		{"one_uncovered_test", goFail(redTestX, "TestY"), laneFix{"f1", fixRedTestX, nil}},
		{"a_name_that_only_starts_another_name", goFail(redTestX), laneFix{"f1", "fix TestXtra and MyTestX", nil}},
		{"no_readable_test_name", lintLog, laneFix{"f1", fixRedTestX, nil}},
		{"a_red_job_without_test_names_beside_a_covered_one", goFail(redTestX) + lintLog, laneFix{"f1", fixRedTestX, nil}},
		{"a_log_that_was_cut", digest.CutMark + goFail(redTestX), laneFix{"f1", fixRedTestX, nil}},
		{"more_tests_than_the_digest_keeps", goFail(many...), laneFix{"f1", strings.Join(many[:20], " "), nil}},
	} {
		t.Run("GH-101_"+tc.name+"_asks_the_owner", func(t *testing.T) {
			r := repeatRed(t, tc.log, tc.fix)
			r.asked("a1", model.TaskNeedsOwner, 0)
			if got := r.task("a1").After; len(got) != 0 {
				t.Errorf("after of a1 = %v, want none", got)
			}
		})
	}

	for name, extra := range map[string]string{
		"another_failed_check":                 verifyLint,
		"another_workflow_s_check_of_one_name": redJob,
	} {
		t.Run("GH-101_"+name+"_absent_from_the_log_asks_the_owner", func(t *testing.T) {
			r, _ := failuresRig(t, "", goFail(redTestX))
			run := r.startPR("a1", "")
			r.addTask(model.Task{ID: "f1", Title: fixRedTestX, FixLane: true, OwnerTask: true})
			red := func(n int) forge.PR {
				pr := causePR(redJob, n)
				pr.Checks = append(pr.Checks, forge.Check{Name: extra, Workflow: otherCase, State: forge.CheckFailure})
				return pr
			}
			r.f.answer(red(1))
			r.redRound(run, 1)
			r.f.answer(red(2))
			r.report(run, donePR)
			r.asked("a1", model.TaskNeedsOwner, 0)
			if got := r.task("a1").After; len(got) != 0 {
				t.Errorf("after of a1 = %v, want none", got)
			}
		})
	}

	t.Run("GH-101_a_naming_task_outside_the_fix_lane_covers_nothing", func(t *testing.T) {
		r, _ := failuresRig(t, "", goFail(redTestX))
		run := r.startPR("a1", "")
		r.addTask(model.Task{ID: "x1", Title: fixRedTestX, OwnerTask: true})
		r.causeRound(run, 1, redJob)
		r.f.answer(causePR(redJob, 2))
		r.report(run, donePR)
		r.asked("a1", model.TaskNeedsOwner, 0)
	})

	t.Run("GH-101_the_same_cause_after_the_fix_merged_asks_the_owner", func(t *testing.T) {
		r := repeatRed(t, goFail(redTestX), laneFix{"f1", fixRedTestX, nil})
		r.parkedOn("a1", redTestX, "f1")
		r.mergeFix("f1", prSecond)
		next := RunID("a1", 2)
		r.until(r.runIn(next, model.RunWorking))
		r.addTask(model.Task{ID: "f2", Title: "fix TestX again", FixLane: true, OwnerTask: true})
		r.f.answer(causePR(redJob, 3))
		r.report(r.run(next), donePR)
		r.asked("a1", model.TaskNeedsOwner, 1)
	})

	t.Run("GH-101_a_fix_task_that_waits_on_the_task_asks_the_owner", func(t *testing.T) {
		r, _ := failuresRig(t, "", goFail(redTestX))
		run := r.startPR("a1", "")
		r.addTask(model.Task{ID: "f1", Title: fixRedTestX, FixLane: true, OwnerTask: true, After: []model.TaskID{"a1"}})
		r.causeRound(run, 1, redJob)
		r.f.answer(causePR(redJob, 2))
		r.report(run, donePR)
		r.asked("a1", model.TaskNeedsOwner, 0)
	})
}

func TestFixWaitUnreadableStore(t *testing.T) {
	parallel(t)
	const tasksQuery = "FROM tasks WHERE project"
	for _, tc := range []struct {
		name, match string
		skip        int
		want        string
	}{
		{"tasks_fail_the_lane_read", tasksQuery, 0, "read the fix tasks of the red of a1"},
		{"fix_cause_fails_the_lane_read", "FROM fix_causes", 0, "read the fix tasks of the red of a1"},
		{"task_fails_the_park", "FROM tasks WHERE id", 0, "read task a1"},
		{"tasks_fail_the_park", tasksQuery, 1, "read the tasks of alpha"},
		{"events_fail_the_park", "FROM events", 0, "read the fix waits of a1"},
		{"holds_fail_the_cycle_check", "FROM holds", 0, "read the holds of alpha"},
		{"suspect_waits_fail_the_cycle_check", "FROM suspect_waits", 0, "read the tasks waiting on a1"},
	} {
		t.Run("GH-101_unreadable_"+tc.name+"_and_nothing_is_parked", func(t *testing.T) {
			h, q := queryFaulted(t, testConfig())
			h.failLog = &fakeFailLog{log: goFail(redTestX)}
			h.setHold(model.HoldStop, "")
			h.addTask(ownerTask("a1"))
			h.addTask(model.Task{ID: "f1", Title: fixRedTestX, FixLane: true, OwnerTask: true})
			h.start()
			h.quiet()
			run := model.Run{ID: RunID("a1", 1), TaskID: "a1"}
			h.s.readCIDigest(t.Context(), h.alpha(), run, prNumber)
			var parked bool
			err := h.failedOn(q, tc.match, tc.skip, func(ctx context.Context) error {
				var err error
				parked, err = h.s.parkRedOnFix(ctx, h.alpha(), run, prNumber,
					[]string{redJob})
				return err
			})
			if parked || !errors.Is(err, errStoreFault) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("parkRedOnFix = %t, %v; want an error containing %q", parked, err, tc.want)
			}
			if got := h.task("a1").After; len(got) != 0 {
				t.Errorf("after of a1 = %v, want none", got)
			}
		})
	}
}

func TestLiveSuspectFixUnreadableStore(t *testing.T) {
	parallel(t)
	for name, match := range map[string]string{"suspect_tests": "FROM suspect_tests", "project_tasks": "FROM tasks WHERE project"} {
		t.Run("BR-15_unreadable_"+name+"_are_an_error_not_a_missing_fix_task", func(t *testing.T) {
			h, q := queryFaulted(t, testConfig())
			h.start()
			h.quiet()
			err := h.failedOn(q, match, 0, func(ctx context.Context) error {
				return h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
					_, err := liveSuspectFix(ctx, tx, projAlpha, suspectPath)
					return err
				})
			})
			if !errors.Is(err, errStoreFault) {
				t.Errorf("liveSuspectFix = %v, want the store fault", err)
			}
		})
	}
}

// see SCENARIOS BR-17
func TestJoinFixLane(t *testing.T) {
	parallel(t)
	t.Run("BR-17_every_unfinished_task_of_the_chain_joins_once_with_predecessors_first", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("c1"))
		h.addTask(ownerTask("d1"))
		h.addTask(model.Task{ID: "e1", Title: "ended", State: model.TaskCanceled})
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskSupersededBy(ctx, "e1", "c1") })
		h.addTask(model.Task{ID: "b1", Title: "left", After: []model.TaskID{"e1"}})
		h.addTask(model.Task{ID: "b2", Title: "right", After: []model.TaskID{"c1", "d1"}})
		h.sql(`UPDATE tasks SET state = 'done' WHERE id = 'd1'`)
		h.addTask(model.Task{ID: "x1", Title: fixRedTestX, After: []model.TaskID{"b1", "b2"}})
		h.tx(func(ctx context.Context, tx *store.Tx) error { return joinFixLane(ctx, tx, []model.TaskID{"x1"}) })
		want := []model.TaskID{"c1", "b1", "b2", "x1"}
		for i, id := range want {
			if !h.task(id).FixLane || i > 0 && h.task(id).FixLaneSeq <= h.task(want[i-1]).FixLaneSeq {
				t.Errorf("%s in lane = %t at %d, want it in the lane behind its predecessors", id, h.task(id).FixLane,
					h.task(id).FixLaneSeq)
			}
		}
		for _, id := range []model.TaskID{"e1", "d1"} {
			if h.task(id).FixLane {
				t.Errorf("%s has ended but joined the fix lane", id)
			}
		}
	})

	t.Run("BR-17_an_unreadable_predecessor_is_an_error", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("b1"))
		h.addTask(model.Task{ID: "x1", Title: fixRedTestX, After: []model.TaskID{"b1"}})
		h.sql(`UPDATE tasks SET duplicate_of = 'gone' WHERE id = 'b1'`)
		err := h.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			return joinFixLane(ctx, tx, []model.TaskID{"x1"})
		})
		if !errors.Is(err, store.ErrNotFound) || h.task("x1").FixLane {
			t.Errorf("joinFixLane = %v with x1 in lane %t, want ErrNotFound and nothing moved", err, h.task("x1").FixLane)
		}
	})
}
