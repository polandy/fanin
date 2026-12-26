package sched

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/plan"
)

const raceText = "do a1 the edited way, with the tests for the queued and the started task"

// see SCENARIOS IN-9
func TestEditRacesSpawn(t *testing.T) {
	parallel(t)
	t.Run("IN-9_an_edit_before_the_run_is_written_is_the_text_the_run_gets", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := intake.New(h.cfg, h.st)
		var edited atomic.Bool
		h.beforeSpawn = func(id model.TaskID) {
			if edited.Swap(true) {
				return
			}
			ctx := model.WithActor(context.Background(), model.ActorOwner)
			text := raceText
			if _, err := svc.Edit(ctx, id, intake.EditRequest{Task: &text}); err != nil {
				t.Errorf("Edit between the spawn's read and its write = %v; want it saved", err)
			}
		}
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.quiet()
		if !edited.Load() {
			t.Fatal("the spawn never reached its sync point")
		}
		if runs := h.runs("a1"); len(runs) != 1 || runs[0].Hint != raceText {
			t.Errorf("runs = %+v; want one run with the edited text", runs)
		}
		starts := h.rt.starts()
		if len(starts) != 1 || !strings.Contains(starts[0].Prompt, raceText) {
			t.Errorf("starts = %d; want one start whose prompt carries the edited text", len(starts))
		}
	})

	t.Run("IN-9_an_edit_after_the_run_is_written_is_refused", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		text := raceText
		_, err := intake.New(h.cfg, h.st).Edit(t.Context(), "a1", intake.EditRequest{Task: &text})
		if !errors.Is(err, intake.ErrNotEditable) {
			t.Fatalf("Edit of a spawned task = %v; want ErrNotEditable", err)
		}
		if got := h.task("a1").Prompt; got != "do a1" {
			t.Errorf("prompt = %q; want the text the run got", got)
		}
	})

	t.Run("IN-9_an_edit_before_the_plan_lease_is_the_text_the_plan_run_gets", func(t *testing.T) {
		pl := &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}}
		h := newHarness(t, testConfig())
		h.withOwner()
		h.planner = pl
		svc := intake.New(h.cfg, h.st)
		var edited atomic.Bool
		h.beforeSpawn = func(id model.TaskID) {
			if edited.Swap(true) {
				return
			}
			ctx := model.WithActor(context.Background(), model.ActorOwner)
			text := raceText
			if _, err := svc.Edit(ctx, id, intake.EditRequest{Task: &text}); err != nil {
				t.Errorf("Edit between the plan read and its lease = %v; want it saved", err)
			}
		}
		h.start()
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		reqs := pl.requests()
		if len(reqs) != 1 || reqs[0].Text != raceText {
			t.Errorf("plan requests = %+v; want one run on the edited text", reqs)
		}
	})
}
