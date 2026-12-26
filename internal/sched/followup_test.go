package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/store"
)

const (
	followUpSummary = "move-flow fail() leaves no failed job row"
	offTopicReason  = "Hinted item is already done: SERIES-004 sharpness on the similarity page; TODO.md has no such item"
	onTopicReason   = "the move-flow fail() already writes the failed job row on main"
)

// addFollowUp queues the follow-up task of one review blocker on PR 671 of parent p1, as the review does (OC-28).
func (h *harness) addFollowUp() model.TaskID {
	h.t.Helper()
	parent := model.Task{ID: "p1", Project: projAlpha, Shape: model.ShapePR, Title: "parent", State: model.TaskDone}
	b := model.Blocker{ID: "B1", Class: model.BlockerFollowUp, Impact: model.ImpactWrongBehaviour, Summary: followUpSummary, Evidence: "move.go:42",
		Acceptance: "a failed move writes its job row", Status: model.BlockerOpen}
	var ids []model.TaskID
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, parent); err != nil {
			return err
		}
		got, err := tx.SaveBlockers(ctx, parent, 671, []model.Blocker{b}, []model.Blocker{b}, model.BlockerProgress{Rounds: 1})
		ids = got.Queued
		return err
	})
	if len(ids) != 1 {
		h.t.Fatalf("follow-up tasks = %v, want 1", ids)
	}
	return ids[0]
}

// TestFollowUpTask covers SCENARIOS OC-45 and OC-46: a review follow-up runs on its own prompt, and a nothing
// that names another subject is flagged.
func TestFollowUpTask(t *testing.T) {
	parallel(t)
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
