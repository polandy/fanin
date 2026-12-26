package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// archiveEnded seeds task id, ends it in state end and archives it, so only its tombstone is left.
func (h *harness) archiveEnded(id model.TaskID, end model.TaskState) {
	h.t.Helper()
	h.addTask(ownerTask(id))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if end == model.TaskDone {
			for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating} {
				if err := tx.SetTaskState(ctx, id, st, ""); err != nil {
					return err
				}
			}
		}
		return tx.SetTaskState(ctx, id, end, "")
	})
	if _, err := h.st.UpdateStats(h.ctx()); err != nil {
		h.t.Fatal(err)
	}
	got, err := h.st.ArchiveTasks(h.ctx(), store.ArchiveBatch{Before: h.clk.Now().Add(time.Second),
		Limit: store.ArchiveBatchTasks, Files: archive.Dir{Path: archive.DirOf(h.path)}})
	if err != nil || got.Tasks != 1 {
		h.t.Fatalf("ArchiveTasks = %+v, %v; want %s archived", got, err, id)
	}
	if _, err := h.st.Task(h.ctx(), id); !errors.Is(err, store.ErrNotFound) {
		h.t.Fatalf("task %s = %v, want it out of the live tasks", id, err)
	}
}

// reportWhileDown stores res for run while no loop runs, behind the project's cursor, so only the resume takes it.
func (h *harness) reportWhileDown(run model.Run, res model.Result) {
	h.t.Helper()
	h.report(run, res)
	seq, err := h.st.LastEventSeq(h.ctx())
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.st.SaveEventCursors(h.ctx(), map[string]int64{projAlpha: seq}); err != nil {
		h.t.Fatal(err)
	}
}

// see SCENARIOS BR-19
func TestArchivedFixTaskCountsAsFinished(t *testing.T) {
	parallel(t)
	const old = model.TaskID("f0")
	for _, tc := range []struct {
		name string
		seed func(r *mergeRig)
		logs int
	}{
		{"archived", func(r *mergeRig) { r.archiveEnded(old, model.TaskDone) }, 0},
		{"unknown", func(*mergeRig) {}, 1},
	} {
		t.Run("BR-19_an_"+tc.name+"_fix_task_queues_the_next_one_on_the_second_naming", func(t *testing.T) {
			r := prRig(t, mergeConfig())
			tc.seed(r)
			r.suspect("a0", suspectPath, old)
			r.withOwner()
			r.start()
			a1, a2 := r.startPR("a1", ""), r.startPR("a2", "")
			r.report(a1, verifyRed("12"))
			r.nudgedWith(a1, 1)
			if got := r.fixTasks(); len(got) != 0 {
				t.Errorf("fix tasks = %v, want none after one naming since the old fix", got)
			}
			r.report(a2, verifyRed("40"))
			r.nudgedWith(a2, 1)
			if got := r.fixTasks(); len(got) != 1 {
				t.Errorf("fix tasks = %v, want one", got)
			}
			if got := strings.Count(r.logs.String(), FixUnknownLog); got != tc.logs {
				t.Errorf("unknown fix task warnings = %d, want %d", got, tc.logs)
			}
		})
	}

	t.Run("BR-19_a_result_resumed_at_the_start_passes_the_archived_fix_task", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.archiveEnded(old, model.TaskDone)
		r.suspect("a0", suspectPath, old)
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.stop()
		r.reportWhileDown(run, verifyRed("12"))
		r.restartWith(func(*fakeRuntime) {})
		r.nudgedWith(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.noQuestions("a1")
	})

	t.Run("BR-19_an_unreadable_fix_task_is_an_error", func(t *testing.T) {
		h, q := queryFaulted(t, testConfig())
		h.suspect("a0", suspectPath, old)
		h.start()
		h.quiet()
		err := h.failedOn(q, "FROM task_tombstones WHERE id", 0, func(ctx context.Context) error {
			return h.s.suspectRed(ctx, h.alpha(), ownerTask("a1"), model.Run{ID: "a1-run", TaskID: "a1"}, verifyRed("12"))
		})
		if !errors.Is(err, errStoreFault) {
			t.Errorf("suspectRed = %v, want the store fault", err)
		}
	})
}

