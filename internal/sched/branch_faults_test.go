package sched

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// readOpenTasks is in the error of a failed read of the open tasks.
const readOpenTasks = "read the open tasks"

// readArmed is in the error of a failed read of the armed timers.
const readArmed = "read the armed timers"

// queryFault fails the store queries that contain match, after the first skip of them and a query containing after.
type queryFault struct {
	mu    sync.Mutex
	after string
	seen  bool
	match string
	skip  int
}

func (q *queryFault) read(query string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.after != "" && !q.seen {
		q.seen = strings.Contains(query, q.after)
		return nil
	}
	if q.match == "" || !strings.Contains(query, q.match) {
		return nil
	}
	if q.skip > 0 {
		q.skip--
		return nil
	}
	return errStoreFault
}

func (q *queryFault) set(match string, skip int) { q.setAfter("", match, skip) }

func (q *queryFault) setAfter(after, match string, skip int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.after, q.seen, q.match, q.skip = after, false, match, skip
}

// queryFaulted is a harness on cfg, not started yet, whose store fails the queries its fault is set to.
func queryFaulted(t *testing.T, cfg config.Config) (*harness, *queryFault) {
	h := newHarness(t, cfg)
	q := &queryFault{}
	h.storeOpts = append(h.storeOpts, store.WithReadHook(q.read))
	h.reopen()
	h.unchecked.Store(true)
	return h, q
}

// failedOn runs step on the loop with the queries containing match failing after the first skip; it returns step's error.
func (h *harness) failedOn(q *queryFault, match string, skip int, step func(context.Context) error) error {
	h.t.Helper()
	var err error
	h.onLoop(func(ctx context.Context) {
		if terr := h.touched(ctx); terr != nil {
			h.t.Error(terr)
		}
		q.set(match, skip)
		err = step(ctx)
		q.set("", 0)
	})
	return err
}

