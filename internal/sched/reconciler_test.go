package sched

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// fakeReconcileHost is the part of the scheduler a Reconciler test calls; any other host call panics on the nil
// embedded interface, so a test fails loudly when the reconciler reaches further than it should.
type fakeReconcileHost struct {
	reconcileHost
	st       *store.Store
	projects []config.Project
	failed   []error
	posted   int
	events   []model.Event
}

func (f *fakeReconcileHost) cursorOf(string) int64 { return 0 }

func (f *fakeReconcileHost) onStoreEvent(_ context.Context, ev model.Event) error {
	f.events = append(f.events, ev)
	return nil
}

func (f *fakeReconcileHost) logFor(string, model.TaskID, model.RunID) *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func (f *fakeReconcileHost) project(name string) (config.Project, bool) {
	for _, p := range f.projects {
		if p.Name == name {
			return p, true
		}
	}
	return config.Project{}, false
}

func (f *fakeReconcileHost) projectList() []config.Project { return f.projects }
func (f *fakeReconcileHost) stopping() bool                { return false }
func (f *fakeReconcileHost) waitDriver(model.Task, []model.Run) model.DriverKind {
	return ""
}
func (f *fakeReconcileHost) fail(_ context.Context, err error) {
	f.failed = append(f.failed, err)
}

func (f *fakeReconcileHost) transition(ctx context.Context, fn func(ctx context.Context, tx *store.Tx) error) error {
	return f.st.Transition(ctx, fn)
}

// goCounted and post run fn at once: the unit test has no loop goroutine.
func (f *fakeReconcileHost) goCounted(ctx context.Context, _ *slog.Logger, fn func(context.Context)) {
	fn(ctx)
}
func (f *fakeReconcileHost) post(ctx context.Context, fn func(context.Context)) bool {
	f.posted++
	fn(ctx)
	return true
}

func newUnitReconciler(t *testing.T, d Deps) (*Reconciler, *fakeReconcileHost) {
	t.Helper()
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	host := &fakeReconcileHost{st: d.Store, projects: []config.Project{{Name: projAlpha}}}
	rc := newReconciler(&d, host)
	return &rc, host
}

// reconciledEvents lists the reasons of the reconciled events in st.
func reconciledEvents(t *testing.T, st *store.Store) []string {
	t.Helper()
	evs, err := st.EventsAfter(t.Context(), 0, EventBatch)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventReconciled {
			out = append(out, ev.Detail)
		}
	}
	return out
}

