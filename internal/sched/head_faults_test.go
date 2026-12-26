package sched

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// headFaulted is pushedRig on a store whose queries q fails; its checks for error logs are off.
func headFaulted(t *testing.T) (*mergeRig, *queryFault, model.Run) {
	t.Helper()
	r, begin := pushedStepRig(t)
	q := &queryFault{}
	r.storeOpts = append(r.storeOpts, store.WithReadHook(q.read))
	r.reopen()
	r.unchecked.Store(true)
	r.start()
	return r, q, begin()
}

// see SCENARIOS GH-39, GH-40, WD-8
func TestHeadMoves(t *testing.T) {
	parallel(t)
	const taskQuery = "FROM tasks WHERE id"

	t.Run("GH-39_a_task_gated_before_the_head_was_kept_adopts_it_without_a_turn", func(t *testing.T) {
		r, run := pushedRig(t)
		var err error
		r.onLoop(func(ctx context.Context) {
			delete(r.s.heads.gated, "a1")
			err = r.s.headSeen(ctx, r.alpha(), "a1", prNumber, headed(pendingPR(), headSecond))
		})
		if err != nil {
			t.Fatalf("headSeen = %v, want nil", err)
		}
		if got := r.loopOf("a1").GatedHead; got != headSecond {
			t.Errorf("gated head = %q, want head2", got)
		}
		r.wantGateStarts(1)
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want %s", got, model.RunWorking)
		}
	})

	t.Run("GH-40_a_head_seen_twice_before_its_gate_starts_reports_the_run_once", func(t *testing.T) {
		r, run := pushedRig(t)
		r.f.answer(headed(pendingPR(), headSecond))
		var first, second error
		r.onLoop(func(ctx context.Context) {
			first = r.s.headSeen(ctx, r.alpha(), "a1", prNumber, headed(pendingPR(), headSecond))
			second = r.s.headSeen(ctx, r.alpha(), "a1", prNumber, headed(pendingPR(), headSecond))
		})
		if first != nil || second != nil {
			t.Fatalf("headSeen = %v, then %v, want nil twice", first, second)
		}
		r.gateStarts(2)
		r.wantGateStarts(2)
		if got := r.events(run.TaskID, model.EventRunState); strings.Count(strings.Join(got, "\n"), HeadDetail) != 1 {
			t.Errorf("run states = %v, want one move by the head", got)
		}
	})

	t.Run("GH-39_a_second_way_to_a_head_already_gated_starts_nothing", func(t *testing.T) {
		r, run := pushedRig(t)
		head := headed(pendingPR(), headSecond)
		r.f.answer(head)
		var reported, first, second error
		r.onLoop(func(ctx context.Context) {
			run, reported = r.s.headReport(ctx, r.alpha(), run)
			first = r.s.startGate(ctx, r.alpha(), run, prNumber, &head)
			second = r.s.startGate(ctx, r.alpha(), run, prNumber, &head)
		})
		if reported != nil || first != nil || second != nil {
			t.Fatalf("headReport = %v, startGate = %v, then %v, want nil each", reported, first, second)
		}
		r.wantGateStarts(2)
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
	})

	t.Run("WD-8_an_unreadable_task_fails_a_second_gate_start_of_the_gated_head", func(t *testing.T) {
		r, q, run := headFaulted(t)
		r.noBackground()
		head := headed(pendingPR(), r.loopOf("a1").GatedHead)
		err := r.failedOn(q, taskQuery, 0, func(ctx context.Context) error {
			return r.s.startGate(ctx, r.alpha(), run, prNumber, &head)
		})
		if !errors.Is(err, errStoreFault) || strings.Contains(err.Error(), "gate task a1") {
			t.Errorf("startGate = %v, want the bare read error before any gate turn", err)
		}
		r.wantGateStarts(1)
	})

	for _, c := range []struct {
		name string
		skip int
	}{
		{"WD-8_an_unreadable_task_fails_the_head_poll_and_the_next_pass_gates_the_head", 0},
		{"WD-8_an_unreadable_task_on_the_claim_read_fails_the_head_poll_and_the_next_pass_gates_the_head", 1},
		{"WD-8_an_unreadable_task_on_the_adoption_fails_the_head_poll_and_the_next_pass_gates_the_head", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, q, _ := headFaulted(t)
			r.f.answer(headed(pendingPR(), headSecond))
			r.noBackground()
			held, release := r.f.holdRead(func(forge.PR) bool { return true })
			r.headSeen(projAlpha, headBranch)
			r.await(held)
			q.set(taskQuery, c.skip)
			release()
			r.until(r.logged("gate the new head of #"))
			q.set("", 0)
			if got := len(r.events("a1", model.EventGateStarted)); got != 1 {
				t.Fatalf("gate starts after the failed poll = %d, want 1", got)
			}
			r.advance(ReconcileEvery)
			r.gateStarts(2)
			r.wantGateStarts(2)
		})
	}

	t.Run("SP-18_a_stop_between_the_report_and_the_gate_start_takes_the_result_again", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		held, release := r.f.holdRead(func(forge.PR) bool { return true })
		r.report(run, donePR)
		r.await(held)
		if got, task := r.run(run.ID).State, r.task("a1").State; got != model.RunReported || task != model.TaskRunning {
			t.Fatalf("run = %s, task = %s, want a reported run of a running task", got, task)
		}
		if err := r.endLoop(); err != nil {
			t.Fatalf("Run after cancel = %v, want nil", err)
		}
		release()
		r.cancel = nil
		r.drain()
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(r.events("a1", model.EventGateStarted)); got != 1 {
			t.Errorf("gate starts = %d, want 1", got)
		}
	})
}

// see SCENARIOS WD-8
func TestUndroppableLeases(t *testing.T) {
	parallel(t)
	t.Run("WD-8_leases_that_cannot_be_dropped_at_the_start_stop_the_loop", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("a1"))
		if _, err := h.st.TakeLease(t.Context(), store.LeaseRequest{Project: projAlpha, TaskID: "a1",
			Kind: model.LeaseReview, Term: LeaseSlack}); err != nil {
			t.Fatal(err)
		}
		h.fault("leases", "DELETE")
		s, err := New(Deps{Config: h.cfg, Store: h.st, Runtime: newFakeRuntime(), Picker: h.pk, Files: h.files,
			Clock: h.clk, Log: slog.New(slog.NewTextHandler(h.logs, nil))})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "drop the leases of project") {
			t.Errorf("Run = %v, want the lease drop to fail it", err)
		}
	})
}

// see SCENARIOS GH-39
func TestHeadReportOfAReportedRun(t *testing.T) {
	run := model.Run{ID: RunID("a1", 1), TaskID: "a1", State: model.RunReported}
	got, err := (&Scheduler{}).headReport(t.Context(), config.Project{}, run)
	if err != nil || got != run {
		t.Fatalf("headReport of a reported run = %+v, %v; want it unchanged and nil", got, err)
	}
}