// see SCENARIOS WD-8
func TestUnreadableStoreBranches(t *testing.T) {
	parallel(t)
	const (
		holdsQuery  = "FROM holds"
		runsQuery   = "FROM runs WHERE task_id"
		taskQuery   = "FROM tasks WHERE id"
		tasksQuery  = "FROM tasks WHERE project"
		timersQuery = "FROM timers"
		qsQuery     = "FROM owner_questions"
		dupsQuery   = "WHERE duplicate_of"
		eventsQuery = "FROM events e WHERE e.seq IN ("
		slotsQuery  = "FROM lane_slots"
		resQuery    = "FROM resources"
		readLane    = "read the occupants of lane"
		readTaskA1  = "read task a1"
		readHolds   = "read the holds"
		failReady   = "read the ready tasks"
		failTasks   = "read the tasks of"
	)
	for _, c := range []struct {
		name  string
		setup func(*harness)
		match string
		skip  int
		step  func(*harness, context.Context) error
		want  string
	}{
		{"armed_timers_fail_arming_the_ci_holds", nil, timersQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.armCIHolds(ctx, projAlpha) }, readArmed},
		{"task_fails_its_reconcile", nil, taskQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.reconcile(ctx, "a1") }, readTaskA1},
		{"runs_fail_a_cancel", nil, runsQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.cancelled(ctx, h.alpha(), "a1") }, "runs of cancelled task a1"},
		{"runs_fail_the_green_note_of_a_fix_task", addLaneTask, runsQuery, 0,
			func(h *harness, ctx context.Context) error {
				return h.s.tellFixGreen(ctx, h.alpha(), model.Hold{FixTask: "l1"})
			}, "read the runs of l1"},
		{"ready_tasks_fail_the_fix_lane_pick", addForeignWait, taskQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.fixLaneTask(ctx, h.alpha()); return err },
			failReady},
		{"tasks_fail_the_next_pick", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.nextTask(ctx, h.alpha()); return err },
			failTasks},
		{"tasks_fail_the_fix_lane_pick", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.fixLaneTask(ctx, h.alpha()); return err },
			failTasks},
		{"tasks_fail_the_hold_fix_pick", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.holdFixTask(ctx, h.alpha()); return err },
			failTasks},
		{"tasks_fail_the_start_now_pick", addStartNow, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.startNowTask(ctx, h.alpha()); return err },
			failTasks},
		{"ready_tasks_fail_the_start_now_pick", addStartNowWait, taskQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.startNowTask(ctx, h.alpha()); return err },
			failReady},
		{"ready_tasks_fail_the_next_pick", addForeignWait, taskQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.nextTask(ctx, h.alpha()); return err },
			failReady},
		{"ready_tasks_fail_the_hold_fix_pick", addForeignWait, taskQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.holdFixTask(ctx, h.alpha()); return err },
			failReady},
		{"ready_tasks_fail_the_stall_watch", addForeignWait, taskQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.watchStall(ctx, h.alpha()) }, failReady},
		{"tasks_fail_an_admission", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error {
				_, err := h.s.admit(ctx, h.alpha(), model.Task{ID: "a1"})
				return err
			},
			failTasks},
		{"tasks_fail_the_stall_watch", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.watchStall(ctx, h.alpha()) }, failTasks},
		{"tasks_fail_a_raised_stall", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.raiseStall(ctx, h.alpha(), nil, 0) }, failTasks},
		{"tasks_fail_the_liveness_read", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error {
				_, _, err := h.s.livenessInput(ctx, h.alpha())
				return err
			}, failTasks},
		{"tasks_fail_the_invariant_check", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { _, err := h.s.checkInvariants(ctx, h.alpha()); return err }, failTasks},
		{"tasks_fail_the_load", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { _, err := h.s.load(ctx, h.alpha()); return err }, failTasks},
		{"tasks_fail_the_slots_of_a_gate_return", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { _, err := h.s.returnMax(ctx, h.alpha(), "a1"); return err }, failTasks},
		{"tasks_fail_the_paused_lane_fill", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.fillPausedLane(ctx, h.alpha()) }, failTasks},
		{"tasks_fail_the_gated_watch", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.watchGated(ctx, h.alpha()) }, failTasks},
		{"runs_fail_the_liveness_read", addLaneTask, "FROM runs WHERE task_id IN (", 0,
			func(h *harness, ctx context.Context) error {
				_, _, err := h.s.livenessInput(ctx, h.alpha())
				return err
			},
			"read the runs of the tasks"},
		{"ended_slots_fail_the_liveness_read", nil, "SELECT r.slot, r.state, t.state", 0,
			func(h *harness, ctx context.Context) error {
				_, _, err := h.s.livenessInput(ctx, h.alpha())
				return err
			},
			"read the slots of the ended tasks"},
		{"ended_slots_fail_the_stall_watch", nil, "SELECT r.slot, r.state, t.state", 0,
			func(h *harness, ctx context.Context) error { return h.s.watchStall(ctx, h.alpha()) },
			"read the slots of the ended tasks"},
		{"start_now_marks_fail_the_start_now_pick", nil, "WHERE start_now = 1", 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.startNowTask(ctx, h.alpha()); return err },
			"read the start now tasks"},
		{"ready_tasks_fail_the_liveness_read", addForeignWait, taskQuery, 0,
			func(h *harness, ctx context.Context) error {
				_, _, err := h.s.livenessInput(ctx, h.alpha())
				return err
			}, failReady},
		{"tasks_fail_the_park_watch", withOwner, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.watchFixPark(ctx, h.alpha()) }, failTasks},
		{"fix_queued_events_fail_the_fix_lane_note", nil, eventsQuery, 0, noteLaneTask, "read the fix_queued events"},
		{"expedites_fail_the_fix_lane_note", nil, eventsQuery, 1, noteLaneTask, "read the expedites"},
		{"lane_slots_fail_the_lane_waits", addLaneOccupant, slotsQuery, 1, laneWaitsOf, readLane},
		{"holds_fail_the_wait_of_a_ready_lane_task", addLaneWaiter, holdsQuery, 0, laneWaitsOf, readHolds},
		{"fix_queued_events_fail_the_liveness_pass", addLaneTask, eventsQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.liveness(ctx, h.alpha()) }, "read the fix_queued events"},
		{"holds_fail_the_hold_fix_pick", addLaneOccupant, holdsQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.holdFixTask(ctx, h.alpha()); return err },
			readHolds},
		{"task_fails_the_reaped_task", addLaneTask, taskQuery, 0, reapedTask, `read task "l1"`},
		{"runs_fail_the_reaped_task", addLaneTask, runsQuery, 0, reapedTask, "read the runs of l1"},
		{"resources_fail_the_worker_reap", nil, resQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.reapWorkers(ctx) }, "read the open resources"},
		{"event_cursor_fails_the_reconcile_pass", nil, "MAX(seq), 0) FROM events", 0, duePass, "read the event cursor"},
		{"resources_fail_the_salvages_of_the_reconcile_pass", nil, resQuery, 0, duePass, "read the open worktrees"},
		{"resources_fail_the_worker_reap_of_the_reconcile_pass", nil, resQuery, 1, duePass, "read the open resources"},
		{"holds_fail_the_fix_lane_pick", addLaneTask, holdsQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.fixLaneTask(ctx, h.alpha()); return err },
			readHolds},
		{"task_fails_the_fix_lane_holders", addLaneOccupant, taskQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.fixLaneTask(ctx, h.alpha()); return err },
			errStoreFault.Error()},
		{"lane_slots_fail_the_fix_lane_holders", addLaneTask, slotsQuery, 0,
			func(h *harness, ctx context.Context) error { _, _, err := h.s.fixLaneTask(ctx, h.alpha()); return err },
			readLane},
		{"lane_slots_fail_the_invariant_check", addLaneTask, slotsQuery, 0,
			func(h *harness, ctx context.Context) error { _, err := h.s.checkInvariants(ctx, h.alpha()); return err },
			readLane},
		{"holds_fail_the_invariant_check", addLaneOccupant, holdsQuery, 0,
			func(h *harness, ctx context.Context) error { _, err := h.s.checkInvariants(ctx, h.alpha()); return err },
			readHolds},
		{"tasks_fail_a_fill", withOwner, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { return h.s.fill(ctx, h.alpha()) }, errStoreFault.Error()},
		{"open_questions_fail_the_next_auto_answer", withOwner, qsQuery, 0,
			func(h *harness, ctx context.Context) error { _, err := h.s.nextAutoAnswer(ctx); return err },
			"read the open questions"},
		{"task_fails_a_task_state_event", nil, taskQuery, 0,
			storeEvent(model.Event{Type: model.EventTaskState, Project: projAlpha, TaskID: "a1"}), readTaskA1},
		{"holds_fail_a_hook_end_without_a_result_file", nil, holdsQuery, 0,
			func(h *harness, ctx context.Context) error {
				return h.s.hookEnded(ctx, mergeJob{p: h.alpha(), run: model.Run{ID: RunID("a1", 1), TaskID: "a1"}, pr: 7})
			}, readHolds},
		{"holds_fail_a_nothing_report", nil, holdsQuery, 0,
			func(h *harness, ctx context.Context) error {
				return h.s.nothingReported(ctx, h.alpha(), model.Run{ID: RunID("a1", 1), TaskID: "a1"}, "none")
			}, readHolds},
		{"tasks_fail_the_holder_read", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error {
				_, err := h.s.holderOf(ctx, h.alpha(), "a1", "/held")
				return err
			}, failTasks},
		{"tasks_fail_the_clash_read", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { _, err := h.s.clashRead(ctx, h.alpha(), 7); return err },
			failTasks},
		{"tasks_fail_the_clash_wait_read", nil, tasksQuery, 0,
			func(h *harness, ctx context.Context) error { _, err := h.s.clashResumeRead(ctx, h.alpha()); return err },
			failTasks},
		{"task_fails_the_live_run_read", nil, taskQuery, 0,
			func(h *harness, ctx context.Context) error {
				_, _, err := h.s.liveRun(ctx, "a1", RunID("a1", 1))
				return err
			},
			readTaskA1},
		{"armed_timers_fail_a_hold_set_event", nil, timersQuery, 0,
			storeEvent(model.Event{Type: model.EventHoldSet, Project: projAlpha, TaskID: "a1"}), readArmed},
		{"questions_fail_a_question_answered_event", nil, qsQuery, 0,
			storeEvent(model.Event{Type: model.EventQuestionAnswered, Project: projAlpha, TaskID: "a1", RunID: RunID("a1", 1)}),
			"read the questions of a1"},
		{"duplicates_fail_a_merged_event", nil, dupsQuery, 0,
			storeEvent(model.Event{Type: model.EventMerged, Project: projAlpha, TaskID: "a1"}), errStoreFault.Error()},
		{"nothing_but_a_duplicate_of_a_task_without_runs_notes_no_worker", addDuplicate, "", 0,
			storeEvent(model.Event{Type: model.EventFixDuplicate, Project: projAlpha, TaskID: "d2"}), ""},
	} {
		t.Run("WD-8_unreadable_"+c.name, func(t *testing.T) {
			h, q := queryFaulted(t, testConfig())
			if c.setup != nil {
				c.setup(h)
			}
			h.start()
			h.quiet()
			err := h.failedOn(q, c.match, c.skip, func(ctx context.Context) error { return c.step(h, ctx) })
			if c.want == "" && err != nil || c.want != "" && (!errors.Is(err, errStoreFault) || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("step = %v, want an error containing %q", err, c.want)
			}
		})
	}
}

