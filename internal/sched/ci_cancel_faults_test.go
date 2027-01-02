package sched

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS GH-121, GH-123
func TestStoppedCIStoreFaults(t *testing.T) {
	parallel(t)
	run := model.Run{ID: RunID("a1", 1), TaskID: "a1"}
	bare := func(h *harness, ci CIRuns) *Scheduler {
		return wired(&Scheduler{d: Deps{Store: h.st, Clock: h.clk, CIRuns: ci, Log: slog.New(slog.DiscardHandler)},
			ciRerunning: map[model.TaskID]bool{}})
	}

	t.Run("GH-121_a_cancel_that_cannot_be_recorded_is_not_sent", func(t *testing.T) {
		h := newHarness(t, stopConfig())
		h.addTask(ownerTask("a1"))
		ci := &fakeCIRuns{}
		h.fault(tableEvents, sqlInsert)
		if err := bare(h, ci).cancelRuns(t.Context(), h.cfg.Projects[0], run, "h1", []forge.RunAttempt{{ID: ciRunID, Attempt: 1}}); err == nil {
			t.Error("cancelRuns with a failing event write = nil, want an error")
		}
		if _, cancelled, _ := ci.calls(); len(cancelled) != 0 {
			t.Errorf("cancelled runs = %v, want none without the event", cancelled)
		}
	})

	t.Run("GH-123_an_unreadable_store_is_an_error_never_an_unstopped_head", func(t *testing.T) {
		h := newHarness(t, stopConfig())
		s := bare(h, &fakeCIRuns{})
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		if st, err := s.d.stoppedCI(t.Context(), "a1"); err == nil {
			t.Errorf("stoppedCI = %+v, nil; want an error", st)
		}
		if head, err := s.rejectedHead(t.Context(), h.cfg.Projects[0], "a1", prNumber, "h1"); err == nil {
			t.Errorf("rejectedHead = %q, nil; want an error", head)
		}
		if err := s.rerunStopped(t.Context(), h.cfg.Projects[0], run, "h1"); err == nil {
			t.Error("rerunStopped = nil, want an error")
		}
		s.d.Gates = &fakeGates{forge: &fakeForge{}, kind: forge.KindGitHub}
		job := mergeJob{p: h.cfg.Projects[0], run: run, pr: prNumber}
		if res, _, err := s.readGate(t.Context(), job); err == nil {
			t.Errorf("readGate = %+v, nil; want an error", res)
		}
		if res, err := s.readStuck(t.Context(), h.cfg.Projects[0], "a1", prNumber); err == nil {
			t.Errorf("readStuck = %+v, nil; want an error", res)
		}
		if _, target, err := s.gateTarget(t.Context(), h.cfg.Projects[0], "a1", prNumber); err == nil {
			t.Errorf("gateTarget = %+v, nil; want an error", target)
		}
	})

	t.Run("GH-123_an_unreadable_run_id_is_an_error", func(t *testing.T) {
		for _, bad := range []model.EventType{model.EventCICancelled, model.EventCICancelAccepted, model.EventCIRerun} {
			h := newHarness(t, stopConfig())
			h.addTask(ownerTask("a1"))
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				for _, typ := range []model.EventType{model.EventCICancelled, model.EventCICancelAccepted, model.EventCIRerun} {
					runs := "7"
					if typ == bad {
						runs = "seven"
					}
					attrs := model.Attrs{model.AttrHead: "h1", model.AttrRuns: runs}
					if typ != model.EventCIRerun {
						attrs[model.AttrAttempts] = "1"
					}
					if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: "a1", Attrs: attrs}); err != nil {
						return err
					}
				}
				return nil
			})
			if st, err := bare(h, nil).d.stoppedCI(t.Context(), "a1"); err == nil {
				t.Errorf("stoppedCI with a broken %s = %+v, nil; want an error", bad, st)
			}
		}
	})

	t.Run("GH-124_an_accepted_cancel_without_a_readable_attempt_is_an_error", func(t *testing.T) {
		for _, attempts := range []string{"first", "1,2"} {
			h := newHarness(t, stopConfig())
			h.addTask(ownerTask("a1"))
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventCICancelled, Project: projAlpha, TaskID: "a1",
					Attrs: model.Attrs{model.AttrHead: "h1", model.AttrRuns: "7", model.AttrAttempts: "1"}}); err != nil {
					return err
				}
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventCICancelAccepted, Project: projAlpha, TaskID: "a1",
					Attrs: model.Attrs{model.AttrHead: "h1", model.AttrRuns: "7", model.AttrAttempts: attempts}})
				return err
			})
			if st, err := bare(h, nil).d.stoppedCI(t.Context(), "a1"); err == nil {
				t.Errorf("stoppedCI with attempts %q = %+v, nil; want an error", attempts, st)
			}
		}
	})

	t.Run("GH-124_an_accepted_cancel_that_cannot_be_recorded_is_logged_and_no_run_counts_as_accepted", func(t *testing.T) {
		r, _, ci, _ := stopRig(t, stopConfig(), mustFix())
		r.start()
		run := r.startPR("a1", "")
		r.sql(`CREATE TRIGGER fault_accept BEFORE INSERT ON events WHEN NEW.detail LIKE 'cancel of runs %' ` +
			`BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		r.redRound(run, 1)
		r.cancelledRuns(ci, 1)
		if log := r.logs.String(); !strings.Contains(log, CIAcceptUnstored) {
			t.Errorf("log lacks %q", CIAcceptUnstored)
		}
		if st, err := r.s.d.stoppedCI(t.Context(), "a1"); err != nil || len(st.Of("h1").All) != 1 || len(st.Of("h1").Runs) != 0 {
			t.Errorf("stoppedCI = %+v, %v; want the stop of h1 without a run", st, err)
		}
	})

	// stored records evs, each naming a type, a head ("" leaves it out) and a run, and returns what they say about the stops of a1.
	type stop struct {
		typ  model.EventType
		head string
		run  string
	}
	stored := func(t *testing.T, evs ...stop) (gate.StoppedHeads, error) {
		t.Helper()
		h := newHarness(t, stopConfig())
		h.addTask(ownerTask("a1"))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			for _, ev := range evs {
				attrs := model.Attrs{model.AttrRuns: ev.run}
				if ev.head != "" {
					attrs[model.AttrHead] = ev.head
				}
				if ev.typ == model.EventCIRerun {
					attrs[model.AttrStoppedEnd] = stoppedEnd.Format(time.RFC3339Nano)
				} else {
					attrs[model.AttrAttempts] = "1"
				}
				if _, err := tx.AppendEvent(ctx, model.Event{Type: ev.typ, Project: projAlpha, TaskID: "a1", Attrs: attrs}); err != nil {
					return err
				}
			}
			return nil
		})
		return bare(h, nil).d.stoppedCI(t.Context(), "a1")
	}

	t.Run("GH-124_each_head_has_its_own_stop_accept_and_rerun", func(t *testing.T) {
		st, err := stored(t, stop{model.EventCICancelled, "h1", "7"}, stop{model.EventCICancelled, "h2", "8"},
			stop{model.EventCICancelAccepted, "h1", "7"}, stop{model.EventCIRerun, "h1", "7"})
		if err != nil || len(st) != 2 {
			t.Fatalf("stoppedCI = %+v, %v; want two heads", st, err)
		}
		if h1 := st.Of("h1"); len(h1.All) != 1 || h1.All[0].ID != 7 || len(h1.Runs) != 1 || !h1.Answered {
			t.Errorf("stop of h1 = %+v, want run 7 accepted and answered", h1)
		}
		if h2 := st.Of("h2"); len(h2.All) != 1 || h2.All[0].ID != 8 || len(h2.Runs) != 0 || h2.Answered {
			t.Errorf("stop of h2 = %+v, want run 8 neither accepted nor answered", h2)
		}
		if h3 := st.Of("h3"); h3.Head != "" {
			t.Errorf("stop of h3 = %+v, want none", h3)
		}
	})

	t.Run("GH-124_the_newest_stop_of_a_head_is_not_answered_by_what_came_before_it", func(t *testing.T) {
		st, err := stored(t, stop{model.EventCICancelled, "h1", "7"}, stop{model.EventCICancelAccepted, "h1", "7"},
			stop{model.EventCIRerun, "h1", "7"}, stop{model.EventCICancelled, "h1", "9"}, stop{model.EventCICancelled, "h2", "8"})
		if h1 := st.Of("h1"); err != nil || len(st) != 2 || len(h1.All) != 1 || h1.All[0].ID != 9 || len(h1.Runs) != 0 || h1.Answered {
			t.Errorf("stop of h1 = %+v, %v; want run 9 neither accepted nor answered", h1, err)
		}
	})

	t.Run("GH-124_a_broken_stop_of_any_head_is_an_error", func(t *testing.T) {
		for _, bad := range []stop{{model.EventCICancelled, "h1", "seven"}, {model.EventCICancelled, "", "7"}} {
			if st, err := stored(t, bad, stop{model.EventCICancelled, "h2", "8"}); err == nil {
				t.Errorf("stoppedCI after %+v = %+v, nil; want an error", bad, st)
			}
		}
	})

	t.Run("GH-123_a_rerun_without_a_readable_end_is_an_error", func(t *testing.T) {
		for _, attrs := range []model.Attrs{{model.AttrHead: "h1", model.AttrRuns: "7"},
			{model.AttrHead: "h1", model.AttrRuns: "7", model.AttrStoppedEnd: "noon"}} {
			h := newHarness(t, stopConfig())
			h.addTask(ownerTask("a1"))
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventCICancelled, Project: projAlpha, TaskID: "a1",
					Attrs: model.Attrs{model.AttrHead: "h1", model.AttrRuns: "7", model.AttrAttempts: "1"}}); err != nil {
					return err
				}
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventCICancelAccepted, Project: projAlpha, TaskID: "a1",
					Attrs: model.Attrs{model.AttrHead: "h1", model.AttrRuns: "7", model.AttrAttempts: "1"}}); err != nil {
					return err
				}
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventCIRerun, Project: projAlpha, TaskID: "a1", Attrs: attrs})
				return err
			})
			if st, err := bare(h, nil).d.stoppedCI(t.Context(), "a1"); err == nil {
				t.Errorf("stoppedCI with %v = %+v, nil; want an error", attrs, st)
			}
		}
	})

	t.Run("GH-123_a_rerun_that_cannot_be_recorded_fails_the_step_and_is_recorded_later", func(t *testing.T) {
		r, rv, ci, live, w := stoppedRound(t)
		ci.onRerun = func() {
			r.f.answer(rerunOfRun(greenAt("h1"), forge.CheckSuccess))
			if err := r.exec(r.ctx(), `CREATE TRIGGER fault_rerun BEFORE INSERT ON events WHEN NEW.detail LIKE 'runs 7 on h1%' `+
				`BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
				t.Error(err)
			}
		}
		readyAgain(rv, live)
		r.report(w, donePR)
		r.until(r.logged("record the CI rerun of a1"))
		if got := r.ciEvents(model.EventCIRerun); len(got) != 0 {
			t.Errorf("ci_rerun events = %v, want none while the write fails", got)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s", got, model.TaskGating)
		}
		r.sql(`DROP TRIGGER fault_rerun`)
		ci.mu.Lock()
		ci.noneLeft = true
		ci.mu.Unlock()
		r.noBackground()
		r.advance(gate.WatchInterval)
		r.until(r.hasEvent("a1", model.EventCIRerun))
		r.noBackground()
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
	})
}