// see SCENARIOS BR-19
func TestArchivedTaskInAFixWait(t *testing.T) {
	parallel(t)
	t.Run("BR-19_an_archived_predecessor_of_the_fix_task_does_not_keep_it_from_the_lane", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.archiveEnded("b1", model.TaskDone)
		h.addTask(model.Task{ID: "x1", Title: fixRedTestX})
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskAfter(ctx, "x1", []model.TaskID{"b1"}) })
		h.tx(func(ctx context.Context, tx *store.Tx) error { return joinFixLane(ctx, tx, []model.TaskID{"x1"}) })
		if !h.task("x1").FixLane {
			t.Error("x1 is outside the fix lane, want it in")
		}
	})

	t.Run("BR-19_an_archived_waiter_is_forgotten_and_the_others_resume", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("w2"))
		h.archiveEnded("w1", model.TaskCanceled)
		h.suspect("w1", suspectPath, "f1")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "w2", model.TaskPaused, ""); err != nil {
				return err
			}
			for _, id := range []model.TaskID{"w1", "w2"} {
				if err := tx.AddSuspectWait(ctx, projAlpha, suspectPath, id); err != nil {
					return err
				}
			}
			return nil
		})
		if err := loopSched(t, h.st, h.clk).resumeFixWaiters(t.Context(), projAlpha, "f1"); err != nil {
			t.Fatal(err)
		}
		if got := h.task("w2").State; got != model.TaskQueued {
			t.Errorf("w2 = %s, want %s", got, model.TaskQueued)
		}
		if got, err := h.st.FixWaiters(t.Context(), "f1"); err != nil || len(got) != 0 {
			t.Errorf("waiters = %v, %v; want none", got, err)
		}
	})

	for _, tc := range []struct {
		name string
		seed func(h *harness)
		want bool
	}{
		{"merged_counts_as_merged", func(h *harness) { h.archiveEnded("f0", model.TaskDone) }, true},
		{"canceled_does_not", func(h *harness) { h.archiveEnded("f0", model.TaskCanceled) }, false},
		{"unknown_does_not", func(*harness) {}, false},
	} {
		t.Run("BR-19_an_archived_fix_the_task_waited_for_"+tc.name, func(t *testing.T) {
			h := newHarness(t, testConfig())
			tc.seed(h)
			h.addTask(ownerTask("a1"))
			h.resumedBehind("a1", "f0")
			got, err := loopSched(t, h.st, h.clk).waitedOnFix(t.Context(), "a1", nil, []model.TaskID{"f1"}, suspectPath)
			if err != nil || got != tc.want {
				t.Errorf("waitedOnFix = %t, %v; want %t", got, err, tc.want)
			}
		})
	}

	t.Run("BR-19_an_unreadable_archived_fix_is_an_error", func(t *testing.T) {
		h, q := queryFaulted(t, testConfig())
		h.addTask(ownerTask("a1"))
		h.resumedBehind("a1", "f0")
		q.set("FROM task_tombstones WHERE id", 0)
		_, err := loopSched(t, h.st, h.clk).waitedOnFix(t.Context(), "a1", nil, []model.TaskID{"f1"}, suspectPath)
		q.set("", 0)
		if !errors.Is(err, errStoreFault) {
			t.Errorf("waitedOnFix = %v, want the store fault", err)
		}
	})
}

// resumedBehind records that id once waited for fix on suspectPath.
func (h *harness) resumedBehind(id, fix model.TaskID) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: projAlpha, TaskID: id,
			Detail: fixWaitText(suspectPath, string(fix))})
		return err
	})
}

