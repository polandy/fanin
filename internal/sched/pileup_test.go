package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	heldPR     = 7
	heldBranch = "feat/a1-open"
)

// seedOpenPR stores owner task id in state with one ended run that reported PR heldPR on heldBranch.
func (h *harness) seedOpenPR(id model.TaskID, state model.TaskState) {
	h.t.Helper()
	h.seedOpenPRAt(id, state, 1)
}

// seedOpenPRAt is seedOpenPR with its ended run on slot; slot 0 collides with no live worker.
func (h *harness) seedOpenPRAt(id model.TaskID, state model.TaskState, slot int) {
	h.t.Helper()
	h.addTask(ownerTask(id))
	run := RunID(id, 1)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1, Slot: slot, Branch: heldBranch, Token: "t",
			Worker: model.Worker{Agent: AgentName(id, 1)}}); err != nil {
			return err
		}
		return tx.SetRunResult(ctx, run, model.Result{Kind: model.ResultDonePR, PR: heldPR, Branch: heldBranch})
	})
	h.sql(fmt.Sprintf(`UPDATE tasks SET state = '%s' WHERE id = '%s'`, state, id))
	if state == model.TaskGating {
		h.sql(fmt.Sprintf(`UPDATE tasks SET pr = %d WHERE id = '%s'`, heldPR, id))
	}
	h.sql(fmt.Sprintf(`UPDATE runs SET state = 'succeeded' WHERE task_id = '%s'`, id))
}

const (
	redTest = "internal/x/x_test.go"
	fixID   = model.TaskID("f1")
)

// seedFix stores fix-lane task fixID and makes owner a waiter of the suspect test it fixes.
func (h *harness) seedFix(waiter model.TaskID) model.Task {
	h.t.Helper()
	fix := ownerTask(fixID)
	fix.FixLane, fix.Priority = true, model.PriorityHigh
	h.addTask(fix)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: redTest, TaskID: waiter,
			FixTask: fixID}); err != nil {
			return err
		}
		return tx.AddSuspectWait(ctx, projAlpha, redTest, waiter)
	})
	return fix
}

func (h *harness) mergeFix() {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: projAlpha, TaskID: fixID,
			Detail: MergedDetail + "#9"})
		return err
	})
}

func (h *harness) parkedQuestions() []model.OwnerQuestion {
	h.t.Helper()
	var out []model.OwnerQuestion
	for _, q := range h.openQuestions() {
		if q.Kind == model.QuestionParked {
			out = append(out, q)
		}
	}
	return out
}

// ownAsked waits until each task of ids has an open question of its own, the stuck question of a parked task.
func (h *harness) ownAsked(ids ...model.TaskID) {
	h.t.Helper()
	h.until(func() bool {
		asked := map[model.TaskID]bool{}
		for _, q := range h.openQuestions() {
			asked[q.TaskID] = true
		}
		return !slices.ContainsFunc(ids, func(id model.TaskID) bool { return !asked[id] })
	})
}

// closeOwn closes the open questions of the tasks ids on the loop once the first reconcile pass ran, then lets a step
// run the ceiling pass.
func (h *harness) closeOwn(ids ...model.TaskID) {
	h.t.Helper()
	// The first reconcile pass re-asks closed questions, so it must run before they are closed.
	h.onLoopUntil(func() bool { return !h.s.reconcileAt.IsZero() })
	h.unchecked.Store(true)
	in := make([]string, len(ids))
	for i, id := range ids {
		in[i] = "'" + string(id) + "'"
	}
	h.sqlOnLoop(fmt.Sprintf(`UPDATE owner_questions SET answered_at = 1, answer = 'closed' WHERE task_id IN (%s)
		AND answered_at = 0`, strings.Join(in, ", ")))
	h.quiet()
}

// untilParked closes the other open questions of fixID, which hold the parked one back (CH-115), and waits for it.
func (h *harness) untilParked() {
	h.t.Helper()
	h.onLoopUntil(func() bool { return !h.s.reconcileAt.IsZero() })
	h.unchecked.Store(true)
	h.sqlOnLoop(`UPDATE owner_questions SET answered_at = 1, answer = 'closed'
		WHERE task_id = 'f1' AND kind != 'parked' AND answered_at = 0`)
	h.until(func() bool { return len(h.parkedQuestions()) == 1 })
}