// noteLaneTask notes a fix lane of one open task.
func noteLaneTask(h *harness, ctx context.Context) error {
	return h.s.noteFixLane(ctx, h.alpha(), model.LivenessInput{Tasks: []model.Task{{ID: "l1", State: model.TaskQueued, FixLane: true}}})
}

// laneWaitsOf reads the waits of the ready lane tasks.
func laneWaitsOf(h *harness, ctx context.Context) error {
	v, err := h.s.view(ctx, h.alpha())
	if err != nil {
		return err
	}
	_, _, err = h.s.laneWaits(ctx, h.alpha(), v, model.WaitsFor{})
	return err
}

// addLaneWaiter is addLaneOccupant with a second, ready lane task l2.
func addLaneWaiter(h *harness) {
	addLaneOccupant(h)
	task := ownerTask("l2")
	task.FixLane = true
	h.addTask(task)
}

// reapedTask reads l1 as the resource reaper does.
func reapedTask(h *harness, ctx context.Context) error {
	_, err := h.s.reapTaskOf(ctx, map[model.TaskID]reapTask{}, "l1")
	return err
}

// duePass runs a reconcile pass that is due now.
func duePass(h *harness, ctx context.Context) error {
	h.s.reconcileAt = time.Time{}
	return h.s.reconcileAll(ctx)
}

