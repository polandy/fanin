package sched

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/store"
)

// stuckGates hands out a reader whose first PR read waits for its ctx; every later read answers from forge.
type stuckGates struct {
	forge *fakeForge
	in    chan struct{}
	mu    sync.Mutex
	stuck bool
}

func (g *stuckGates) For(_ context.Context, _ config.Project, pr int) (gate.Reader, gate.Target, error) {
	return &stuckReader{g: g}, gate.Target{Kind: forge.KindGitHub, Repo: repoAlpha, Number: pr, Base: baseMain}, nil
}

type stuckReader struct{ g *stuckGates }

func (r *stuckReader) PR(ctx context.Context, repo string, number int) (forge.PR, error) {
	r.g.mu.Lock()
	first := !r.g.stuck
	r.g.stuck = true
	r.g.mu.Unlock()
	if first {
		r.g.in <- struct{}{}
		<-ctx.Done()
		return forge.PR{}, ctx.Err()
	}
	return r.g.forge.PR(ctx, repo, number)
}

func (r *stuckReader) Files(ctx context.Context, repo string, number int) ([]string, error) {
	return r.g.forge.Files(ctx, repo, number)
}

func (r *stuckReader) Patches(ctx context.Context, repo string, number int) ([]forge.FilePatch, error) {
	return r.g.forge.Patches(ctx, repo, number)
}

// stuckReviewer never returns from its first review until release closes, whatever its ctx; later reviews go to
// next.
type stuckReviewer struct {
	next    PRReviewer
	in      chan struct{}
	release chan struct{}
	mu      sync.Mutex
	n       int
}

func (r *stuckReviewer) Review(ctx context.Context, p config.Project, run model.Run, pr int, head,
	since string) (ReviewOutcome, error) {
	r.mu.Lock()
	r.n++
	first := r.n == 1
	r.mu.Unlock()
	if first {
		r.in <- struct{}{}
		<-r.release
		return ReviewOutcome{Head: head, Verdict: model.ReviewReady}, nil
	}
	return r.next.Review(ctx, p, run, pr, head, since)
}

func (r *stuckReviewer) Clear(ctx context.Context, p config.Project, pr int) error {
	return r.next.Clear(ctx, p, pr)
}

func (r *stuckReviewer) Accept(ctx context.Context, p config.Project, pr int, head string) error {
	return r.next.Accept(ctx, p, pr, head)
}

// held maps a test to the channels released returned; the harness of the test closes them after its loop stopped.
var held sync.Map

// released returns a channel that is closed after the scheduler of t stopped and before its goroutines are awaited.
func released(t *testing.T) chan struct{} {
	ch := make(chan struct{})
	prev, _ := held.LoadOrStore(t, &[]chan struct{}{})
	*prev.(*[]chan struct{}) = append(*prev.(*[]chan struct{}), ch)
	return ch
}

// releaseHeld closes the channels released returned for t.
func releaseHeld(t *testing.T) {
	if v, ok := held.LoadAndDelete(t); ok {
		for _, ch := range *v.(*[]chan struct{}) {
			close(ch)
		}
	}
}

// expire moves the clock past the lease term of kind and one reconciliation interval.
func (h *harness) expire(kind model.LeaseKind) {
	h.t.Helper()
	h.advance(leaseTerm(h.s.projects[0], kind) + ReconcileEvery)
}

// settled waits for an idle loop with no lease held, so a clock jump cannot expire a read that already returned.
func (h *harness) settled() {
	h.t.Helper()
	h.until(h.calm)
}

// calm reports whether the loop last waited idle and no lease is left; one step can end a lease and take the next.
func (h *harness) calm() bool {
	if !h.idle.Load() {
		return false
	}
	ls, err := h.st.Leases(h.t.Context())
	if err != nil {
		h.t.Errorf("read leases: %v", err)
		return false
	}
	return len(ls) == 0
}