// see SCENARIOS GH-121, GH-122, GH-123
func TestStoppedCIGuards(t *testing.T) {
	parallel(t)
	t.Run("GH-122_a_head_stopped_before_and_a_head_not_reviewed_are_never_stopped", func(t *testing.T) {
		r, _, ci, _, run := stoppedRound(t)
		r.onLoop(func(ctx context.Context) {
			for _, head := range []string{"h1", "h2"} {
				if got, err := r.s.rejectedHead(ctx, r.alpha(), "a1", prNumber, head); err != nil || got != "" {
					t.Errorf("rejectedHead for %s = %q, %v; want none", head, got, err)
				}
				r.s.stopRejectedCI(ctx, r.alpha(), run, prNumber, head)
			}
		})
		if asked, cancelled, _ := ci.calls(); len(asked) != 1 || len(cancelled) != 1 {
			t.Errorf("forge asked for %v, cancelled %v; want only the first stop", asked, cancelled)
		}
	})

	t.Run("GH-121_an_unreadable_blocker_ledger_is_logged_and_nothing_is_cancelled", func(t *testing.T) {
		r, _, ci, _ := stopRig(t, stopConfig(), openBlocker("D1", model.BlockerDescription))
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.noBackground()
		r.onLoop(func(ctx context.Context) {
			if err := r.exec(ctx, `ALTER TABLE blocker_ledgers RENAME TO ledgers_gone`); err != nil {
				t.Error(err)
			}
			r.s.stopRejectedCI(ctx, r.alpha(), run, prNumber, "h1")
			if err := r.exec(ctx, `ALTER TABLE ledgers_gone RENAME TO blocker_ledgers`); err != nil {
				t.Error(err)
			}
		})
		if log := r.logs.String(); !strings.Contains(log, CIStopSkipped) || !strings.Contains(log, "read the blocker ledger") {
			t.Errorf("log lacks %q with the unreadable ledger", CIStopSkipped)
		}
		if asked, cancelled, _ := ci.calls(); len(asked)+len(cancelled) != 0 {
			t.Errorf("forge asked for %v, cancelled %v; want no call", asked, cancelled)
		}
	})

	t.Run("GH-123_a_rerun_in_flight_starts_no_second_one", func(t *testing.T) {
		r, _, ci, _, run := stoppedRound(t)
		r.onLoop(func(ctx context.Context) {
			r.s.ciRerunning["a1"] = true
			if err := r.s.rerunStopped(ctx, r.alpha(), run, "h1"); err != nil {
				t.Errorf("rerunStopped = %v", err)
			}
			delete(r.s.ciRerunning, "a1")
			if err := r.s.rerunStopped(ctx, r.alpha(), run, "h1"); err != nil {
				t.Errorf("rerunStopped = %v", err)
			}
		})
		r.until(r.hasEvent("a1", model.EventCIRerun))
		if got := ci.rerunTries(); got != 1 {
			t.Errorf("rerun tries = %d, want 1: only the call without one in flight", got)
		}
	})

	t.Run("GH-123_an_answered_stop_starts_no_second_rerun", func(t *testing.T) {
		r, _, ci, _, run := stoppedRound(t)
		r.onLoop(func(ctx context.Context) {
			if err := r.s.rerunStopped(ctx, r.alpha(), run, "h1"); err != nil {
				t.Errorf("rerunStopped = %v", err)
			}
		})
		r.until(r.hasEvent("a1", model.EventCIRerun))
		r.onLoop(func(ctx context.Context) {
			if err := r.s.rerunStopped(ctx, r.alpha(), run, "h1"); err != nil {
				t.Errorf("rerunStopped on the answered stop = %v", err)
			}
		})
		r.noBackground()
		if got := ci.rerunTries(); got != 1 {
			t.Errorf("rerun tries = %d, want the one of the first call, which is its positive control", got)
		}
		if got := r.ciEvents(model.EventCIRerun); len(got) != 1 || got[0] != runOfH1 {
			t.Errorf("ci_rerun events = %v, want the one %q of the first call", got, runOfH1)
		}
	})

	t.Run("GH-123_a_head_nothing_was_stopped_on_starts_no_rerun", func(t *testing.T) {
		r, _, ci, _, run := stoppedRound(t)
		r.onLoop(func(ctx context.Context) {
			if err := r.s.rerunStopped(ctx, r.alpha(), run, "h2"); err != nil {
				t.Errorf("rerunStopped on h2 = %v", err)
			}
		})
		r.noBackground()
		if got := ci.rerunTries(); got != 0 {
			t.Errorf("rerun tries on h2 = %d, want 0: nothing was stopped there", got)
		}
		if got := r.ciEvents(model.EventCIRerun); len(got) != 0 {
			t.Errorf("ci_rerun events = %v, want none for h2", got)
		}
		r.onLoop(func(ctx context.Context) {
			if err := r.s.rerunStopped(ctx, r.alpha(), run, "h1"); err != nil {
				t.Errorf("rerunStopped on h1 = %v", err)
			}
		})
		r.until(r.hasEvent("a1", model.EventCIRerun))
		if got := ci.rerunTries(); got != 1 {
			t.Errorf("rerun tries = %d, want the one for h1, which is its positive control", got)
		}
	})
}