func withOwner(h *harness) { h.withOwner() }

// storeEvent is the step that applies ev on the loop.
func storeEvent(ev model.Event) func(*harness, context.Context) error {
	return func(h *harness, ctx context.Context) error { return h.s.onStoreEvent(ctx, ev) }
}

// addDuplicate queues d1 and its duplicate d2 behind a hold that keeps both from dispatch.
func addDuplicate(h *harness) {
	h.setHold(model.HoldStop, "")
	h.addTask(ownerTask("d1"))
	h.addTask(ownerTask("d2"))
	h.sql(`UPDATE tasks SET duplicate_of = 'd1' WHERE id = 'd2'`)
}

// addLaneTask queues fix-lane task l1 behind a hold that keeps it from dispatch.
func addLaneTask(h *harness) {
	h.setHold(model.HoldStop, "")
	task := ownerTask("l1")
	task.FixLane = true
	h.addTask(task)
}

// addForeignWait adds lane task l1 behind a task of another project, which no read of alpha's tasks holds.
func addForeignWait(h *harness) {
	h.setHold(model.HoldStop, "")
	h.addTask(inProject(ownerTask("b1"), projBash))
	task := ownerTask("l1")
	task.FixLane, task.After = true, []model.TaskID{"b1"}
	h.addTask(task)
}

// addStartNow is addLaneTask with l1 marked to start now.
func addStartNow(h *harness) {
	addLaneTask(h)
	h.startNow("l1")
}

// addStartNowWait is addForeignWait with l1 marked to start now.
func addStartNowWait(h *harness) {
	addForeignWait(h)
	h.startNow("l1")
}

// addLaneOccupant is addLaneTask with l1 recorded in a fix lane slot.
func addLaneOccupant(h *harness) {
	addLaneTask(h)
	h.sql(`INSERT INTO lane_slots (task_id, project, lane, since) VALUES ('l1', 'alpha', 'fix', 1)`)
}

func TestPureBranches(t *testing.T) {
	t.Run("WD-10_a_reconciled_detail_of_no_late_lead_is_not_late", func(t *testing.T) {
		if isLateReason("gate: green") {
			t.Error("isLateReason(gate: green) = true, want false")
		}
	})
	t.Run("WD-30_a_closed_task_keeps_no_undriven_episode", func(t *testing.T) {
		u := undrivenState{passes: map[model.TaskID]int{"a1": 1, "a2": 1}, flagged: map[model.TaskID]bool{"a1": true, "a2": true}}
		u.keep(map[model.TaskID]bool{"a2": true})
		if len(u.passes) != 1 || u.passes["a2"] != 1 || len(u.flagged) != 1 || !u.flagged["a2"] {
			t.Errorf("episodes = %v, %v, want those of the open a2 only", u.passes, u.flagged)
		}
	})
	t.Run("WD-14_the_deadlock_text_names_the_first_skips_and_counts_the_rest", func(t *testing.T) {
		var skips []model.Skip
		for range stalledListMax + 2 {
			skips = append(skips, model.Skip{Task: "a1"})
		}
		if got := deadlockText(projAlpha, skips); !strings.Contains(got, "And 2 more.") {
			t.Errorf("deadlockText = %q, want it to count the 2 skips past the list", got)
		}
	})
}

