package sched

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// footerIdle is the idle status hc emits while the worker's own background footer is live.
func footerIdle() runtime.RunEvent {
	return runtime.RunEvent{Type: runtime.RunEventIdle, BGFooter: true, LastWords: "watching CI"}
}

// adopted checks that the restarted scheduler observes the run's own terminal, started no worker and kept the
// one run.
func (h *harness) adopted(run model.Run) {
	h.t.Helper()
	h.until(func() bool { return len(h.rt.observes()) > 0 })
	obs := h.rt.observes()
	if len(obs) != 1 || obs[0].Pane != run.Worker.Pane || obs[0].Agent != run.Worker.Agent {
		h.t.Errorf("observed = %+v, want the one terminal %s of %s", obs, run.Worker.Pane, run.Worker.Agent)
	}
	h.quiet()
	if n := len(h.rt.starts()); n != 0 {
		h.t.Errorf("starts after the restart = %d, want none", n)
	}
	if n := len(h.runs(run.TaskID)); n != 1 {
		h.t.Errorf("runs = %d, want the adopted run only", n)
	}
}

// noRed checks that no task_state event of id names a RED gate.
func (h *harness) noRed(id model.TaskID) {
	h.t.Helper()
	for _, s := range h.events(id, model.EventTaskState) {
		if strings.Contains(s, "RED") {
			h.t.Errorf("task states = %q, want no RED", h.events(id, model.EventTaskState))
		}
	}
}

