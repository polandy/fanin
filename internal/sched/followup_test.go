package sched

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/store"
)

const (
	followUpSource  = model.TaskID("p1")
	followUpSummary = "move-flow fail() leaves no failed job row"
	offTopicReason  = "Hinted item is already done: SERIES-004 sharpness on the similarity page; TODO.md has no such item"
	onTopicReason   = "the move-flow fail() already writes the failed job row on main"
)

// addFollowUp queues the follow-up task of one review blocker on PR 671 of the merged parent p1 (OC-28).
func (h *harness) addFollowUp() model.TaskID {
	h.t.Helper()
	return h.addFollowUpOf(model.TaskDone)
}

// addFollowUpOf queues the follow-up as the review does, its source p1 in state.
func (h *harness) addFollowUpOf(state model.TaskState) model.TaskID {
	h.t.Helper()
	parent := model.Task{ID: followUpSource, Project: projAlpha, Shape: model.ShapePR, Title: "parent", State: state}
	b := model.Blocker{ID: "B1", Class: model.BlockerFollowUp, Summary: followUpSummary, Evidence: "move.go:42",
		Acceptance: "a failed move writes its job row", Status: model.BlockerOpen}
	var ids []model.TaskID
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, parent); err != nil {
			return err
		}
		var err error
		ids, err = tx.SaveBlockers(ctx, parent, 671, []model.Blocker{b}, []model.Blocker{b}, model.BlockerProgress{Rounds: 1})
		return err
	})
	if len(ids) != 1 {
		h.t.Fatalf("follow-up tasks = %v, want 1", ids)
	}
	return ids[0]
}

// moveSource moves the source task through states in one transaction.
func (h *harness) moveSource(states ...model.TaskState) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, to := range states {
			if err := tx.SetTaskState(ctx, followUpSource, to, "test"); err != nil {
				return err
			}
		}
		return nil
	})
}

// waitsUnstarted fails unless follow-up id stays queued without a run while another task starts.
func (h *harness) waitsUnstarted(id model.TaskID) {
	h.t.Helper()
	h.startOwner("c1")
	h.quiet()
	if got := h.task(id).State; got != model.TaskQueued || len(h.runs(id)) != 0 {
		h.t.Fatalf("follow-up = %s with %d runs, want queued and none", got, len(h.runs(id)))
	}
}

// openQuestionsOf lists the open questions of task id.
func (h *harness) openQuestionsOf(id model.TaskID) []model.OwnerQuestion {
	h.t.Helper()
	return slices.DeleteFunc(h.openQuestions(), func(q model.OwnerQuestion) bool { return q.TaskID != id })
}