// see SCENARIOS GH-121
func TestCIOfAColdHandoverIsCancelled(t *testing.T) {
	parallel(t)
	t.Run("GH-121_a_review_that_hands_a_cold_worker_over_cancels_the_runs_too", func(t *testing.T) {
		cfg := stopConfig()
		cfg.Projects[0].Budgets.ColdHandoverTokens = coldTokens
		r, rv, ci, _ := stopRig(t, cfg, mustFix())
		rv.posts = nil // the red shows only once the review is recorded: a read between the two ends the review
		r.start()
		run := r.startPR("a1", "")
		r.withContext(run.ID, bigContext)
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventReviewPosted))
		r.noBackground()
		r.f.answer(ciOfRun(headed(reviewRedPR(), "h1"), forge.CheckPending))
		r.advance(pastTTL)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		starts := r.rt.starts()
		if got := starts[len(starts)-1].Prompt; !strings.Contains(got, ColdFirstInstruction) {
			t.Errorf("fresh run prompt = %q, want the nudge as its first instruction", got)
		}
		if got := r.cancelledRuns(ci, 1); len(got) != 1 || got[0] != ciRunID {
			t.Errorf("cancelled runs = %v, want %d", got, ciRunID)
		}
	})
}

// see SCENARIOS GH-121
func TestCIOfAGoneWorkerIsCancelled(t *testing.T) {
	parallel(t)
	t.Run("GH-121_a_review_whose_worker_terminal_is_gone_cancels_the_runs_too", func(t *testing.T) {
		r, _, ci, _ := stopRig(t, stopConfig(), mustFix())
		r.rt.promptErrs = map[string]error{
			AgentName("a1", 1): fmt.Errorf("%w: %w: gone", runtime.ErrPromptRefused, runtime.ErrTerminalGone)}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		starts := r.rt.starts()
		if got := starts[len(starts)-1].Prompt; !strings.Contains(got, reviewNote) {
			t.Errorf("fresh run prompt = %q, want the review", got)
		}
		if got := r.cancelledRuns(ci, 1); len(got) != 1 || got[0] != ciRunID {
			t.Errorf("cancelled runs = %v, want %d", got, ciRunID)
		}
		if got := r.ciStops(); len(got) != 1 {
			t.Errorf("ci_cancelled events = %v, want one", got)
		}
	})
}
