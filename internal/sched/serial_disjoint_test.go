package sched

import (
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// disjointHarness is a two-slot serial project with serial_parallel disjoint and room for two active and two parked
// PRs, so only the serial rule can hold a task back.
func disjointHarness(t *testing.T) *harness {
	t.Helper()
	cfg := testConfig()
	p := &cfg.Projects[0]
	p.MaxParallel, p.MaxActivePRs, p.MaxParkedPRs, p.Serial = 2, 2, 2, true
	p.SerialParallel = config.SerialParallelDisjoint
	return newHarness(t, cfg)
}

// withPaths is an owner task with allowed_paths.
func withPaths(id model.TaskID, paths ...string) model.Task {
	t := ownerTask(id)
	t.AllowedPaths = paths
	return t
}

// queueWait waits until the published queue shows id waiting and returns its short line: the picker's record of why
// it left id alone.
func (h *harness) queueWait(id model.TaskID) string {
	h.t.Helper()
	var short string
	h.onLoopUntil(func() bool {
		for _, q := range h.s.Queues() {
			for _, e := range q.Entries {
				if e.Task.ID == id && e.Wait != nil {
					short = e.Wait.Short
					return true
				}
			}
		}
		return false
	})
	return short
}

// see SCENARIOS CH-60
func TestSerialDisjointAdmits(t *testing.T) {
	parallel(t)
	t.Run("CH-60_a_task_with_disjoint_paths_takes_the_second_slot", func(t *testing.T) {
		h := disjointHarness(t)
		h.start()
		h.addTask(withPaths("a1", "api/"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.addTask(withPaths("a2", "web/"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-60_an_overlapping_task_never_starts_while_the_holder_runs", func(t *testing.T) {
		h := disjointHarness(t)
		h.start()
		h.addTask(withPaths("a1", "src/**"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.addTask(highTask(withPaths("a2", "src/a.vue")))
		if got, want := h.queueWait("a2"), "paths overlap a1"; got != want {
			t.Errorf("a2 queue wait = %q, want %q", got, want)
		}
		h.assertQueued("a2")
		h.merge("a1")
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-60_a_task_without_allowed_paths_waits_for_the_holder", func(t *testing.T) {
		h := disjointHarness(t)
		h.start()
		h.addTask(withPaths("a1", "api/"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.addTask(ownerTask("a2"))
		if got, want := h.queueWait("a2"), "waits on a1"; got != want {
			t.Errorf("a2 queue wait = %q, want %q", got, want)
		}
		h.assertQueued("a2")
	})

	t.Run("CH-60_a_parked_pr_holder_keeps_an_overlapping_task_queued", func(t *testing.T) {
		h := disjointHarness(t)
		h.seedOpenPR("a1", model.TaskNeedsOwner)
		h.sql(`UPDATE tasks SET allowed_paths = '["docs/"]' WHERE id = 'a1'`)
		h.addTask(withPaths("a2", "docs/user/a.md"))
		h.addTask(withPaths("a3", "web/"))
		h.start()
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		h.assertQueued("a2")
	})

	t.Run("CH-60_the_fix_lane_still_starts", func(t *testing.T) {
		h := disjointHarness(t)
		h.seedOpenPR("a1", model.TaskNeedsOwner)
		h.laneTask("f1")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
	})
}

// disjointWidenConfig is widenConfig for a serial project with serial_parallel disjoint.
func disjointWidenConfig() config.Config {
	cfg := widenConfig()
	p := &cfg.Projects[0]
	p.Serial, p.SerialParallel = true, config.SerialParallelDisjoint
	return cfg
}

// checkNotReplaced checks that a1 still lives, unreplaced, and its scope did not take files.
func (r *mergeRig) checkNotReplaced(files []string) {
	r.t.Helper()
	if got := r.task("a1"); got.State.Terminal() || got.SupersededBy != "" {
		r.t.Errorf("a1 = %s superseded by %q, want it live and unreplaced", got.State, got.SupersededBy)
	}
	if news := r.newTasks(); len(news) != 0 {
		r.t.Errorf("new tasks = %+v, want no replacement", news)
	}
	if got := r.task("a1").AllowedPaths; len(scope.Inside(got, files)) > 0 {
		r.t.Errorf("a1 allowed_paths = %v, want none of %v", got, files)
	}
}

// see SCENARIOS CH-62
func TestSerialDisjointWiden(t *testing.T) {
	parallel(t)
	t.Run("CH-62_a_push_refused_on_another_holders_paths_asks_the_owner_and_replaces_nothing", func(t *testing.T) {
		r, run := replaceRig(t, disjointWidenConfig(), plainFiles, nil)
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: plainFiles})
		r.until(func() bool { return len(r.events("a1", model.EventQuestionAsked)) == 1 })
		r.drained()
		qs, err := r.st.TaskQuestions(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].Answer != "" || !strings.Contains(qs[0].Question, string(scope.RefusedSerialHolder)) {
			t.Errorf("questions = %+v, want one open question naming %q", qs, scope.RefusedSerialHolder)
		}
		r.checkNotReplaced(plainFiles)
	})

	t.Run("CH-62_a_scope_question_on_another_holders_paths_stays_with_the_owner", func(t *testing.T) {
		r, run := replaceRig(t, disjointWidenConfig(), plainFiles, nil)
		r.askScope(run, plainFiles)
		r.drained()
		qs, err := r.st.TaskQuestions(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].Answer != "" {
			t.Errorf("questions = %+v, want the worker's question open for the owner", qs)
		}
		r.checkNotReplaced(plainFiles)
		if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
			t.Errorf("scope_widened = %q, want none", got)
		}
	})

	t.Run("CH-62_a_widening_into_free_paths_still_widens", func(t *testing.T) {
		r, run := replaceRig(t, disjointWidenConfig(), []string{"other/"}, nil)
		r.askScope(run, plainFiles)
		r.until(func() bool {
			return slices.ContainsFunc(r.events("a1", model.EventScopeWidened), func(d string) bool {
				return strings.HasPrefix(d, "allowed_paths widened by fanind")
			})
		})
	})
}