// see SCENARIOS WD-10
func TestMovedOnBranches(t *testing.T) {
	parallel(t)
	t.Run("WD-10_a_stream_end_of_a_replaced_watch_changes_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.onLoop(func(context.Context) { h.s.observeEnded(&watch{run: run}) })
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working", got)
		}
	})
	t.Run("WD-10_a_head_retry_of_a_task_that_moved_on_only_drops_its_timer", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		var err error
		h.onLoop(func(ctx context.Context) {
			err = h.s.fireHeadRetry(ctx, h.alpha(), store.Timer{TaskID: "a1", Kind: TimerHeadRetry},
				model.Task{ID: "a1", State: model.TaskQueued}, nil)
		})
		if err != nil {
			t.Errorf("fireHeadRetry = %v, want nil", err)
		}
	})
	t.Run("WD-10_a_PR_without_a_stored_description_has_no_changed_description", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.prs = &livePR{title: titleBefore}
		r.start()
		var changed bool
		r.onLoop(func(ctx context.Context) {
			changed = r.s.descriptionChanged(ctx, r.alpha(), model.Run{TaskID: "a1"}, 7)
		})
		if changed {
			t.Error("descriptionChanged = true, want false without a stored description")
		}
	})
}

// see SCENARIOS WD-3, CH-8
func TestUnwritableStoreBranches(t *testing.T) {
	parallel(t)
	t.Run("WD-3_an_unwritable_task_failure_on_the_last_timeout_keeps_the_run_and_is_retried", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.unchecked.Store(true)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		h.fault("tasks", "UPDATE")
		h.clk.Advance(workerTimeout)
		h.until(h.logged(stepFailed))
		if got := h.run(run.ID).State; got == model.RunTimedOut {
			t.Fatalf("run = %s, want it live while the store refuses the write", got)
		}
		h.clearFault("tasks", "UPDATE")
		h.clk.Advance(RetryAfter)
		h.until(h.taskIn("a1", model.TaskFailed))
	})
	t.Run("CH-8_an_unwritable_close_of_a_parked_question_is_an_error", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		addLaneTask(h)
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'l1'`)
		h.unchecked.Store(true)
		h.start()
		var err error
		h.onLoop(func(ctx context.Context) {
			// another open question of l1 would hold the parked one back (CH-110)
			h.sql(`UPDATE owner_questions SET answered_at = 1, answer = 'closed' WHERE kind != 'parked' AND answered_at = 0`)
			err = h.s.watchFixPark(ctx, h.alpha())
		})
		if err != nil || len(h.parkedQuestions()) != 1 {
			t.Fatalf("watchFixPark = %v with questions %v, want the parked fix asked about", err, h.openQuestions())
		}
		h.sql(`UPDATE tasks SET state = 'queued' WHERE id = 'l1'`)
		h.fault("owner_questions", "UPDATE")
		h.onLoop(func(ctx context.Context) { err = h.s.watchFixPark(ctx, h.alpha()) })
		if err == nil || !strings.Contains(err.Error(), "close the parked question of l1") {
			t.Errorf("watchFixPark = %v, want the close to fail", err)
		}
	})
}

// see SCENARIOS WD-3, WD-8, OA-23
func TestUnreadableLoopSteps(t *testing.T) {
	parallel(t)
	t.Run("WD-3_an_unreadable_task_on_the_last_timeout_keeps_the_run_and_is_retried", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h, q := queryFaulted(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		h.quiet()
		// The task read after the timed-out run closes its questions is the one inside the timeout's transaction.
		q.setAfter("WHERE run_id = ? AND answered_at = 0", "FROM tasks WHERE id", 0)
		h.clk.Advance(workerTimeout)
		h.until(h.logged(stepFailed))
		if got := h.run(run.ID).State; got == model.RunTimedOut {
			t.Fatalf("run = %s, want it live while its task is unreadable", got)
		}
		q.set("", 0)
		h.clk.Advance(RetryAfter)
		h.until(h.taskIn("a1", model.TaskFailed))
	})
	t.Run("WD-8_unreadable_suspect_waits_fail_the_due_auto_answer_and_it_is_retried", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		cfg.Projects[0].AutoAnswer = true
		cfg.Projects[0].AutoAnswerGrace = config.Duration(autoGrace)
		h, q := queryFaulted(t, cfg)
		h.withOwner()
		h.start()
		h.retryableQuestion(ownerTask("a1"))
		q.set("SELECT test FROM suspect_waits WHERE task_id", 0)
		h.clk.Advance(autoGrace)
		h.until(h.logged("auto answer question"))
		if got := h.questionsOf("a1"); got != 1 {
			t.Fatalf("open questions = %d, want the question kept while its waits are unreadable", got)
		}
		q.set("", 0)
		h.clk.Advance(RetryAfter)
		h.until(func() bool { return h.questionsOf("a1") == 0 })
	})
}