// ceilingPass runs one ceiling pass on the loop, which must start nothing, and returns why ready task id waits, as
// the snapshot says it.
func (h *harness) ceilingPass(id model.TaskID) model.Waiting {
	h.t.Helper()
	var w model.Waiting
	h.onLoop(func(ctx context.Context) {
		if _, ok, err := h.s.nextTask(ctx, h.alpha()); err != nil || ok {
			h.t.Errorf("nextTask = %t, %v, want nothing startable and no error", ok, err)
		}
		in, _, err := h.s.livenessInput(ctx, h.alpha())
		if err != nil {
			h.t.Errorf("livenessInput = %v", err)
			return
		}
		skips := map[model.TaskID]model.Skip{}
		for _, sk := range model.Evaluate(in).Skips {
			skips[sk.Task] = sk
		}
		tasks := map[model.TaskID]model.Task{}
		for _, t := range in.Tasks {
			tasks[t.ID] = t
		}
		qs, err := h.st.OpenQuestions(ctx)
		if err != nil {
			h.t.Errorf("OpenQuestions = %v", err)
			return
		}
		asked := map[model.TaskID]bool{}
		for _, q := range qs {
			asked[q.TaskID] = true
		}
		w, _ = model.WaitingOf(tasks[id], model.WaitInput{Open: tasks, Skips: skips, Asked: asked})
	})
	return w
}

func TestPileUpLimits(t *testing.T) {
	parallel(t)
	for _, state := range []model.TaskState{model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed} {
		t.Run("CH-8_a_"+string(state)+"_pr_is_parked_and_does_not_block_a_new_spawn", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.seedOpenPR("a1", state)
			h.addTask(ownerTask("a2"))
			h.start()
			h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		})
	}

	t.Run("CH-8_a_gating_task_with_an_open_pr_is_active_and_blocks_a_new_spawn", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskGating)
		h.addTask(ownerTask("a2"))
		h.start()
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none while a1 holds PR #%d active", len(runs), heldPR)
		}
	})

	t.Run("CH-8_a_raised_max_active_prs_lets_the_next_task_start", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].MaxActivePRs = 2
		h := newHarness(t, cfg)
		h.seedOpenPR("a1", model.TaskGating)
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	for _, state := range []model.TaskState{model.TaskDone, model.TaskCanceled} {
		t.Run("CH-8_a_"+string(state)+"_task_frees_the_cap", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.seedOpenPR("a1", state)
			h.addTask(ownerTask("a2"))
			h.start()
			h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		})
	}

	t.Run("CH-8_the_task_that_holds_the_pr_resumes_and_the_next_still_waits", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskQueued)
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none while a1 holds PR #%d active", len(runs), heldPR)
		}
	})

	for name, cont := range map[string]model.Task{"pr": {PR: heldPR}, "branch": {Branch: heldBranch}} {
		t.Run("CH-8_a_task_that_continues_the_open_pr_by_its_"+name+"_starts", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.seedOpenPR("a1", model.TaskGating)
			task := ownerTask("a2")
			task.PR, task.Branch = cont.PR, cont.Branch
			h.addTask(task)
			h.start()
			h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		})
	}

	t.Run("CH-8_a_chain_task_counts_as_active_and_waits_behind_an_active_pr", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a0", model.TaskDone)
		h.seedOpenPR("a1", model.TaskGating)
		chained := ownerTask("a2")
		chained.After = []model.TaskID{"a0"}
		h.addTask(chained)
		h.start()
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none: a chain task has no exemption", len(runs))
		}
	})

	t.Run("CH-8_the_fix_task_of_a_ci_hold_is_let_through", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskGating)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: mainRed, FixTask: "a2"})
			return err
		})
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-8_a_queued_task_with_an_open_pr_blocks_until_it_starts", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskQueued)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskAfter(ctx, "a1", []model.TaskID{"a9"})
		})
		h.addTask(ownerTask("a9"))
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'a9'`)
		h.addTask(ownerTask("a2"))
		h.start()
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none while queued a1 holds PR #%d active", len(runs), heldPR)
		}
	})

	t.Run("CH-8_unreadable_runs_fail_closed", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskQueued)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskAfter(ctx, "a1", []model.TaskID{"a9"})
		})
		h.addTask(ownerTask("a9"))
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'a9'`)
		h.start()
		h.quiet()
		h.sql(`UPDATE runs SET state = 'bogus' WHERE task_id = 'a1'`)
		h.addTask(ownerTask("a2"))
		h.until(func() bool { return h.logged(stepFailed)() || len(h.runs("a2")) > 0 })
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none while a1's runs are unreadable", len(runs))
		}
	})
}

