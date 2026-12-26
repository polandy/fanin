package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// fakeGateHost is the part of the scheduler a GateControl test calls; any other host call panics on the nil
// embedded interface.
type fakeGateHost struct {
	gateHost
	asked    []string
	leaseErr error
	takeErr  error
	expired  func(context.Context) error
	rearmErr error
	rearmed  int
	inflight map[string]leased
	outages  map[model.TaskID]netOutage
	// reportErr fails headReport.
	reportErr error
}

func (f *fakeGateHost) headReport(_ context.Context, _ config.Project, run model.Run) (model.Run, error) {
	return run, f.reportErr
}

func (f *fakeGateHost) logFor(string, model.TaskID, model.RunID) *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func (f *fakeGateHost) gateLeftScope(context.Context, config.Project, model.Run) (bool, error) {
	return false, nil
}

func (f *fakeGateHost) deferForge(context.Context, config.Project, model.Run, string, error) (bool, error) {
	return false, nil
}

func (f *fakeGateHost) askOwnerErr(_ context.Context, _ config.Project, _ model.Run, _ model.StopCause, _ error, detail string) error {
	f.asked = append(f.asked, detail)
	return nil
}

func (f *fakeGateHost) hasLease(context.Context, model.TaskID, model.LeaseKind) (bool, error) {
	return false, f.leaseErr
}

func (f *fakeGateHost) quotaDefersAgent(context.Context, config.Project, model.TaskID) (bool, error) {
	return false, nil
}

func (f *fakeGateHost) rateHeld(context.Context, config.Project, model.Run, string) (bool, error) {
	return false, nil
}

func (f *fakeGateHost) startRateHold(context.Context, config.Project, model.Run, time.Time) error {
	return nil
}

func (f *fakeGateHost) rateHoldEnd(config.Project) time.Time { return time.Time{} }

func (f *fakeGateHost) reviewResultPath(model.Run, string) string { return "" }

func (f *fakeGateHost) takeLeaseAt(_ context.Context, _ config.Project, _ model.TaskID, _ model.LeaseKind, _, _ string,
	expired func(context.Context) error) (store.Lease, context.Context, error) {
	f.expired = expired
	return store.Lease{}, nil, f.takeErr
}

func (f *fakeGateHost) rearm(context.Context, store.Timer, time.Time, func(context.Context, *store.Tx) error) error {
	f.rearmed++
	return f.rearmErr
}

func (f *fakeGateHost) hygieneOutages() map[model.TaskID]netOutage { return f.outages }

func (f *fakeGateHost) inflightLeases() map[string]leased { return f.inflight }

// unitReviewer is a PRReviewer the control only checks for on the paths under test; a call panics.
type unitReviewer struct{ PRReviewer }

func newUnitGate(t *testing.T, d Deps) (*GateControl, *fakeGateHost) {
	t.Helper()
	if d.Clock == nil {
		d.Clock = clock.NewManual(epoch)
	}
	host := &fakeGateHost{inflight: map[string]leased{}, outages: map[model.TaskID]netOutage{}}
	g := newGateControl(&d, host)
	return &g, host
}

// armedOf counts the armed timers of kind in st.
func armedOf(t *testing.T, st *store.Store, kind string) int {
	t.Helper()
	timers, err := st.ArmedTimers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tm := range timers {
		if tm.Kind == kind {
			n++
		}
	}
	return n
}

