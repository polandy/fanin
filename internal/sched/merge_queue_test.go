package sched

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// errUnitStore and errUnitForge are the failures the component fakes answer with.
var (
	errUnitStore = errors.New("store: disk gone")
	errUnitForge = errors.New("forge: refused")
)

// openStore returns an open store seeded from the migrated template; it closes with the test.
func openStore(t *testing.T) *store.Store {
	t.Helper()
	raw, err := migrated()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fanin.db")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), path, clock.NewManual(epoch), store.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	return st
}

// seedTask creates task in st.
func seedTask(t *testing.T, st *store.Store, task model.Task) {
	t.Helper()
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, task)
	}); err != nil {
		t.Fatal(err)
	}
}

// fakeMergeHost is the part of the scheduler a MergeQueue test calls; any other host call panics on the nil
// embedded interface, so a test fails loudly when the queue reaches further than it should.
type fakeMergeHost struct {
	mergeHost
	gated     string
	leaseErr  error
	preGo     bool
	takeErr   error
	expired   func(context.Context) error
	expiredOf []model.TaskID
	closed    []model.TaskID
	gateRes   gate.Result
	gateErr   error
	held      map[model.TaskID]mergeJob
}

func (f *fakeMergeHost) gatedHead(model.TaskID) string { return f.gated }

func (f *fakeMergeHost) logFor(string, model.TaskID, model.RunID) *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func (f *fakeMergeHost) hasLease(_ context.Context, _ model.TaskID, kind model.LeaseKind) (bool, error) {
	return kind == model.LeasePreGo && f.preGo, f.leaseErr
}

func (f *fakeMergeHost) waiting(model.TaskID, model.LeaseKind) bool { return false }

func (f *fakeMergeHost) heldMerges() map[model.TaskID]mergeJob { return f.held }

func (f *fakeMergeHost) takeLeaseAt(_ context.Context, _ config.Project, _ model.TaskID, _ model.LeaseKind, _, _ string,
	expired func(context.Context) error) (store.Lease, context.Context, error) {
	f.expired = expired
	return store.Lease{}, nil, f.takeErr
}

func (f *fakeMergeHost) mergeExpired(_ context.Context, j mergeJob) error {
	f.expiredOf = append(f.expiredOf, j.run.TaskID)
	return nil
}

func (f *fakeMergeHost) closeGated(_ context.Context, id model.TaskID) error {
	f.closed = append(f.closed, id)
	return nil
}

func (f *fakeMergeHost) freezeOnGo(context.Context, config.Project, model.Task) error { return nil }

func (f *fakeMergeHost) readGate(context.Context, mergeJob) (gate.Result, error) {
	return f.gateRes, f.gateErr
}

func (f *fakeMergeHost) stickyRed(_ context.Context, _ model.TaskID, res gate.Result) (gate.Result, error) {
	return res, nil
}

// unitMerger is a Merger the queue never calls on the paths under test.
type unitMerger struct{}

func (unitMerger) Merge(context.Context, config.Project, int, string) error { return errUnitForge }

// unitBaseCI answers every base read with head and err.
type unitBaseCI struct {
	head forge.BranchHead
	err  error
}

func (b unitBaseCI) BaseChecks(context.Context, config.Project) (forge.BranchHead, error) {
	return b.head, b.err
}

// unitGates is a PRGates the queue only checks for; the host reads the gate.
type unitGates struct{}

func (unitGates) For(context.Context, config.Project, int) (gate.Reader, gate.Target, error) {
	return nil, gate.Target{}, errUnitForge
}

func newUnitQueue(t *testing.T, d Deps) (*MergeQueue, *fakeMergeHost) {
	t.Helper()
	host := &fakeMergeHost{held: map[model.TaskID]mergeJob{}}
	q := newMergeQueue(&d, host)
	return &q, host
}