func TestParkedCeiling(t *testing.T) {
	parallel(t)
	t.Run("CH-8_the_parked_ceiling_starts_no_ordinary_task_and_asks_the_owner_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedOpenPR("a3", model.TaskFailed)
		h.addTask(ownerTask("a2"))
		h.start()
		h.ownAsked("a1", "a3")
		h.closeOwn("a1", "a3")
		h.until(func() bool { return len(h.parkedQuestions()) == 1 })
		h.quiet()
		qs := h.parkedQuestions()
		if len(qs) != 1 || !strings.Contains(qs[0].Question, "a1") || !strings.Contains(qs[0].Question, "a3") ||
			qs[0].Recommended < 0 || qs[0].Recommended >= len(qs[0].Options) {
			t.Errorf("questions = %+v, want one naming the parked a1 and a3 with a recommendation", qs)
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none at the parked ceiling", n)
		}
		if got := h.task("a2").State; got != model.TaskQueued {
			t.Errorf("a2 = %s, want queued: the question moves no task", got)
		}
	})

	t.Run("CH-8_parked_PRs_each_with_their_own_question_ask_no_ceiling_question", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		for _, id := range []model.TaskID{"a1", "a3", "a4"} {
			h.seedOpenPR(id, model.TaskPaused)
		}
		h.addTask(ownerTask("a2"))
		h.start()
		h.ownAsked("a1", "a3", "a4")
		h.quiet()
		w := h.ceilingPass("a2")
		if w.Kind != model.WaitParkedCeiling {
			t.Errorf("waiting of a2 = %+v, want %s", w, model.WaitParkedCeiling)
		}
		if qs := h.parkedQuestions(); len(qs) != 0 {
			t.Errorf("parked questions = %+v, want none: each parked PR has its own question", qs)
		}
	})

	t.Run("CH-8_the_ceiling_question_names_only_the_parked_PR_without_a_question", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		for _, id := range []model.TaskID{"a1", "a3", "a4"} {
			h.seedOpenPR(id, model.TaskPaused)
		}
		h.addTask(ownerTask("a2"))
		h.start()
		h.ownAsked("a1", "a3", "a4")
		h.closeOwn("a4")
		h.until(func() bool { return len(h.parkedQuestions()) == 1 })
		h.quiet()
		qs := h.parkedQuestions()
		if len(qs) != 1 || !strings.Contains(qs[0].Question, "of a4") || strings.Contains(qs[0].Question, "of a1") ||
			strings.Contains(qs[0].Question, "of a3") {
			t.Errorf("questions = %+v, want one naming a4 alone", qs)
		}
	})

	t.Run("CH-8_a_failing_ceiling_question_fails_the_step_and_is_asked_again_later", func(t *testing.T) {
		h := newHarness(t, testConfig())
		nf := &noteFault{Questions: h.withOwner()}
		h.questions = nf
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedOpenPR("a3", model.TaskFailed)
		h.addTask(ownerTask("a2"))
		h.start()
		h.ownAsked("a1", "a3")
		// The first reconcile pass re-asks closed questions, so it must run before they are closed.
		h.onLoopUntil(func() bool { return !h.s.reconcileAt.IsZero() })
		nf.ask.Store(true)
		h.unchecked.Store(true)
		h.sqlOnLoop(`UPDATE owner_questions SET answered_at = 1, answer = 'closed' WHERE task_id IN ('a1', 'a3')`)
		h.marker()
		h.until(func() bool {
			return strings.Contains(h.logs.String(), "ask the owner about the parked PRs of "+projAlpha)
		})
		if qs := h.parkedQuestions(); len(qs) != 0 {
			t.Errorf("parked questions = %+v, want none: the ask failed", qs)
		}
		nf.ask.Store(false)
		h.clk.Advance(RetryAfter)
		h.until(func() bool { return len(h.parkedQuestions()) == 1 })
	})

	t.Run("CH-8_an_unreadable_question_store_fails_the_ceiling_pass", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		for _, id := range []model.TaskID{"a1", "a3"} {
			h.seedOpenPR(id, model.TaskPaused)
		}
		h.addTask(ownerTask("a2"))
		h.start()
		h.ownAsked("a1", "a3")
		var err, aside, back error
		h.onLoop(func(ctx context.Context) {
			aside = h.exec(ctx, `ALTER TABLE owner_questions RENAME TO owner_questions_aside`)
			_, _, err = h.s.nextTask(ctx, h.alpha())
			back = h.exec(ctx, `ALTER TABLE owner_questions_aside RENAME TO owner_questions`)
		})
		if aside != nil || back != nil {
			t.Fatalf("rename = %v, restore = %v", aside, back)
		}
		if err == nil {
			t.Errorf("nextTask with owner_questions unreadable = nil, want an error: an unreadable store is no verdict")
		}
	})

	t.Run("CH-8_the_fix_lane_starts_at_the_parked_ceiling", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedOpenPR("a3", model.TaskFailed)
		h.seedFix("a1")
		h.start()
		h.until(h.runIn(RunID(fixID, 1), model.RunWorking))
	})

	t.Run("CH-8_the_question_closes_once_a_parked_pr_is_resolved", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedOpenPR("a3", model.TaskFailed)
		h.addTask(ownerTask("a2"))
		h.start()
		h.ownAsked("a1", "a3")
		h.closeOwn("a1", "a3")
		h.until(func() bool { return len(h.parkedQuestions()) == 1 })
		h.cancelTask("a3")
		h.sql(`UPDATE tasks SET updated_at = updated_at + 1 WHERE id = 'a2'`)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: projAlpha, TaskID: "a3"})
			return err
		})
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.until(func() bool { return len(h.parkedQuestions()) == 0 })
	})

	t.Run("CH-8_a_parked_fix_lane_task_asks_the_owner_naming_the_chain", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedFix("a1")
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
		h.start()
		h.untilParked()
		q := h.parkedQuestions()[0]
		if q.TaskID != fixID || !strings.Contains(q.Question, "a1") || !strings.Contains(q.Question, string(fixID)) {
			t.Errorf("question = %+v, want one for %s naming the chain a1", q, fixID)
		}
		if got := q.Options[q.Recommended].Label; got != "Unpark "+string(fixID) || !strings.Contains(q.Question, "Recommended: unpark it") {
			t.Errorf("recommended option = %q in %q, want the unpark option the text recommends (CH-40)", got, q.Question)
		}
	})

	t.Run("CH-8_keep_waiting_on_a_parked_fix_lane_task_is_not_asked_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedFix("a1")
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
		h.start()
		h.untilParked()
		if _, err := svc.Answer(h.t.Context(), fixID, "2", owner.Ref{QuestionID: h.parkedQuestions()[0].ID}); err != nil {
			t.Fatal(err)
		}
		h.settle()
		h.settle()
		if n := len(h.parkedQuestions()); n != 0 {
			t.Errorf("parked questions = %d, want none: Keep waiting is the owner's answer", n)
		}
		if got := h.task(fixID).State; got != model.TaskPaused {
			t.Errorf("fix task = %s, want paused", got)
		}
	})

	t.Run("CH-8_unpark_resumes_a_parked_fix_lane_task_and_asks_nothing_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedFix("a1")
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
		h.start()
		h.untilParked()
		if _, err := svc.Answer(h.t.Context(), fixID, "1", owner.Ref{QuestionID: h.parkedQuestions()[0].ID}); err != nil {
			t.Fatal(err)
		}
		h.until(h.runIn(RunID(fixID, 1), model.RunWorking))
		if n := len(h.parkedQuestions()); n != 0 {
			t.Errorf("parked questions = %d, want none after Unpark", n)
		}
	})

	t.Run("CH-8_a_parked_question_without_an_answer_is_no_keep_waiting", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedFix("a1")
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
		h.start()
		h.untilParked()
		kept := true
		h.onLoop(func(ctx context.Context) { kept = h.s.keptWaiting(ctx, fixID, []model.Task{h.task(fixID)}) })
		if kept {
			t.Error("keptWaiting = true for an open question, want false")
		}
	})
}