// see SCENARIOS WD-9
func TestReconcilerLeases(t *testing.T) {
	p := config.Project{Name: projAlpha}
	t.Run("WD-9_a_taken_lease_is_in_flight_until_it_ends", func(t *testing.T) {
		st := openStore(t)
		seedTask(t, st, model.Task{ID: "a1", Project: projAlpha, Shape: model.ShapePR, State: model.TaskGating})
		rc, host := newUnitReconciler(t, Deps{Store: st, Clock: clock.NewManual(epoch)})
		l, actx, err := rc.takeLease(t.Context(), p, "a1", model.LeaseGate, "read", nil)
		if err != nil {
			t.Fatal(err)
		}
		if !rc.inFlight("a1", model.LeaseGate) || rc.inFlight("a1", model.LeaseMerge) {
			t.Errorf("inFlight = %v, want only the gate lease in flight", rc.inflight)
		}
		if held, err := rc.hasLease(t.Context(), "a1", model.LeaseGate); err != nil || !held {
			t.Errorf("hasLease = %v, %v; want the stored lease", held, err)
		}
		if !rc.endLease(t.Context(), l) || actx.Err() == nil || len(rc.inflight) != 0 || len(host.failed) != 0 {
			t.Errorf("after endLease: ctx %v, in flight %v, failed %v; want the ctx ended and nothing left",
				actx.Err(), rc.inflight, host.failed)
		}
		if rc.endLease(t.Context(), l) {
			t.Error("a second endLease = true, want false: the lease ended before")
		}
	})
	t.Run("WD-9_an_unwritable_store_refuses_the_lease", func(t *testing.T) {
		rc, _ := newUnitReconciler(t, Deps{Store: closedStore(t, clock.NewManual(epoch)), Clock: clock.NewManual(epoch)})
		if _, _, err := rc.takeLease(t.Context(), p, "a1", model.LeaseGate, "read", nil); err == nil ||
			len(rc.inflight) != 0 {
			t.Errorf("takeLease on a closed store = %v with %v in flight, want an error and none", err, rc.inflight)
		}
	})
	t.Run("WD-9_an_unreadable_store_is_an_error_never_a_lease", func(t *testing.T) {
		rc, host := newUnitReconciler(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if held, err := rc.hasLease(t.Context(), "a1", model.LeaseGate); err == nil || held {
			t.Errorf("hasLease on a closed store = %v, %v; want an error", held, err)
		}
		if rc.endLease(t.Context(), store.Lease{TaskID: "a1", Kind: model.LeaseGate}) || len(host.failed) != 1 {
			t.Errorf("endLease on a closed store: failed %v, want false and one failure", host.failed)
		}
	})
}

// see SCENARIOS WD-9
func TestReconcilerExpireLeases(t *testing.T) {
	p := config.Project{Name: projAlpha}
	setup := func(t *testing.T, expired func(context.Context) error) (*Reconciler, *store.Store, *clock.Manual) {
		t.Helper()
		clk := clock.NewManual(epoch)
		st := storetest.Open(t, clk)
		seedTask(t, st, model.Task{ID: "a1", Project: projAlpha, Shape: model.ShapePR, State: model.TaskGating})
		rc, _ := newUnitReconciler(t, Deps{Store: st, Clock: clk})
		if _, _, err := rc.takeLease(t.Context(), p, "a1", model.LeaseGate, "read", expired); err != nil {
			t.Fatal(err)
		}
		return rc, st, clk
	}
	leases := func(t *testing.T, st *store.Store) []store.Lease {
		t.Helper()
		ls, err := st.Leases(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return ls
	}
	t.Run("WD-9_an_expired_lease_ends_with_a_reconciled_event_and_restarts_its_activity", func(t *testing.T) {
		restarted := 0
		rc, st, clk := setup(t, func(context.Context) error { restarted++; return nil })
		clk.Advance(leaseTerm(p, model.LeaseGate) + time.Second)
		if err := rc.expireLeases(t.Context(), leases(t, st)); err != nil {
			t.Fatal(err)
		}
		got := reconciledEvents(t, st)
		if restarted != 1 || len(rc.inflight) != 0 || len(got) != 1 || got[0] != ReconcileLeaseExpired+string(model.LeaseGate) {
			t.Errorf("restarted %d, in flight %v, reconciled %v; want one restart, none left and one event",
				restarted, rc.inflight, got)
		}
	})
	t.Run("WD-9_a_lease_within_its_term_is_left_alone", func(t *testing.T) {
		restarted := 0
		rc, st, _ := setup(t, func(context.Context) error { restarted++; return nil })
		if err := rc.expireLeases(t.Context(), leases(t, st)); err != nil || restarted != 0 || len(rc.inflight) != 1 {
			t.Errorf("expireLeases = %v, restarted %d, in flight %v; want the lease kept", err, restarted, rc.inflight)
		}
	})
	t.Run("WD-9_a_failed_restart_is_retried_by_the_next_pass", func(t *testing.T) {
		calls := 0
		rc, st, clk := setup(t, func(context.Context) error {
			calls++
			if calls == 1 {
				return errUnitStore
			}
			return nil
		})
		clk.Advance(leaseTerm(p, model.LeaseGate) + time.Second)
		if err := rc.expireLeases(t.Context(), leases(t, st)); !errors.Is(err, errUnitStore) || len(rc.unreported) != 1 {
			t.Fatalf("first pass = %v with %v unreported, want %v and the activity kept", err, rc.unreported, errUnitStore)
		}
		if err := rc.expireLeases(t.Context(), nil); err != nil || calls != 2 || len(rc.unreported) != 0 {
			t.Errorf("second pass = %v, %d calls, unreported %v; want the retry done", err, calls, rc.unreported)
		}
	})
	t.Run("WD-9_an_unwritable_store_keeps_the_lease_in_flight", func(t *testing.T) {
		rc, st, clk := setup(t, nil)
		ls := leases(t, st)
		clk.Advance(leaseTerm(p, model.LeaseGate) + time.Second)
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if err := rc.expireLeases(t.Context(), ls); err == nil || len(rc.inflight) != 1 {
			t.Errorf("expireLeases on a closed store = %v with %v in flight, want an error and the lease kept",
				err, rc.inflight)
		}
	})
}

// see SCENARIOS RP-21, RP-24
func TestReconcilerDropStaleLeases(t *testing.T) {
	p := config.Project{Name: projAlpha}
	t.Run("RP-21_RP-24_the_review_and_merge_results_a_stop_left_are_kept_for_resume", func(t *testing.T) {
		st := openStore(t)
		for _, id := range []model.TaskID{"a1", "b1", "c1"} {
			seedTask(t, st, model.Task{ID: id, Project: projAlpha, Shape: model.ShapePR, State: model.TaskGating})
		}
		for _, r := range []store.LeaseRequest{
			{Project: projAlpha, TaskID: "a1", Kind: model.LeaseReview, Subject: "review", Result: "review-h1.json"},
			{Project: projAlpha, TaskID: "b1", Kind: model.LeaseMerge, Subject: "merge", Result: "hook-7.json"},
			{Project: projAlpha, TaskID: "c1", Kind: model.LeaseGate, Subject: "read"},
		} {
			r.Term = leaseTerm(p, r.Kind)
			if _, err := st.TakeLease(t.Context(), r); err != nil {
				t.Fatal(err)
			}
		}
		rc, _ := newUnitReconciler(t, Deps{Store: st})
		if err := rc.dropStaleLeases(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(rc.cutReviews) != 1 || rc.cutReviews[0].TaskID != "a1" || rc.hookResults["b1"] != "hook-7.json" {
			t.Errorf("cut reviews %v, hook results %v; want a1's review and b1's hook result", rc.cutReviews, rc.hookResults)
		}
		if ls, err := st.Leases(t.Context()); err != nil || len(ls) != 0 {
			t.Errorf("leases after the drop = %v, %v; want none", ls, err)
		}
	})
	t.Run("RP-21_an_unreadable_store_fails_the_start", func(t *testing.T) {
		rc, _ := newUnitReconciler(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if err := rc.dropStaleLeases(t.Context()); err == nil {
			t.Error("dropStaleLeases on a closed store = nil, want an error")
		}
	})
}

// see SCENARIOS WD-16, RP-15
func TestReconcilerRepairs(t *testing.T) {
	t.Run("WD-16_a_repeated_repair_waits_out_its_backoff_then_escalates", func(t *testing.T) {
		clk := clock.NewManual(epoch)
		rc, _ := newUnitReconciler(t, Deps{Clock: clk})
		for i := range ReconcileMaxRepairs {
			if got := rc.stepOf("a1", ReconcileNoGate); got != repairNow {
				t.Fatalf("step before repair %d = %v, want a repair", i+1, got)
			}
			rc.countRepair("a1", ReconcileNoGate)
			if got := rc.stepOf("a1", ReconcileNoGate); got != repairWait {
				t.Fatalf("step right after repair %d = %v, want a wait", i+1, got)
			}
			clk.Advance(ReconcileBackoff[i])
		}
		if got := rc.stepOf("a1", ReconcileNoGate); got != repairEscalate {
			t.Errorf("step after %d repairs = %v, want the escalation", ReconcileMaxRepairs, got)
		}
		if got := rc.stepOf("a1", ReconcileNoTimers); got != repairNow {
			t.Errorf("step of another reason = %v, want a repair", got)
		}
	})
	t.Run("WD-16_only_a_real_event_of_the_task_resets_its_repairs", func(t *testing.T) {
		rc, _ := newUnitReconciler(t, Deps{Clock: clock.NewManual(epoch)})
		rc.countRepair("a1", ReconcileNoGate)
		rc.quiet["a1"] = 5
		for _, ev := range []model.Event{
			{Seq: 9, TaskID: "a1", Type: model.EventReconciled},
			{Seq: 9, TaskID: "a1", Type: model.EventReconcileLoop},
			{Seq: 4, TaskID: "a1", Type: model.EventProgress},
			{Seq: 9, TaskID: "b1", Type: model.EventProgress},
		} {
			rc.resetRepairs(ev)
		}
		if len(rc.repairs["a1"]) != 1 {
			t.Fatalf("repairs = %v, want a1's kept by the pass's own and older events", rc.repairs)
		}
		rc.resetRepairs(model.Event{Seq: 9, TaskID: "a1", Type: model.EventProgress})
		if _, ok := rc.repairs["a1"]; ok {
			t.Errorf("repairs = %v, want a1's reset by its new event", rc.repairs)
		}
	})
	t.Run("RP-15_a_failed_step_pulls_the_next_pass_forward_never_back", func(t *testing.T) {
		rc, _ := newUnitReconciler(t, Deps{})
		rc.reconcileAt = epoch.Add(time.Hour)
		if got := rc.reconcileBy(epoch); !got.Equal(epoch) || !rc.reconcileAt.Equal(epoch) {
			t.Errorf("reconcileBy = %v, pass at %v; want both %v", got, rc.reconcileAt, epoch)
		}
		rc.reconcileBy(epoch.Add(2 * time.Hour))
		if !rc.reconcileAt.Equal(epoch) {
			t.Errorf("pass at %v after a later retry, want it kept at %v", rc.reconcileAt, epoch)
		}
	})
}

// see SCENARIOS WD-25
func TestReconcilerPostMerge(t *testing.T) {
	p := config.Project{Name: projAlpha}
	runs := []model.Run{{ID: RunID("a1", 1), TaskID: "a1", State: model.RunReported,
		Result: &model.Result{Kind: model.ResultDonePR, PR: 7}}}
	t.Run("WD-25_an_unreadable_PR_leaves_the_post_merge_task_alone", func(t *testing.T) {
		st := openStore(t)
		seedTask(t, st, model.Task{ID: "a1", Project: projAlpha, Shape: model.ShapePR, State: model.TaskPostMerge})
		rc, host := newUnitReconciler(t, Deps{Store: st, Gates: unitGates{}, Clock: clock.NewManual(epoch)})
		if err := rc.drivePostMerge(t.Context(), p, model.Task{ID: "a1", State: model.TaskPostMerge}, runs); err != nil {
			t.Fatal(err)
		}
		if host.posted != 1 || rc.prReading["a1"] || len(host.failed) != 0 || len(reconciledEvents(t, st)) != 0 {
			t.Errorf("posted %d, reading %v, failed %v; want the read posted back and nothing repaired",
				host.posted, rc.prReading, host.failed)
		}
		if task, err := st.Task(t.Context(), "a1"); err != nil || task.State != model.TaskPostMerge {
			t.Errorf("task = %+v, %v; want it left in post_merge", task, err)
		}
	})
	t.Run("WD-25_an_unreadable_store_fails_the_step_and_keeps_the_repairs", func(t *testing.T) {
		rc, host := newUnitReconciler(t, Deps{Store: closedStore(t, clock.NewManual(epoch)), Gates: unitGates{},
			Clock: clock.NewManual(epoch)})
		if err := rc.drivePostMerge(t.Context(), p, model.Task{ID: "a1", State: model.TaskPostMerge}, runs); err != nil {
			t.Fatal(err)
		}
		if len(host.failed) != 1 || rc.prReading["a1"] || len(rc.repairs["a1"]) != 0 {
			t.Errorf("failed %v, reading %v, repairs %v; want one failure and nothing counted",
				host.failed, rc.prReading, rc.repairs)
		}
	})
}

// see SCENARIOS RP-50
func TestReconcilerResumeLoop(t *testing.T) {
	t.Run("RP-50_unreadable_loop_states_fail_the_start", func(t *testing.T) {
		rc, _ := newUnitReconciler(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if err := rc.resumeLoop(t.Context(), nil, nil); err == nil {
			t.Error("resumeLoop on a closed store = nil, want an error")
		}
	})
}