// see SCENARIOS GH-28, GH-29
func TestGateControlUnreadable(t *testing.T) {
	p := config.Project{Name: projAlpha}
	run := model.Run{ID: "r1", TaskID: "a1"}
	transient := fmt.Errorf("read: %w", forge.ErrNetwork)
	reads := []struct {
		name  string
		kind  string
		read  func(g *GateControl, err error) error
		count func(g *GateControl) map[model.TaskID]int
	}{
		{"GH-28_head", TimerHeadRetry, func(g *GateControl, err error) error {
			return g.headUnreadable(t.Context(), p, run, "#7", err)
		}, func(g *GateControl) map[model.TaskID]int { return g.headReads }},
		{"GH-29_changed_files", gate.TimerRetry, func(g *GateControl, err error) error {
			return g.filesUnreadable(t.Context(), p, run, "#7", err)
		}, func(g *GateControl) map[model.TaskID]int { return g.filesReads }},
	}
	for _, r := range reads {
		t.Run(r.name+"_a_transient_error_reads_again_until_the_last_read_asks_the_owner", func(t *testing.T) {
			st := openStore(t)
			g, host := newUnitGate(t, Deps{Store: st})
			for i := 1; i < gate.MaxReadErrors; i++ {
				if err := r.read(g, transient); err != nil {
					t.Fatal(err)
				}
			}
			if n := armedOf(t, st, r.kind); n != gate.MaxReadErrors-1 || len(host.asked) != 0 {
				t.Fatalf("retries armed %d, asked %v; want %d retries and no question", n, host.asked, gate.MaxReadErrors-1)
			}
			if err := r.read(g, transient); err != nil {
				t.Fatal(err)
			}
			if len(host.asked) != 1 || r.count(g)["a1"] != 0 {
				t.Errorf("asked %v, reads %d; want the owner asked once and the count dropped", host.asked, r.count(g)["a1"])
			}
		})
		t.Run(r.name+"_a_permanent_error_asks_the_owner_at_once", func(t *testing.T) {
			g, host := newUnitGate(t, Deps{})
			if err := r.read(g, errUnitForge); err != nil {
				t.Fatal(err)
			}
			if len(host.asked) != 1 {
				t.Errorf("asked %v, want one question", host.asked)
			}
		})
		t.Run(r.name+"_an_unreadable_store_is_an_error_never_a_retry", func(t *testing.T) {
			g, host := newUnitGate(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
			if err := r.read(g, transient); err == nil || len(host.asked) != 0 {
				t.Errorf("read on a closed store = %v, asked %v; want an error and no question", err, host.asked)
			}
		})
	}
}

// see SCENARIOS GH-28
func TestGateControlHeadRetry(t *testing.T) {
	p := config.Project{Name: projAlpha}
	timer := store.Timer{ID: "t1", Project: projAlpha, TaskID: "a1", Kind: TimerHeadRetry}
	t.Run("GH-28_a_task_that_moved_on_only_loses_the_timer", func(t *testing.T) {
		g, host := newUnitGate(t, Deps{})
		g.headReads["a1"], host.outages["a1"] = 2, netOutage{}
		err := g.fireHeadRetry(t.Context(), p, timer, model.Task{ID: "a1", State: model.TaskGating}, nil)
		if err != nil || host.rearmed != 1 {
			t.Fatalf("fireHeadRetry = %v with %d rearms, want nil and the timer dropped", err, host.rearmed)
		}
		if _, ok := g.headReads["a1"]; ok {
			t.Error("the read count of a task that moved on is kept, want it dropped")
		}
		if _, ok := host.outages["a1"]; ok {
			t.Error("the hygiene outage of a task that moved on is kept, want it dropped")
		}
	})
	t.Run("GH-28_an_unwritable_timer_is_an_error", func(t *testing.T) {
		g, host := newUnitGate(t, Deps{})
		host.rearmErr = errUnitStore
		err := g.fireHeadRetry(t.Context(), p, timer, model.Task{ID: "a1", State: model.TaskRunning}, nil)
		if !errors.Is(err, errUnitStore) {
			t.Errorf("fireHeadRetry = %v, want %v", err, errUnitStore)
		}
	})
}

// see SCENARIOS WD-9, GH-47
func TestGateControlReview(t *testing.T) {
	p := config.Project{Name: projAlpha}
	run := model.Run{ID: "r1", TaskID: "a1"}
	t.Run("WD-9_an_unreadable_lease_is_an_error_never_a_review", func(t *testing.T) {
		g, host := newUnitGate(t, Deps{Reviewer: unitReviewer{}})
		host.leaseErr = errUnitStore
		if err := g.review(t.Context(), p, run, prNumber, "h1"); !errors.Is(err, errUnitStore) {
			t.Errorf("review = %v, want %v", err, errUnitStore)
		}
	})
	t.Run("GH-47_a_cancelled_review_still_out_starts_none", func(t *testing.T) {
		g, _ := newUnitGate(t, Deps{Reviewer: unitReviewer{}})
		g.reviewDrain["a1"] = "tok"
		if err := g.review(t.Context(), p, run, prNumber, "h1"); err != nil {
			t.Errorf("review while its cancelled one drains = %v, want nil", err)
		}
	})
	t.Run("OC-80_a_new_head_cancels_only_the_task_s_review_of_an_older_head", func(t *testing.T) {
		g, host := newUnitGate(t, Deps{Reviewer: unitReviewer{}, Store: openStore(t)})
		const oldHead = "old_head"
		var cancelled []string
		for token, l := range map[string]store.Lease{
			oldHead:      {TaskID: "a1", Kind: model.LeaseReview, Subject: "h1"},
			"new_head":   {TaskID: "a1", Kind: model.LeaseReview, Subject: "h2"},
			"arbiter":    {TaskID: "a1", Kind: model.LeaseReview, Subject: arbiterSubject},
			"gate_turn":  {TaskID: "a1", Kind: model.LeaseGate, Subject: "h1"},
			"other_task": {TaskID: "b1", Kind: model.LeaseReview, Subject: "h1"},
		} {
			host.inflight[token] = leased{lease: l, cancel: func() { cancelled = append(cancelled, token) }}
		}
		parallelReviews := config.Project{Name: projAlpha, Gate: config.Gate{ReviewParallel: true}}
		if err := g.endReviews(t.Context(), parallelReviews, "a1", "h2"); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]string{oldHead}, cancelled); diff != "" {
			t.Errorf("cancelled leases (-want +got):\n%s", diff)
		}
		if _, ok := host.inflight[oldHead]; ok || len(host.inflight) != 4 || g.reviewDrain["a1"] != oldHead {
			t.Errorf("in flight %v, drain %q; want only the old head's review dropped and drained",
				host.inflight, g.reviewDrain["a1"])
		}
	})
	t.Run("WD-9_an_unwritable_re_gate_is_an_error_never_a_review", func(t *testing.T) {
		g, host := newUnitGate(t, Deps{Reviewer: unitReviewer{}, Store: closedStore(t, clock.NewManual(epoch))})
		if err := g.review(t.Context(), p, run, prNumber, "h1"); err == nil || host.expired != nil {
			t.Errorf("review on a closed store = %v, want an error before any lease", err)
		}
	})
	t.Run("WD-9_an_expired_review_lease_of_an_ended_task_counts_nothing", func(t *testing.T) {
		st := openStore(t)
		seedTask(t, st, model.Task{ID: "a1", Project: projAlpha, Title: "x", Shape: model.ShapePR, State: model.TaskDone})
		g, host := newUnitGate(t, Deps{Reviewer: unitReviewer{}, Store: st})
		host.takeErr = errUnitStore
		g.fresh.hold["a1"] = true
		if err := g.review(t.Context(), p, run, prNumber, "h1"); !errors.Is(err, errUnitStore) {
			t.Fatalf("review = %v, want the refused lease %v", err, errUnitStore)
		}
		if err := host.expired(t.Context()); err != nil {
			t.Fatal(err)
		}
		if g.fresh.hold["a1"] || g.reviewFails["a1"].n != 0 {
			t.Errorf("expired lease of an ended task: hold %v, fails %d; want the hold dropped and no failure",
				g.fresh.hold["a1"], g.reviewFails["a1"].n)
		}
	})
	t.Run("WD-9_an_expired_review_lease_with_an_unreadable_task_is_an_error", func(t *testing.T) {
		st := openStore(t)
		g, host := newUnitGate(t, Deps{Reviewer: unitReviewer{}, Store: st})
		host.takeErr = errUnitStore
		if err := g.review(t.Context(), p, run, prNumber, "h1"); !errors.Is(err, errUnitStore) {
			t.Fatalf("review = %v, want the refused lease %v", err, errUnitStore)
		}
		if err := host.expired(t.Context()); err == nil {
			t.Error("expired lease of a task the store cannot read = nil, want an error")
		}
	})
}

// see SCENARIOS OC-50
func TestGateControlArbiter(t *testing.T) {
	g, host := newUnitGate(t, Deps{})
	if g.arbiterRules("a1") {
		t.Fatal("arbiterRules without a lease = true, want false")
	}
	host.inflight["tok"] = leased{lease: store.Lease{TaskID: "a1", Kind: model.LeaseReview, Subject: arbiterSubject}}
	t.Run("OC-50_an_arbiter_lease_in_flight_rules", func(t *testing.T) {
		if !g.arbiterRules("a1") || g.arbiterRules("b1") {
			t.Error("arbiterRules wants true for a1 only")
		}
	})
}

// see SCENARIOS GH-23
func TestGateControlReadGate(t *testing.T) {
	t.Run("GH-23_an_unreadable_forge_is_an_error_never_a_verdict", func(t *testing.T) {
		g, _ := newUnitGate(t, Deps{Gates: unitGates{}})
		_, _, err := g.readGate(t.Context(), mergeJob{p: config.Project{Name: projAlpha}, pr: prNumber})
		if !errors.Is(err, errUnitForge) {
			t.Errorf("readGate = %v, want %v", err, errUnitForge)
		}
	})
}