func TestFixLane(t *testing.T) {
	parallel(t)
	t.Run("CH-8_a_suspect_fix_starts_beside_an_ordinary_task_and_a_third_waits", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedFix("a1")
		h.addTask(ownerTask("a2"))
		h.addTask(ownerTask("a3"))
		h.start()
		h.until(h.runIn(RunID(fixID, 1), model.RunWorking))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if n := len(h.rt.starts()); n != 2 {
			t.Errorf("starts = %d, want the fix and one ordinary task", n)
		}
		if runs := h.runs("a3"); len(runs) != 0 {
			t.Errorf("a3 runs = %d, want none: max_parallel is full", len(runs))
		}
	})

	t.Run("CH-19_fix_lane_slots_of_one_keeps_one_lane_task_at_a_time", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].FixLaneSlots = 1
		h := newHarness(t, cfg)
		h.seedFix("a1")
		second := ownerTask("f2")
		second.FixLane = true
		h.addTask(second)
		h.start()
		h.until(h.runIn(RunID(fixID, 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("f2"); len(runs) != 0 {
			t.Errorf("f2 runs = %d, want none while %s runs", len(runs), fixID)
		}
	})

	t.Run("CH-8_a_fix_for_task_resumes_the_parked_pr_exactly_once_after_its_merge", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedFix("a1")
		h.start()
		h.until(h.runIn(RunID(fixID, 1), model.RunWorking))
		h.mergeFix()
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.mergeFix()
		h.quiet()
		resumed := len(h.events("a1", model.EventTaskResumed))
		if resumed != 1 {
			t.Errorf("task_resumed events of a1 = %d, want exactly one", resumed)
		}
		if n := len(h.runs("a1")); n != 2 {
			t.Errorf("a1 runs = %d, want 2", n)
		}
	})
}