func (h *harness) leases() []store.Lease {
	h.t.Helper()
	ls, err := h.st.Leases(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	return ls
}

// faultLease makes op (INSERT or DELETE) on a lease of kind fail until clearLeaseFault.
func (h *harness) faultLease(op string, kind model.LeaseKind) {
	h.t.Helper()
	row := map[string]string{"INSERT": "NEW", "DELETE": "OLD"}[op]
	h.sql(fmt.Sprintf(`CREATE TRIGGER fault_lease_%s_%s BEFORE %s ON leases WHEN %s.kind = '%s' `+
		`BEGIN SELECT RAISE(ABORT, 'injected fault'); END`, op, kind, op, row, kind))
}

func (h *harness) clearLeaseFault(op string, kind model.LeaseKind) {
	h.t.Helper()
	h.sql(fmt.Sprintf(`DROP TRIGGER fault_lease_%s_%s`, op, kind))
}

// blockedPick makes each pick of h wait for its ctx and returns the channel the pick signals on as it starts.
func blockedPick(h *harness) chan struct{} {
	in := make(chan struct{}, 1)
	h.pk.block = true
	h.pk.during = func() { in <- struct{}{} }
	return in
}

// see SCENARIOS WD-9
func TestLeaseExpiry(t *testing.T) {
	parallel(t)
	t.Run("WD-9_a_gate_read_that_never_returns_is_read_again", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		g := &stuckGates{forge: r.f, in: make(chan struct{}, 1)}
		r.gates = g
		r.start()
		run := r.startAnalysis("a1")
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		r.await(g.in)
		if n := len(r.leases()); n != 1 {
			t.Fatalf("leases during the read = %d, want 1", n)
		}
		r.expire(model.LeaseGate)
		r.reconciled("a1", ReconcileLeaseExpired+string(model.LeaseGate))
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		r.until(func() bool { return len(r.leases()) == 0 })
	})

	t.Run("WD-9_a_review_that_never_returns_counts_as_failed_and_runs_again", func(t *testing.T) {
		release := released(t)
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		stuck := &stuckReviewer{next: rv, in: make(chan struct{}, 1), release: release}
		r.reviewer = stuck
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.await(stuck.in)
		r.expire(model.LeaseReview)
		r.reconciled("a1", ReconcileLeaseExpired+string(model.LeaseReview))
		r.until(r.logged(ReviewFailed))
		r.quiet()
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("WD-9_a_pre-go_check_that_never_returns_asks_the_owner_and_never_merges", func(t *testing.T) {
		fr := &preGoRunner{out: preGoOut, in: make(chan struct{}, 1), block: make(chan struct{})}
		r := preGoRig(t, fr)
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.await(fr.in)
		r.goMerge("a1")
		r.expire(model.LeasePreGo)
		r.reconciled("a1", ReconcileLeaseExpired+string(model.LeasePreGo))
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.noMerge()
	})

	t.Run("WD-9_a_pick_that_never_returns_spawns_without_a_hint", func(t *testing.T) {
		h := newHarness(t, testConfig())
		in := blockedPick(h)
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.await(in)
		h.expire(model.LeasePick)
		h.reconciled("a1", ReconcileLeaseExpired+string(model.LeasePick))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	})

	t.Run("WD-9_a_plan_run_that_never_returns_fails_the_task", func(t *testing.T) {
		release := released(t)
		in := make(chan struct{}, 1)
		pl := &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}, during: func() {
			in <- struct{}{}
			<-release
		}}
		h, _ := planHarness(t, pl)
		h.addTask(planTask("p1"))
		h.await(in)
		h.expire(model.LeasePlan)
		h.reconciled("p1", ReconcileLeaseExpired+string(model.LeasePlan))
		h.until(h.taskIn("p1", model.TaskFailed))
	})

	t.Run("WD-9_a_merge_that_never_returns_asks_the_owner", func(t *testing.T) {
		release := released(t)
		r := newMergeRig(t, mergeConfig())
		in := make(chan struct{}, 1)
		r.m.during = func() {
			in <- struct{}{}
			<-release
		}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(in)
		r.expire(model.LeaseMerge)
		r.reconciled("a1", ReconcileLeaseExpired+string(model.LeaseMerge))
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
	})

	t.Run("WD-9_a_result_after_the_lease_ended_is_dropped", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.onLoop(func(ctx context.Context) {
			l, _, err := h.s.takeLease(ctx, h.s.projects[0], "a1", model.LeaseReview, "", nil)
			if err != nil {
				t.Errorf("takeLease: %v", err)
				return
			}
			if ended, err := h.st.EndLease(ctx, l); err != nil || !ended {
				t.Errorf("EndLease = %v, %v; want true", ended, err)
				return
			}
			if h.s.endLease(ctx, l) {
				t.Error("endLease of a lease the store no longer holds = true, want false")
			}
			if len(h.s.inflight) != 0 {
				t.Errorf("in flight after the drop = %v, want none", h.s.inflight)
			}
		})
		h.until(h.logged(LeaseStaleLog))
	})
}