// see SCENARIOS BR-20
func TestResumeStopsOnlyTheTaskWithAMissingRow(t *testing.T) {
	parallel(t)
	// downWithReports stops a rig whose a1 and a2 each hold a result only the resume takes.
	downWithReports := func(t *testing.T) (r *mergeRig, a1, a2 model.Run) {
		cfg := mergeConfig()
		gamma := cfg.Projects[0]
		gamma.Name, gamma.Path = projGamma, pathGamma
		cfg.Projects = append(cfg.Projects, gamma)
		r = prRig(t, cfg)
		r.withOwner()
		r.start()
		a1, a2 = r.startPR("a1", ""), r.startPR("a2", "")
		r.stop()
		r.reportWhileDown(a1, verifyRed("12"))
		r.reportWhileDown(a2, verifyRed("40"))
		return r, a1, a2
	}

	t.Run("BR-20_the_task_is_paused_with_a_question_and_the_others_start", func(t *testing.T) {
		r, a1, a2 := downWithReports(t)
		other := ownerTask("g1")
		other.Project = projGamma
		r.addTask(other)
		r.sql(`DELETE FROM task_loop WHERE task_id = 'a1'`)
		r.restartWith(func(*fakeRuntime) {})
		r.nudgedWith(a2, 1)
		r.until(r.runIn(RunID("g1", 1), model.RunWorking))
		const reason = "no task_loop row for task a1"
		if q := r.stuckQuestion("a1"); !strings.Contains(q.Question, reason) {
			t.Errorf("question = %q, want it to name %q", q.Question, reason)
		}
		if got := r.task("a1").State; got != model.TaskPaused {
			t.Errorf("a1 = %s, want %s", got, model.TaskPaused)
		}
		if got := r.lastDetail("a1"); !strings.Contains(got, reason) {
			t.Errorf("detail = %q, want it to name %q", got, reason)
		}
		if got := r.run(a1.ID).State; got != model.RunCanceled {
			t.Errorf("run of a1 = %s, want %s", got, model.RunCanceled)
		}
		if got := r.rt.sent(a1.Worker.Agent); len(got) != 0 {
			t.Errorf("nudges of a1 = %q, want none", got)
		}
		r.noQuestions("a2")
	})

	t.Run("BR-20_a_store_that_cannot_be_read_stops_the_scheduler", func(t *testing.T) {
		r, _, _ := downWithReports(t)
		q := &queryFault{}
		r.storeOpts = append(slices.Clone(r.storeOpts), store.WithReadHook(q.read))
		r.reopen()
		q.set("FROM suspect_tests", 0)
		err := loopSched(t, r.st, r.clk).Run(t.Context())
		q.set("", 0)
		if !errors.Is(err, errStoreFault) {
			t.Errorf("Run = %v, want the store fault", err)
		}
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("a1 = %s, want it untouched in %s", got, model.TaskRunning)
		}
	})
}

// see SCENARIOS BR-20
func TestStopResumed(t *testing.T) {
	parallel(t)
	cause := fmt.Errorf("resume: %w", store.ErrNotFound)
	for _, tc := range []struct{ state, want model.TaskState }{
		{model.TaskGating, model.TaskPaused},
		{model.TaskPostMerge, model.TaskNeedsOwner},
		{model.TaskNeedsOwner, model.TaskNeedsOwner},
	} {
		t.Run("BR-20_a_"+string(tc.state)+"_task_ends_"+string(tc.want), func(t *testing.T) {
			r := prRig(t, mergeConfig())
			r.start()
			r.startPR("a1", "")
			r.stop()
			r.sql(`UPDATE tasks SET state = '` + string(tc.state) + `' WHERE id = 'a1'`)
			if err := loopSched(t, r.st, r.clk).stopResumed(t.Context(), r.alpha(), "a1", cause); err != nil {
				t.Fatal(err)
			}
			if got := r.task("a1").State; got != tc.want {
				t.Errorf("a1 = %s, want %s", got, tc.want)
			}
			moved := tc.state != tc.want
			if got := r.lastDetail("a1") == ResumeStoppedDetail+cause.Error(); got != moved {
				t.Errorf("detail = %q, want the cause named: %t", r.lastDetail("a1"), moved)
			}
		})
	}

	t.Run("BR-20_a_task_without_a_run_stops_the_scheduler_with_the_cause", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("a1"))
		if err := loopSched(t, h.st, h.clk).stopResumed(t.Context(), h.cfg.Projects[0], "a1", cause); !errors.Is(err, cause) {
			t.Errorf("stopResumed = %v, want %v", err, cause)
		}
	})

	for name, match := range map[string]string{"task": "FROM tasks WHERE id", "runs": "FROM runs WHERE task_id"} {
		t.Run("BR-20_an_unreadable_"+name+"_stops_the_scheduler", func(t *testing.T) {
			h, q := queryFaulted(t, testConfig())
			h.addTask(ownerTask("a1"))
			q.set(match, 0)
			err := loopSched(t, h.st, h.clk).stopResumed(t.Context(), h.cfg.Projects[0], "a1", cause)
			q.set("", 0)
			if !errors.Is(err, errStoreFault) {
				t.Errorf("stopResumed = %v, want the store fault", err)
			}
		})
	}
}