func TestParkedQuestionNeedsAPausedTask(t *testing.T) {
	parallel(t)
	t.Run("CH-8_a_resumed_fix_lane_task_in_gating_raises_no_parked_question", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		fix := h.seedFix("a1")
		h.sql(`UPDATE tasks SET state = 'gating', pr = 5 WHERE id = 'f1'`)
		stale := fix
		stale.State = model.TaskPaused
		h.start()
		h.onLoop(func(ctx context.Context) {
			if err := h.s.askFixPark(ctx, h.alpha(), stale); err != nil {
				t.Errorf("askFixPark = %v", err)
			}
		})
		if n := len(h.parkedQuestions()); n != 0 {
			t.Errorf("parked questions = %d, want none for a task that is gating", n)
		}
		if got := h.events(fixID, model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("question_asked events = %v, want none for a task that is gating", got)
		}
	})

	t.Run("CH-8_a_pause_already_asked_about_is_not_asked_twice", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		fix := h.seedFix("a1")
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
		h.start()
		h.untilParked()
		h.onLoop(func(ctx context.Context) {
			if err := h.s.askFixPark(ctx, h.alpha(), fix); err != nil {
				t.Errorf("askFixPark = %v", err)
			}
		})
		asked := 0
		for _, d := range h.events(fixID, model.EventQuestionAsked) {
			if strings.Contains(d, "fix-lane task") {
				asked++
			}
		}
		if asked != 1 {
			t.Errorf("parked question_asked events = %d, want exactly one for the one pause", asked)
		}
	})

	t.Run("CH-8_an_unreadable_store_is_an_error_not_a_parked_question", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		fix := h.seedFix("a1")
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
		h.start()
		h.stop()
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		err := h.s.askFixPark(h.t.Context(), h.alpha(), fix)
		if err == nil || !strings.Contains(err.Error(), string(fixID)) {
			t.Errorf("askFixPark = %v, want an error naming %s", err, fixID)
		}
	})
}

