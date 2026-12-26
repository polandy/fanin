package sched

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// factHead is the PR head of the facts the tests record.
const factHead = "f00d"

// parkedTask adds task id in needs_owner, a state no step dispatches or gates on its own.
func (h *harness) parkedTask(id model.TaskID) {
	h.t.Helper()
	task := ownerTask(id)
	task.State = model.TaskNeedsOwner
	h.addTask(task)
}

func TestDecisionsReadTaskLoop(t *testing.T) {
	parallel(t)
	t.Run("GH-62_the_gate_and_review_steps_decide_from_task_loop_not_from_the_event_log", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.parkedTask("f1")
		v := model.GateVerdict{Gate: "fanin", State: model.VerdictGreen, PR: 7, Head: factHead, Summary: "green",
			At: h.clk.Now().Add(-time.Minute).UTC()}
		detail, err := v.Detail()
		if err != nil {
			t.Fatal(err)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			evs := []model.Event{
				{Type: model.EventGateVerdict, Detail: detail, At: v.At},
				{Type: model.EventWorkerNudged, Detail: string(prompt.NudgePushed)},
				{Type: model.EventWorkerNudged, Detail: string(prompt.NudgePushed)},
				{Type: model.EventReviewResult, RunID: "f1-1", Attrs: model.Attrs{model.AttrVerdict: string(model.ReviewReady),
					model.AttrRound: "1", model.AttrHead: factHead}},
			}
			for _, ev := range evs {
				ev.Project, ev.TaskID = projAlpha, "f1"
				if _, err := tx.AppendEvent(ctx, ev); err != nil {
					return err
				}
			}
			return nil
		})
		h.sql(`DELETE FROM events WHERE task_id = 'f1'`)
		h.onLoop(func(ctx context.Context) {
			got, ok, err := h.s.latestVerdict(ctx, "f1")
			if err != nil || !ok {
				t.Fatalf("latestVerdict = %v %v, want the stored verdict", ok, err)
			}
			if diff := cmp.Diff(v, got); diff != "" {
				t.Errorf("latestVerdict without the event log (-want +got):\n%s", diff)
			}
			if n, err := h.s.nudgesOf(ctx, "f1", prompt.NudgePushed); err != nil || n != 2 {
				t.Errorf("nudgesOf = %d %v, want 2", n, err)
			}
			if err := h.s.reviewEnd(ctx, h.alpha(), model.Run{ID: "f1-1", TaskID: "f1"}, model.EventReviewPosted,
				"#7 head "+factHead, time.Time{}, reviewResult{verdict: model.ReviewReady, head: factHead}); err != nil {
				t.Errorf("reviewEnd: %v", err)
			}
		})
		evs, err := h.st.Events(h.t.Context(), "f1")
		if err != nil {
			t.Fatal(err)
		}
		var round string
		for _, ev := range evs {
			if ev.Type == model.EventReviewResult {
				round = ev.Attrs[model.AttrRound]
			}
		}
		if round != "2" {
			t.Errorf("review_result round = %q, want 2: the round counts the stored rounds", round)
		}
	})

	t.Run("GH-63_a_missing_task_loop_row_is_an_error_never_a_default_decision", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.unchecked.Store(true)
		h.start()
		h.parkedTask("f2")
		h.sql(`DELETE FROM task_loop WHERE task_id = 'f2'`)
		task := h.task("f2")
		run := model.Run{ID: "f2-1", TaskID: "f2", Result: &model.Result{Kind: model.ResultDonePR, PR: 7}}
		h.onLoop(func(ctx context.Context) {
			if _, ok, err := h.s.latestVerdict(ctx, "f2"); ok || !errors.Is(err, store.ErrNotFound) {
				t.Errorf("latestVerdict = %v %v, want ErrNotFound", ok, err)
			}
			if _, err := h.s.nudgesOf(ctx, "f2", prompt.NudgePushed); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("nudgesOf = %v, want ErrNotFound", err)
			}
			if ok, err := h.s.takeLatePR(ctx, h.alpha(), task, run,
				model.Event{Type: model.EventResultReported}); ok || !errors.Is(err, store.ErrNotFound) {
				t.Errorf("takeLatePR = %v %v, want ErrNotFound", ok, err)
			}
			if err := h.s.reviewEnd(ctx, h.alpha(), run, model.EventReviewPosted, "#7 head "+factHead, time.Time{},
				reviewResult{verdict: model.ReviewReady, head: factHead}); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("reviewEnd = %v, want ErrNotFound", err)
			}
		})
		evs, err := h.st.Events(h.t.Context(), "f2")
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			if ev.Type == model.EventReviewResult || ev.Type == model.EventReviewPosted {
				t.Errorf("event %s written without the task's facts", ev.Type)
			}
		}
	})
}