// see SCENARIOS RP-1..RP-7
func TestRestartPhases(t *testing.T) {
	parallel(t)
	t.Run("RP-1_a_working_run_is_adopted_with_its_timers", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.advance(time.Minute)
		before := h.timers("a1")
		h.restart()
		h.adopted(run)
		if diff := cmp.Diff(before, h.timers("a1")); diff != "" {
			t.Errorf("timers after the restart (-before +after):\n%s", diff)
		}
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working", got)
		}
		h.advance(stallAfter - time.Minute)
		h.nudged(run.Worker.Agent, 1)
	})

	t.Run("RP-2_an_idle_run_awaiting_its_footer_keeps_the_ladder_step", func(t *testing.T) {
		t.Run("the status is read again before the wait ends", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.start()
			run := h.startOwner("a1")
			agent := run.Worker.Agent
			h.advance(time.Minute)
			h.send(agent, footerIdle())
			before := h.timers("a1")
			h.restart()
			h.adopted(run)
			h.send(agent, footerIdle())
			if diff := cmp.Diff(before, h.timers("a1")); diff != "" {
				t.Errorf("timers after the re-read status (-before +after):\n%s", diff)
			}
			if got := h.run(run.ID).Budget.FooterWaits; got != 1 {
				t.Fatalf("footer waits = %d, want the one from before the restart", got)
			}
			h.advance(FooterWait(h.cfg.Projects[0]))
			if got := h.run(run.ID).Budget.FooterWaits; got != 2 {
				t.Errorf("footer waits after the due wait = %d, want 2", got)
			}
			h.advance(FooterWait(h.cfg.Projects[0]))
			if got := h.rt.sent(agent); len(got) != 0 {
				t.Fatalf("prompts while the footer is awaited = %q, want none", got)
			}
			h.advance(FooterWait(h.cfg.Projects[0]))
			if got := h.nudged(agent, 1); len(got) != 1 {
				t.Errorf("prompts = %q, want one continue nudge", got)
			}
		})

		t.Run("the wait ends before the status is read again", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.start()
			run := h.startOwner("a1")
			agent := run.Worker.Agent
			h.advance(time.Minute)
			h.send(agent, footerIdle())
			h.restart()
			h.adopted(run)
			h.advance(FooterWait(h.cfg.Projects[0]))
			if due, ok := h.timers("a1")[TimerAwait]; !ok || !due.After(h.clk.Now()) {
				t.Fatalf("await timer = %v %v, want one armed to look again", due, ok)
			}
			if got := h.run(run.ID).Budget.FooterWaits; got != 1 {
				t.Errorf("footer waits = %d, want 1 until the status is known", got)
			}
			h.send(agent, footerIdle())
			if got := h.run(run.ID).Budget.FooterWaits; got != 1 {
				t.Errorf("footer waits after the re-read status = %d, want 1", got)
			}
			h.advance(FooterWait(h.cfg.Projects[0]))
			if got := h.run(run.ID).Budget.FooterWaits; got != 2 {
				t.Errorf("footer waits after the due wait = %d, want 2", got)
			}
			if got := h.rt.sent(agent); len(got) != 0 {
				t.Errorf("prompts = %q, want none", got)
			}
		})
	})

	t.Run("RP-3_an_open_dialog_stays_open_and_is_not_asked_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, pushDialogEvent())
		qs := h.openQuestions()
		if len(qs) != 1 {
			t.Fatalf("open questions = %d, want 1", len(qs))
		}
		h.stop()
		var svc *owner.Service
		h.restartWith(func(*fakeRuntime) { svc = h.withOwner() })
		h.adopted(run)
		h.send(run.Worker.Agent, pushDialogEvent())
		after := h.openQuestions()
		if len(after) != 1 || after[0].ID != qs[0].ID {
			t.Errorf("open questions = %+v, want the one from before the restart %s", after, qs[0].ID)
		}
		if n := h.notesOf("a1"); n != 1 {
			t.Errorf("notes = %d, want 1", n)
		}
		if _, err := svc.Answer(t.Context(), "a1", "2", owner.Ref{}); err != nil {
			t.Fatal(err)
		}
		h.until(func() bool { return len(h.rt.pressed(run.Worker.Agent)) > 0 })
		if diff := cmp.Diff([]string{"2"}, h.rt.pressed(run.Worker.Agent)); diff != "" {
			t.Errorf("pressed (-want +got):\n%s", diff)
		}
		if qs := h.openQuestions(); len(qs) != 0 {
			t.Errorf("open questions after the answer = %+v, want none", qs)
		}
	})

	t.Run("RP-4_a_gate_waiting_on_pending_CI_resumes_and_merges_once", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		before, loop := r.timers("a1"), r.loopOf("a1")
		verdicts := len(r.events("a1", model.EventGateVerdict))
		r.restart()
		r.noSecondWorker()
		if diff := cmp.Diff(before, r.timers("a1")); diff != "" {
			t.Errorf("timers after the restart (-before +after):\n%s", diff)
		}
		if diff := cmp.Diff(loop, r.loopOf("a1")); diff != "" {
			t.Errorf("loop state after the restart (-before +after):\n%s", diff)
		}
		if n := len(r.events("a1", model.EventGateVerdict)); n != verdicts {
			t.Errorf("gate verdicts after the restart = %d, want %d: the restart is no verdict", n, verdicts)
		}
		r.f.answer(greenPR())
		r.advance(before[gate.TimerWait].Sub(r.clk.Now()))
		r.until(r.taskIn("a1", model.TaskDone))
		r.noRed("a1")
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-5_a_review_in_flight_is_run_again_and_the_PR_merges_once", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), forge.PR{}, greenAt(headFirst))
		rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
		defer close(rv.hold)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		r.restart()
		r.noSecondWorker()
		if n := len(r.runs(run.TaskID)); n != 1 {
			t.Errorf("runs = %d, want 1", n)
		}
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst, headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges = %q, want none: the cut-off review is no verdict", n)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-6_a_merge_in_flight_is_finished_once_never_lost", func(t *testing.T) {
		cases := []struct {
			name  string
			after forge.PR
			want  []string
		}{
			{"the PR shows merged", mergedPR(), []string{merged42, hooked42}},
			{"the PR is still open", greenPR(), []string{merged42, merged42, hooked42}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				r := newMergeRig(t, mergeConfig())
				m := &blockingMerger{log: r.log, f: r.f, after: c.after, in: make(chan struct{}, 1)}
				r.merger = m
				r.start()
				run := r.ready("a1", prNumber)
				r.goMerge("a1")
				r.await(m.in)
				r.restart()
				r.until(r.taskIn("a1", model.TaskDone))
				r.noSecondWorker()
				if n := len(r.runs(run.TaskID)); n != 1 {
					t.Errorf("runs = %d, want 1", n)
				}
				if diff := cmp.Diff(c.want, r.log.all()); diff != "" {
					t.Errorf("merges (-want +got):\n%s", diff)
				}
				r.noRed("a1")
				if l := r.loopOf("a1"); l.Merging {
					t.Errorf("loop state = %+v, want the merge no longer in flight", l)
				}
			})
		}
	})

	t.Run("RP-7_events_committed_while_down_are_applied_once", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.stop()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha,
				TaskID: run.TaskID, RunID: run.ID, Detail: "pushed"}); err != nil {
				return err
			}
			return tx.SetRunResult(ctx, run.ID, donePR)
		})
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		r.noSecondWorker()
		if n := len(r.events("a1", model.EventGateVerdict)); n != 1 {
			t.Errorf("gate verdicts = %d, want 1", n)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if n := len(r.runs("a1")); n != 1 {
			t.Errorf("runs = %d, want 1", n)
		}
	})
}