// seedHoldPark parks fix-lane task fixID on a ci hold whose fix task is a2 in state fixState.
func (h *harness) seedHoldPark(fixState model.TaskState) {
	h.t.Helper()
	fix := ownerTask(fixID)
	fix.FixLane, fix.Priority = true, model.PriorityHigh
	h.addTask(fix)
	h.addTask(ownerTask("a2"))
	h.sql(fmt.Sprintf(`UPDATE tasks SET state = '%s' WHERE id = 'a2'`, fixState))
	h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: mainRed,
			FixTask: "a2"}); err != nil {
			return err
		}
		return tx.AddSuspectWait(ctx, projAlpha, model.HoldCheckKey+"ci", fixID)
	})
}

func TestFixParkOnCIHold(t *testing.T) {
	parallel(t)
	for _, st := range []model.TaskState{model.TaskQueued, model.TaskRunning, model.TaskGating} {
		t.Run("GH-82_a_live_fix_task_"+string(st)+"_raises_no_question", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.withOwner()
			h.seedHoldPark(st)
			h.unchecked.Store(true) // a hold-parked task has no stuck question by design (GH-72)
			h.start()
			h.onLoop(func(ctx context.Context) {
				if err := h.s.askFixPark(ctx, h.alpha(), h.task(fixID)); err != nil {
					t.Errorf("askFixPark = %v", err)
				}
			})
			if n := len(h.parkedQuestions()); n != 0 {
				t.Errorf("parked questions = %d, want none while fix task a2 is %s", n, st)
			}
			if got := h.events(fixID, model.EventQuestionAsked); len(got) != 0 {
				t.Errorf("question_asked events = %v, want none", got)
			}
		})
	}

	t.Run("GH-82_a_hold_without_a_live_fix_task_still_asks", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedHoldPark(model.TaskFailed)
		h.unchecked.Store(true)
		h.start()
		h.onLoop(func(ctx context.Context) {
			if err := h.s.askFixPark(ctx, h.alpha(), h.task(fixID)); err != nil {
				t.Errorf("askFixPark = %v", err)
			}
		})
		n := 0
		for _, q := range h.parkedQuestions() {
			if q.TaskID == fixID {
				n++
			}
		}
		if n != 1 {
			t.Errorf("parked questions of %s = %d, want one for a hold whose fix task failed", fixID, n)
		}
	})
}

// see SCENARIOS CH-8 and SC-32
func TestFixParkNeedsNoSecondQuestion(t *testing.T) {
	parallel(t)
	ask := func(h *harness, svc *owner.Service, kind model.QuestionKind) {
		h.t.Helper()
		_, err := svc.AskNote(h.t.Context(), model.OwnerQuestion{Cause: model.StopOther, ID: "q-" + string(kind), TaskID: fixID,
			Project: projAlpha, Kind: kind, Question: "widen the scope?", WidenPaths: []string{"docs/dev/spec/sweep.md"},
			Options: []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}})
		if err != nil {
			h.t.Fatal(err)
		}
	}
	for _, kind := range []model.QuestionKind{model.QuestionScope} {
		t.Run("SC-32_an_open_"+string(kind)+"_question_raises_no_parked_question", func(t *testing.T) {
			h := newHarness(t, testConfig())
			svc := h.withOwner()
			h.seedOpenPR("a1", model.TaskPaused)
			h.seedFix("a1")
			h.sql(`UPDATE tasks SET state = 'needs_owner' WHERE id = 'f1'`)
			ask(h, svc, kind)
			h.unchecked.Store(true)
			h.start()
			h.onLoop(func(ctx context.Context) {
				if err := h.s.askFixPark(ctx, h.alpha(), h.task(fixID)); err != nil {
					t.Errorf("askFixPark = %v", err)
				}
			})
			if n := len(h.parkedQuestions()); n != 0 {
				t.Errorf("parked questions = %d, want none beside the open %s question", n, kind)
			}
		})
	}
	t.Run("SC-32_without_an_open_question_the_parked_question_is_asked", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.seedOpenPR("a1", model.TaskPaused)
		h.seedFix("a1")
		h.sql(`UPDATE tasks SET state = 'needs_owner' WHERE id = 'f1'`)
		h.start()
		h.untilParked()
	})
}