// see SCENARIOS MG-20, MG-12, MG-34
func TestMergeQueueOwnerGo(t *testing.T) {
	p := config.Project{Name: projAlpha}
	t.Run("MG-20_a_green_verdict_binds_its_head_and_drops_a_go_for_another", func(t *testing.T) {
		q, _ := newUnitQueue(t, Deps{})
		q.goHead["a1"], q.goAgain["a1"] = "h0", true
		q.bindReady("a1", "h1")
		if q.readyHead["a1"] != "h1" || q.goHead["a1"] != "" || q.goAgain["a1"] {
			t.Errorf("after bindReady: ready %q, go %q, again %v; want h1 and the go dropped", q.readyHead["a1"],
				q.goHead["a1"], q.goAgain["a1"])
		}
		q.bindReady("a1", "")
		if _, ok := q.readyHead["a1"]; ok {
			t.Error("bindReady without a head kept the ready head, want it dropped")
		}
	})
	t.Run("MG-12_a_go_binds_the_ready_head_and_closes_the_gated_question", func(t *testing.T) {
		st := openStore(t)
		seedTask(t, st, model.Task{ID: "a1", Project: projAlpha, Title: "x", Shape: model.ShapePR})
		q, host := newUnitQueue(t, Deps{Store: st})
		q.readyHead["a1"] = "h1"
		if err := q.ownerGo(t.Context(), p, "a1", ""); err != nil {
			t.Fatal(err)
		}
		if q.goHead["a1"] != "h1" || len(host.closed) != 1 {
			t.Errorf("go head %q, closed %v; want h1 and the question closed", q.goHead["a1"], host.closed)
		}
	})
	t.Run("MG-34_a_go_for_an_older_head_is_refused_and_binds_nothing", func(t *testing.T) {
		st := openStore(t)
		seedTask(t, st, model.Task{ID: "a1", Project: projAlpha, Title: "x", Shape: model.ShapePR})
		q, host := newUnitQueue(t, Deps{Store: st})
		host.gated = "h2"
		if err := q.ownerGo(t.Context(), p, "a1", "h1"); err != nil {
			t.Fatal(err)
		}
		if q.goHead["a1"] != "" || len(host.closed) != 0 {
			t.Errorf("go head %q, closed %v; want nothing bound and the question open", q.goHead["a1"], host.closed)
		}
	})
	t.Run("MG-12_an_unreadable_store_is_an_error_never_a_go", func(t *testing.T) {
		q, _ := newUnitQueue(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if err := q.ownerGo(t.Context(), p, "a1", ""); err == nil {
			t.Error("ownerGo on a closed store = nil, want an error")
		}
		if q.goHead["a1"] != "" {
			t.Error("ownerGo on a closed store bound a go head, want none")
		}
	})
}

// see SCENARIOS MG-22, WD-9
func TestMergeQueueStartMerge(t *testing.T) {
	p := config.Project{Name: projAlpha}
	t.Run("MG-22_without_a_merger_nothing_merges", func(t *testing.T) {
		q, _ := newUnitQueue(t, Deps{})
		if err := q.startMerge(t.Context(), p, "a1", false); err != nil {
			t.Errorf("startMerge without a Merger = %v, want nil", err)
		}
	})
	t.Run("MG-22_an_unreadable_lease_is_an_error_never_a_merge", func(t *testing.T) {
		q, host := newUnitQueue(t, Deps{Merger: unitMerger{}})
		host.leaseErr = errUnitStore
		if err := q.startMerge(t.Context(), p, "a1", false); !errors.Is(err, errUnitStore) {
			t.Errorf("startMerge = %v, want %v", err, errUnitStore)
		}
	})
	t.Run("MG-22_a_pre_go_check_in_flight_keeps_the_go_standing", func(t *testing.T) {
		q, host := newUnitQueue(t, Deps{Merger: unitMerger{}})
		host.preGo = true
		if err := q.startMerge(t.Context(), p, "a1", false); err != nil {
			t.Fatal(err)
		}
		if !q.goAgain["a1"] {
			t.Error("a go during the pre-go check was dropped, want it standing for the next green")
		}
	})
	t.Run("MG-22_an_unreadable_task_is_an_error_never_a_merge", func(t *testing.T) {
		q, _ := newUnitQueue(t, Deps{Merger: unitMerger{}, Store: closedStore(t, clock.NewManual(epoch))})
		if err := q.startMerge(t.Context(), p, "a1", false); err == nil {
			t.Error("startMerge on a closed store = nil, want an error")
		}
	})
	t.Run("WD-9_a_refused_lease_starts_no_merge_and_an_expired_one_retries_it", func(t *testing.T) {
		q, host := newUnitQueue(t, Deps{Merger: unitMerger{}})
		host.takeErr = errUnitStore
		host.held["a1"] = mergeJob{}
		q.goAgain["a1"], q.mergeErr["a1"], q.goHead["a1"] = true, true, "h1"
		j := mergeJob{p: p, run: model.Run{ID: "r1", TaskID: "a1"}, pr: prNumber}
		if err := q.beginMerge(t.Context(), j); !errors.Is(err, errUnitStore) {
			t.Fatalf("beginMerge = %v, want %v", err, errUnitStore)
		}
		if _, held := host.held["a1"]; held || q.goAgain["a1"] || q.mergeErr["a1"] {
			t.Error("beginMerge kept the held merge, the standing go or the merge error, want them cleared")
		}
		if host.expired == nil {
			t.Fatal("beginMerge took no lease with an expiry")
		}
		if err := host.expired(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(host.expiredOf) != 1 || host.expiredOf[0] != "a1" {
			t.Errorf("expired lease handled for %v, want a1", host.expiredOf)
		}
	})
}

// see SCENARIOS MG-2, MG-12
func TestMergeQueueRegate(t *testing.T) {
	j := mergeJob{p: config.Project{Name: projAlpha}, run: model.Run{ID: "r1", TaskID: "a1"}, pr: prNumber}
	tests := []struct {
		name    string
		gates   PRGates
		res     gate.Result
		err     error
		goHead  string
		head    string
		owner   string
		moved   bool
		pending bool
	}{
		{name: "MG-2_without_gates_the_re_gate_goes_to_the_owner", owner: GateUnreadNote},
		{name: "MG-2_an_unreadable_forge_goes_to_the_owner_never_a_merge", gates: unitGates{}, err: errUnitForge,
			owner: "re-gate unreadable"},
		{name: "MG-2_a_green_re_gate_binds_its_head", gates: unitGates{},
			res: gate.Result{Verdict: gate.Green, Head: "h1"}, head: "h1"},
		{name: "MG-12_a_green_re_gate_on_another_head_than_the_go_moved", gates: unitGates{},
			res: gate.Result{Verdict: gate.Green, Head: "h2"}, goHead: "h1", moved: true},
		{name: "MG-2_a_pending_re_gate_reads_again", gates: unitGates{}, res: gate.Result{Verdict: gate.Pending},
			pending: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q, host := newUnitQueue(t, Deps{Gates: tc.gates})
			host.gateRes, host.gateErr = tc.res, tc.err
			job := j
			job.goHead = tc.goHead
			end, head, stop := q.regate(t.Context(), job)
			if head != tc.head || stop != (tc.head == "") || end.moved != tc.moved || end.pending != tc.pending {
				t.Errorf("regate = %+v, %q, %v; want head %q, moved %v, pending %v", end, head, stop, tc.head, tc.moved,
					tc.pending)
			}
			if !strings.Contains(end.owner, tc.owner) || (tc.owner == "") != (end.owner == "") {
				t.Errorf("owner detail %q, want one with %q", end.owner, tc.owner)
			}
		})
	}
}

// see SCENARIOS MG-8
func TestMergeQueueBaseCI(t *testing.T) {
	j := mergeJob{p: config.Project{Name: projAlpha, Base: baseMain}, run: model.Run{ID: "r1", TaskID: "a1"}, pr: prNumber}
	t.Run("MG-8_an_unreadable_base_goes_to_the_owner_never_a_merge", func(t *testing.T) {
		q, _ := newUnitQueue(t, Deps{BaseCI: unitBaseCI{err: errUnitForge}})
		end, stop, through := q.baseCI(t.Context(), j, "")
		if !stop || through || !strings.Contains(end.owner, "CI of main unreadable") {
			t.Errorf("baseCI = %+v, %v, %v; want the owner asked and the merge stopped", end, stop, through)
		}
	})
	t.Run("MG-8_unreadable_holds_are_an_error_never_a_merge", func(t *testing.T) {
		q, _ := newUnitQueue(t, Deps{BaseCI: unitBaseCI{}, Store: closedStore(t, clock.NewManual(epoch))})
		end, stop, _ := q.baseCI(t.Context(), j, "")
		if !stop || end.err == nil {
			t.Errorf("baseCI on a closed store = %+v, %v; want an error that stops the merge", end, stop)
		}
	})
	t.Run("MG-8_a_green_base_without_a_hold_lets_the_merge_on", func(t *testing.T) {
		q, _ := newUnitQueue(t, Deps{BaseCI: unitBaseCI{}, Store: openStore(t)})
		end, stop, through := q.baseCI(t.Context(), j, "")
		if stop || through || end.owner != "" || end.err != nil {
			t.Errorf("baseCI = %+v, %v, %v; want the merge on", end, stop, through)
		}
	})
	t.Run("MG-8_the_fix_task_s_own_merge_skips_the_base_read", func(t *testing.T) {
		q, _ := newUnitQueue(t, Deps{BaseCI: unitBaseCI{err: errUnitForge}})
		if _, stop, _ := q.baseCI(t.Context(), j, "hold-1"); stop {
			t.Error("baseCI for the fix task's merge stopped it, want the base read skipped")
		}
	})
}