// see SCENARIOS WD-9
func TestLeaseFaults(t *testing.T) {
	parallel(t)
	t.Run("WD-9_an_unwritable_lease_starts_no_pick_and_is_retried", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.fault("leases", "INSERT")
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.logged(stepFailed))
		if n := h.pk.calls(); n != 0 {
			t.Fatalf("picks = %d, want none without a lease", n)
		}
		h.clearFault("leases", "INSERT")
		h.advance(RetryAfter)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	})

	t.Run("WD-9_an_expiry_the_store_cannot_record_reports_nothing_until_it_can", func(t *testing.T) {
		h := newHarness(t, testConfig())
		in := blockedPick(h)
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.await(in)
		h.fault("leases", "DELETE")
		h.expire(model.LeasePick)
		h.until(h.logged(stepFailed))
		if n := len(h.runs("a1")); n != 0 {
			t.Fatalf("runs = %d, want none while the expiry is unrecorded", n)
		}
		h.clearFault("leases", "DELETE")
		h.advance(RetryAfter + ReconcileEvery)
		h.reconciled("a1", ReconcileLeaseExpired+string(model.LeasePick))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	})

	t.Run("WD-9_a_restart_drops_the_leases_of_the_process_before", func(t *testing.T) {
		h := newHarness(t, testConfig())
		in := blockedPick(h)
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.await(in)
		h.stop()
		h.pk.mu.Lock()
		h.pk.block, h.pk.during = false, nil
		h.pk.mu.Unlock()
		h.restart()
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if ls := h.leases(); len(ls) != 0 {
			t.Errorf("leases after the restart = %v, want none", ls)
		}
	})

	// Each activity whose lease cannot be stored does not start, fails the step and runs once the store answers.
	for _, tc := range []struct {
		kind  model.LeaseKind
		drive func(r *mergeRig)
	}{
		{model.LeaseGate, func(r *mergeRig) {
			r.report(r.startAnalysis("a1"), model.Result{Kind: model.ResultDonePR, PR: prNumber})
		}},
		{model.LeaseReview, func(r *mergeRig) { r.report(r.startPR("a1", ""), donePR) }},
		{model.LeasePreGo, func(r *mergeRig) { r.report(r.startPR("a1", ""), donePR) }},
		{model.LeaseMerge, func(r *mergeRig) {
			r.ready("a1", prNumber)
			r.goMerge("a1")
		}},
	} {
		t.Run("WD-9_an_unwritable_"+string(tc.kind)+"_lease_starts_nothing_and_is_retried", func(t *testing.T) {
			var r *mergeRig
			switch tc.kind {
			case model.LeaseReview:
				r, _ = reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
			case model.LeasePreGo:
				r = preGoRig(t, &preGoRunner{out: preGoOut})
			default:
				r = newMergeRig(t, mergeConfig())
			}
			r.faultLease("INSERT", tc.kind)
			r.start()
			tc.drive(r)
			r.until(r.logged(stepFailed))
			if n := len(r.log.all()); n != 0 {
				t.Fatalf("merges = %d, want none without a lease", n)
			}
			r.clearLeaseFault("INSERT", tc.kind)
			r.advance(RetryAfter + ReconcileEvery)
			if tc.kind == model.LeaseGate || tc.kind == model.LeasePreGo {
				r.until(r.hasEvent("a1", model.EventGateVerdict))
				r.goMerge("a1")
			}
			r.until(r.taskIn("a1", model.TaskDone))
		})
	}

	t.Run("WD-9_a_report_of_an_expired_lease_that_fails_is_retried", func(t *testing.T) {
		fr := &preGoRunner{out: preGoOut, in: make(chan struct{}, 1), block: make(chan struct{})}
		r := preGoRig(t, fr)
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.await(fr.in)
		r.fault("tasks", "UPDATE")
		r.expire(model.LeasePreGo)
		r.reconciled("a1", ReconcileLeaseExpired+string(model.LeasePreGo))
		r.until(r.logged(stepFailed))
		r.clearFault("tasks", "UPDATE")
		r.advance(RetryAfter + ReconcileEvery)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.noMerge()
	})

	t.Run("WD-9_an_expired_pre-go_check_of_a_canceled_task_asks_nobody", func(t *testing.T) {
		fr := &preGoRunner{out: preGoOut, in: make(chan struct{}, 1), block: make(chan struct{})}
		r := preGoRig(t, fr)
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.await(fr.in)
		r.cancelTask("a1")
		r.until(r.taskIn("a1", model.TaskCanceled))
		r.expire(model.LeasePreGo)
		r.reconciled("a1", ReconcileLeaseExpired+string(model.LeasePreGo))
		r.quiet()
		if !r.taskIn("a1", model.TaskCanceled)() {
			t.Error("task left canceled after its pre-go lease expired")
		}
	})

	t.Run("WD-9_a_pre-go_result_after_its_lease_ended_gives_no_verdict", func(t *testing.T) {
		fr := &preGoRunner{out: preGoOut, in: make(chan struct{}, 1), block: make(chan struct{})}
		r := preGoRig(t, fr)
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.await(fr.in)
		// Ended in the store alone, so the activity is not cancelled and its result always reaches the loop.
		for _, l := range r.leases() {
			if ended, err := r.st.EndLease(t.Context(), l); err != nil || !ended {
				t.Fatalf("EndLease of %s = %v, %v; want true", l.Kind, ended, err)
			}
		}
		close(fr.block)
		r.until(r.logged(LeaseStaleLog))
		r.noBackground()
		if v := r.events("a1", model.EventGateVerdict); len(v) != 0 {
			t.Errorf("verdicts = %q, want the late check result dropped", v)
		}
		r.noMerge()
	})

	t.Run("WD-9_an_expired_lease_this_process_never_took_is_ended_alone", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if _, err := h.st.TakeLease(t.Context(), store.LeaseRequest{Project: projAlpha, TaskID: "a1",
			Kind: model.LeaseReview, Term: LeaseSlack}); err != nil {
			t.Fatal(err)
		}
		h.advance(LeaseSlack + ReconcileEvery)
		h.reconciled("a1", ReconcileLeaseExpired+string(model.LeaseReview))
		if ls := h.leases(); len(ls) != 0 {
			t.Errorf("leases after the pass = %v, want none", ls)
		}
		if h.logged(LeaseExpiredLog)() {
			t.Error("a lease of no activity here was reported as restarted")
		}
	})

	t.Run("WD-9_an_unendable_lease_drops_the_result_until_the_reconciler_ends_it", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.faultLease("DELETE", model.LeasePick)
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.until(h.logged(stepFailed))
		if n := len(h.runs("a1")); n != 0 {
			t.Fatalf("runs = %d, want none while the lease cannot end", n)
		}
		h.clearLeaseFault("DELETE", model.LeasePick)
		h.expire(model.LeasePick)
		h.reconciled("a1", ReconcileLeaseExpired+string(model.LeasePick))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	})
}