// TestFollowUpWaitsForItsSource covers SCENARIOS OC-70 to OC-72: a follow-up waits for the PR it was found in.
func TestFollowUpWaitsForItsSource(t *testing.T) {
	t.Run("OC-70_an_open_source_keeps_the_follow_up_queued_until_its_merge", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		id := h.addFollowUpOf(model.TaskNeedsOwner)
		h.waitsUnstarted(id)
		h.moveSource(model.TaskDone)
		h.until(h.runIn(RunID(id, 1), model.RunWorking))
	})

	t.Run("OC-70_a_done_source_starts_the_follow_up_at_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		id := h.addFollowUp()
		h.until(h.runIn(RunID(id, 1), model.RunWorking))
	})

	t.Run("OC-71_a_canceled_source_releases_the_follow_up", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		id := h.addFollowUpOf(model.TaskNeedsOwner)
		h.waitsUnstarted(id)
		h.cancelTask(followUpSource)
		h.until(h.runIn(RunID(id, 1), model.RunWorking))
		if got := h.openQuestionsOf(id); len(got) != 0 {
			t.Errorf("questions of the follow-up = %+v, want none", got)
		}
	})

	t.Run("OC-71_a_replaced_source_hands_the_wait_to_its_replacement", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "n1", State: model.TaskNeedsOwner})
		id := h.addFollowUpOf(model.TaskNeedsOwner)
		svc := owner.New(h.st, owner.NoDeliverer{}, slog.New(slog.DiscardHandler))
		if err := svc.Cancel(t.Context(), followUpSource, "n1", cancelReason); err != nil {
			t.Fatal(err)
		}
		h.waitsUnstarted(id)
		if diff := cmp.Diff([]model.TaskID{"n1"}, h.task(id).After); diff != "" {
			t.Errorf("after of the follow-up (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-72_a_failed_source_releases_the_follow_up_with_a_note_and_no_question", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		id := h.addFollowUpOf(model.TaskNeedsOwner)
		h.waitsUnstarted(id)
		h.moveSource(model.TaskRunning, model.TaskFailed)
		h.until(h.runIn(RunID(id, 1), model.RunWorking))
		h.quiet()
		if got := h.events(id, model.EventTaskReleased); len(got) != 1 || !strings.Contains(got[0], "source task failed") {
			t.Errorf("task_released details = %q, want one that says the source failed", got)
		}
		if got := h.openQuestionsOf(id); len(got) != 0 {
			t.Errorf("questions of the follow-up = %+v, want none", got)
		}
		source := h.openQuestionsOf(followUpSource)
		if len(source) != 1 {
			t.Fatalf("questions of the source = %+v, want its stuck question", source)
		}
		for _, o := range source[0].Options {
			if o.Label == owner.StuckReleaseDependents {
				t.Errorf("source options = %+v; a follow-up is no dependent to release", source[0].Options)
			}
		}
	})

	t.Run("OC-72_a_follow_up_with_a_second_open_wait_is_asked_as_any_waiter", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		h.addTask(model.Task{ID: "n1", State: model.TaskNeedsOwner})
		id := h.addFollowUpOf(model.TaskNeedsOwner)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskAfter(ctx, id, []model.TaskID{followUpSource, "n1"})
		})
		h.moveSource(model.TaskRunning, model.TaskFailed)
		h.until(func() bool { return len(h.openQuestionsOf(id)) == 1 })
		if got := h.task(id).After; len(got) != 2 {
			t.Errorf("after = %v, want both waits kept", got)
		}
	})
}

// TestFollowUpTask covers SCENARIOS OC-45 and OC-46: a review follow-up runs on its own prompt, and a nothing
// that names another subject is flagged.
func TestFollowUpTask(t *testing.T) {
	t.Run("OC-45_a_follow_up_runs_its_own_prompt_without_a_todo_pick", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.pk.res = pick.Result{Task: pickedTodo}
		h.start()
		id := h.addFollowUp()
		h.until(h.runIn(RunID(id, 1), model.RunWorking))
		got := h.rt.starts()[0].Prompt
		if !strings.Contains(got, followUpSummary) || !strings.Contains(got, "Raised by the review of PR #671") {
			t.Errorf("prompt lacks the follow-up's own text:\n%s", got)
		}
		if strings.Contains(got, pickedTodo) {
			t.Errorf("prompt carries the todo pick %q:\n%s", pickedTodo, got)
		}
		if n := h.pk.calls(); n != 0 {
			t.Errorf("picker calls = %d, want none", n)
		}
	})

	// see SCENARIOS OC-46
	cases := []struct {
		name   string
		reason string
		warns  bool
	}{
		{"OC-46_a_nothing_naming_another_subject_logs_a_warning", offTopicReason, true},
		{"OC-46_a_nothing_naming_the_task_logs_none", onTopicReason, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.start()
			id := h.addFollowUp()
			run := RunID(id, 1)
			h.until(h.runIn(run, model.RunWorking))
			h.report(h.run(run), model.Result{Kind: model.ResultNothing, Text: tc.reason})
			h.until(h.taskIn(id, model.TaskDone))
			got := h.events(id, model.EventNothingOffTopic)
			if tc.warns != (len(got) == 1) {
				t.Fatalf("nothing_off_topic events = %q, want warning %v", got, tc.warns)
			}
			if tc.warns && !strings.Contains(got[0], followUpSummary) {
				t.Errorf("detail %q does not name the task's subject", got[0])
			}
			if got := h.lastDetail(id); got != IdleDetail+tc.reason {
				t.Errorf("task detail = %q, want the idle end", got)
			}
		})
	}
}
