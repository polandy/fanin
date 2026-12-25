package sched

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// errUnitStore and errUnitForge are the failures the component fakes answer with.
var (
	errUnitStore = fmt.Errorf("store: disk gone: %w", sql.ErrConnDone)
	errUnitForge = errors.New("forge: refused")
)

// openStore returns a migrated store in a fresh temp dir; it closes with the test.
func openStore(t *testing.T) *store.Store {
	t.Helper()
	return storetest.Open(t, clock.NewManual(epoch))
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
	// st commits transition; txErr fails it.
	st    *store.Store
	txErr error
}

func (f *fakeMergeHost) busyTurns() map[model.TaskID]turnState { return nil }

func (f *fakeMergeHost) gateStates() map[model.TaskID]gate.State { return nil }

func (f *fakeMergeHost) catchingUpOn(model.TaskID) bool { return false }

func (f *fakeMergeHost) transition(ctx context.Context, fn func(ctx context.Context, tx *store.Tx) error) error {
	if f.txErr != nil {
		return f.txErr
	}
	return f.st.Transition(ctx, fn)
}

func (f *fakeMergeHost) project(string) (config.Project, bool) { return config.Project{}, false }

func (f *fakeMergeHost) gatedHead(model.TaskID) string { return f.gated }

func (f *fakeMergeHost) checkedHead(context.Context, model.Run) (string, error) { return "", nil }

func (f *fakeMergeHost) reviewedHead(model.TaskID) string { return "" }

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

func (f *fakeMergeHost) readGate(context.Context, mergeJob) (gate.Result, string, error) {
	return f.gateRes, f.gateRes.Head, f.gateErr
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
	t.Run("MG-50_an_asked_head_gets_ready_only_with_the_go", func(t *testing.T) {
		st := openStore(t)
		seedTask(t, st, model.Task{ID: "a1", Project: projAlpha, Title: "x", Shape: model.ShapePR})
		q, _ := newUnitQueue(t, Deps{Store: st})
		q.bindReady("a1", "h0")
		q.bindAsked("a1", "h1")
		if q.readyHead["a1"] != "" || q.askedHead["a1"] != "h1" || !q.hasVerdictHead("a1") {
			t.Errorf("after bindAsked: ready %q, asked %q; want only h1 asked", q.readyHead["a1"], q.askedHead["a1"])
		}
		if err := q.ownerGo(t.Context(), p, "a1", ""); err != nil {
			t.Fatal(err)
		}
		if q.readyHead["a1"] != "h1" || q.goHead["a1"] != "h1" || q.askedHead["a1"] != "" {
			t.Errorf("after the go: ready %q, go %q, asked %q; want h1 ready on the go", q.readyHead["a1"],
				q.goHead["a1"], q.askedHead["a1"])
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
		st := openStore(t)
		seedTask(t, st, model.Task{ID: "a1", Project: projAlpha, Title: "x", Shape: model.ShapePR})
		q, host := newUnitQueue(t, Deps{Merger: unitMerger{}, Store: st})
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
		ready   string
		head    string
		owner   string
		moved   bool
		pending bool
		anew    bool
	}{
		{name: "MG-2_without_gates_the_re_gate_goes_to_the_owner", owner: GateUnreadNote},
		{name: "MG-2_an_unreadable_forge_goes_to_the_owner_never_a_merge", gates: unitGates{}, err: errUnitForge,
			owner: "re-gate unreadable"},
		{name: "MG-2_a_green_re_gate_binds_its_head", gates: unitGates{},
			res: gate.Result{Verdict: gate.Green, Head: "h1"}, ready: "h1", head: "h1"},
		{name: "MG-50_a_green_re_gate_on_another_head_than_the_verdict_decides_anew", gates: unitGates{},
			res: gate.Result{Verdict: gate.Green, Head: "h2"}, ready: "h1", anew: true},
		{name: "MG-50_a_green_re_gate_without_a_known_verdict_head_decides_anew", gates: unitGates{},
			res: gate.Result{Verdict: gate.Green, Head: "h1"}, anew: true},
		{name: "MG-12_a_green_re_gate_on_another_head_than_the_go_moved", gates: unitGates{},
			res: gate.Result{Verdict: gate.Green, Head: "h2"}, goHead: "h1", moved: true},
		{name: "MG-50_a_pending_re_gate_on_another_head_decides_anew", gates: unitGates{},
			res: gate.Result{Verdict: gate.Pending, Head: "h2"}, ready: "h1", anew: true},
		{name: "MG-50_a_red_re_gate_on_another_head_decides_anew", gates: unitGates{},
			res: gate.Result{Verdict: gate.Red, Head: "h2"}, ready: "h1", anew: true},
		{name: "MG-12_a_pending_re_gate_on_another_head_than_the_go_moved", gates: unitGates{},
			res: gate.Result{Verdict: gate.Pending, Head: "h2"}, goHead: "h1", ready: "h1", moved: true},
		{name: "MG-2_a_pending_re_gate_reads_again", gates: unitGates{}, res: gate.Result{Verdict: gate.Pending},
			pending: true},
		{name: "GH-107_a_limited_re_gate_is_pending_never_a_question", gates: unitGates{}, err: limited(resetIn),
			pending: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q, host := newUnitQueue(t, Deps{Gates: tc.gates})
			host.gateRes, host.gateErr = tc.res, tc.err
			job := j
			job.goHead, job.approvedHead = tc.goHead, tc.ready
			end, head, stop := q.regate(t.Context(), job)
			if head != tc.head || stop != (tc.head == "") || end.moved != tc.moved || end.pending != tc.pending ||
				end.outdated != tc.anew {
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

// lineBase is a forge for several PRs: each merge moves the base on by one commit, so every other head is behind, and a
// branch update gives the PR a new head with that base whose CI is pending until ci ends it.
type lineBase struct {
	mu  sync.Mutex
	r   *mergeRig
	pre int
	// has is how many base commits each head contains.
	has     map[string]int
	updates []string
	refuse  map[int]error
}

func (b *lineBase) baseLen() int {
	n := b.pre
	for _, l := range b.r.log.all() {
		if strings.HasPrefix(l, "merge #") {
			n++
		}
	}
	return n
}

func (b *lineBase) Behind(_ context.Context, _ config.Project, _ int, head string) (int, error) {
	offLoop("BaseSync.Behind")
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.baseLen() - b.has[head], nil
}

func (b *lineBase) UpdateBranch(_ context.Context, _ config.Project, pr int, head string) (string, error) {
	offLoop("BaseSync.UpdateBranch")
	b.mu.Lock()
	defer b.mu.Unlock()
	b.updates = append(b.updates, fmt.Sprintf("#%d@%s", pr, head))
	if err := b.refuse[pr]; err != nil {
		return "", err
	}
	next := head + "+"
	b.has[next] = b.baseLen()
	b.r.f.answerFor(linePR(pr, next, forge.CheckPending))
	return next, nil
}

// grow adds a commit nobody's PR holds to the base.
func (b *lineBase) grow() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pre++
}

func (b *lineBase) updated() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.updates)
}

func linePR(pr int, head string, ci forge.CheckState) forge.PR {
	p := headed(greenPR(), head)
	p.Number, p.HeadBranch = pr, fmt.Sprintf("feat/%d", pr)
	p.Checks[0].State = ci
	return p
}

// lineRig starts tasks a1, a2, ... with PRs #42, #43, ... whose heads are pre base commits behind.
func lineRig(t *testing.T, n, pre int, edit ...func(*config.Project)) (*mergeRig, *lineBase, []model.Run) {
	t.Helper()
	return ownedLineRig(t, n, pre, func(*mergeRig) {}, edit...)
}

// ownedLineRig is lineRig with wire run on the rig before its start.
func ownedLineRig(t *testing.T, n, pre int, wire func(*mergeRig), edit ...func(*config.Project)) (*mergeRig, *lineBase,
	[]model.Run) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	cfg.Projects[0].Gate.GitHub.MaxWaits = 10
	for _, e := range edit {
		e(&cfg.Projects[0])
	}
	r := prRig(t, cfg)
	b := &lineBase{r: r, pre: pre, has: map[string]int{}, refuse: map[int]error{}}
	r.baseSync, r.branches = b, &pureBranches{}
	for i := range n {
		r.f.answerFor(linePR(prNumber+i, fmt.Sprintf("h%d", prNumber+i), forge.CheckSuccess))
	}
	t.Cleanup(func() {
		for i, head := range r.m.boundHeads() {
			if want := b.pre + i; b.has[head] != want {
				t.Errorf("MG-29: merge %d bound head %s, which lacks %d base commits", i+1, head, want-b.has[head])
			}
		}
	})
	wire(r)
	r.start()
	runs := make([]model.Run, n)
	for i := range runs {
		runs[i] = r.startPR(model.TaskID(fmt.Sprintf("a%d", i+1)), "")
	}
	return r, b, runs
}

// green reports the PRs of runs in order, each once the one before has its verdict and the loop rests.
func (r *mergeRig) green(runs ...model.Run) {
	r.t.Helper()
	for _, run := range runs {
		before := len(r.events(run.TaskID, model.EventGateVerdict))
		pr := prNumber + int(run.TaskID[1]-'1')
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: pr})
		r.until(func() bool { return len(r.events(run.TaskID, model.EventGateVerdict)) > before })
		r.noBackground()
	}
}

// ci ends the CI of the present head of pr with state and lets the gate of id read it.
func (r *mergeRig) ci(id model.TaskID, pr int, state forge.CheckState) {
	r.t.Helper()
	// A read still in flight would take the new answer and leave no gate timer to wait for.
	r.noBackground()
	r.f.mu.Lock()
	p := r.f.byNum[pr]
	r.f.mu.Unlock()
	r.f.answerFor(linePR(pr, p.HeadSHA, state))
	r.gateReads(id)
}

// gateReads moves the clock to the next gate timer of id and lets the loop rest.
func (r *mergeRig) gateReads(id model.TaskID) {
	r.t.Helper()
	r.noBackground()
	var due time.Time
	for kind, at := range r.timers(id) {
		if gateTimer(kind) {
			due = earliest(due, at)
		}
	}
	if due.IsZero() {
		r.t.Fatalf("%s has no gate timer; timers %v, detail %q", id, r.timers(id), r.lastDetail(id))
	}
	r.advance(max(0, due.Sub(r.clk.Now())))
	r.noBackground()
}

func (r *mergeRig) wantUpdates(b *lineBase, want ...string) {
	r.t.Helper()
	r.noBackground()
	if diff := cmp.Diff(want, b.updated()); diff != "" {
		r.t.Fatalf("branch updates (-want +got):\n%s", diff)
	}
}

func (r *mergeRig) wantMerges(want ...string) {
	r.t.Helper()
	var got []string
	for _, l := range r.log.all() {
		if strings.HasPrefix(l, "merge #") {
			got = append(got, l)
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		r.t.Errorf("merges (-want +got):\n%s", diff)
	}
}

func (r *mergeRig) discarded() int {
	return len(r.events("a1", model.EventGreenDiscarded)) + len(r.events("a2", model.EventGreenDiscarded)) +
		len(r.events("a3", model.EventGreenDiscarded))
}

const (
	merged44 = "merge #44"
	head43   = "h43"
	lineHold = "hold of the line test"
)

// see SCENARIOS MG-44, MG-45, MG-29, MG-49
func TestMergeLineOrder(t *testing.T) {
	parallel(t)
	t.Run("MG-44_only_the_first_green_PR_catches_up_and_each_PR_catches_up_once", func(t *testing.T) {
		r, b, runs := lineRig(t, 3, 1)
		r.green(runs...)
		r.wantUpdates(b, "#42@h42")
		r.wantMerges()
		r.ci("a1", 42, forge.CheckSuccess)
		r.until(r.taskIn("a1", model.TaskDone))
		r.wantUpdates(b, "#42@h42", "#43@h43")
		r.ci("a2", 43, forge.CheckSuccess)
		r.until(r.taskIn("a2", model.TaskDone))
		r.wantUpdates(b, "#42@h42", "#43@h43", "#44@h44")
		r.ci("a3", 44, forge.CheckSuccess)
		r.until(r.taskIn("a3", model.TaskDone))
		r.wantMerges(merged42, merged43, merged44)
		if n := r.discarded(); n != 0 {
			t.Errorf("discarded green results = %d, want 0", n)
		}
		if turns, err := r.st.MergeTurns(t.Context()); err != nil || len(turns) != 0 {
			t.Errorf("merge line at the end = %+v, %v; want it empty", turns, err)
		}
	})
	t.Run("MG-45_an_up_to_date_PR_does_not_overtake_the_catch-up_of_the_first", func(t *testing.T) {
		r, b, runs := lineRig(t, 2, 1)
		b.mu.Lock()
		b.has[head43] = 1
		b.mu.Unlock()
		r.green(runs...)
		r.wantUpdates(b, "#42@h42")
		r.gateReads("a1")
		r.wantMerges()
		r.ci("a1", 42, forge.CheckSuccess)
		r.wantUpdates(b, "#42@h42", "#43@h43")
		r.ci("a2", 43, forge.CheckSuccess)
		r.until(r.taskIn("a2", model.TaskDone))
		r.wantMerges(merged42, merged43)
	})
	t.Run("MG-44_a_restart_keeps_the_turn_and_the_order", func(t *testing.T) {
		r, b, runs := lineRig(t, 3, 1)
		r.green(runs[1], runs[0], runs[2])
		r.wantUpdates(b, "#43@h43")
		r.restart()
		r.wantUpdates(b, "#43@h43")
		r.ci("a2", 43, forge.CheckSuccess)
		r.wantUpdates(b, "#43@h43", "#42@h42")
		r.ci("a1", 42, forge.CheckSuccess)
		r.wantUpdates(b, "#43@h43", "#42@h42", "#44@h44")
		r.ci("a3", 44, forge.CheckSuccess)
		r.until(r.taskIn("a3", model.TaskDone))
		r.wantMerges(merged43, merged42, merged44)
	})
}

// see SCENARIOS MG-46
func TestMergeTurnFreed(t *testing.T) {
	parallel(t)
	t.Run("MG-46_a_red_catch-up_leaves_the_line_and_the_next_takes_the_turn", func(t *testing.T) {
		r, b, runs := lineRig(t, 3, 1)
		r.green(runs...)
		r.ci("a1", 42, forge.CheckFailure)
		r.until(r.taskIn("a1", model.TaskRunning))
		r.wantUpdates(b, "#42@h42", "#43@h43")
		r.f.answerFor(linePR(42, "fix", forge.CheckSuccess))
		r.green(runs[0])
		r.ci("a2", 43, forge.CheckSuccess)
		r.wantUpdates(b, "#42@h42", "#43@h43", "#44@h44")
		r.ci("a3", 44, forge.CheckSuccess)
		r.wantUpdates(b, "#42@h42", "#43@h43", "#44@h44", "#42@fix")
		r.wantMerges(merged43, merged44)
	})
	t.Run("MG-46_a_conflicting_catch-up_passes_the_turn_on", func(t *testing.T) {
		r, b, runs := lineRig(t, 2, 1)
		b.mu.Lock()
		b.refuse[42] = fmt.Errorf("%w: merge conflict", forge.ErrNotMergeable)
		b.mu.Unlock()
		r.green(runs...)
		r.wantUpdates(b, "#42@h42", "#43@h43")
		if got := r.task("a1").State; got == model.TaskGating {
			t.Errorf("a1 = %s, want it out of the gate", got)
		}
		r.ci("a2", 43, forge.CheckSuccess)
		r.wantMerges(merged43)
	})
	t.Run("MG-46_a_PR_closed_while_first_passes_the_turn_on", func(t *testing.T) {
		r, b, runs := lineRig(t, 2, 1)
		r.green(runs...)
		r.wantUpdates(b, "#42@h42")
		closed := linePR(42, "h42+", forge.CheckPending)
		closed.State = forge.StateClosed
		r.f.answerFor(closed)
		r.gateReads("a1")
		r.wantUpdates(b, "#42@h42", "#43@h43")
	})
	t.Run("MG-46_a_hold_on_the_first_alone_passes_the_turn_on_at_once", func(t *testing.T) {
		r, b, runs := lineRig(t, 2, 1)
		r.green(runs...)
		r.wantUpdates(b, "#42@h42")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldRelease, PR: 43, Reason: lineHold})
			return err
		})
		r.quiet()
		r.wantUpdates(b, "#42@h42", "#43@h43")
	})
	t.Run("MG-46_a_hold_on_the_first_two_gives_the_third_the_turn_at_once", func(t *testing.T) {
		r, b, runs := lineRig(t, 3, 1)
		r.green(runs...)
		r.wantUpdates(b, "#42@h42")
		var hold string
		r.tx(func(ctx context.Context, tx *store.Tx) (err error) {
			hold, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldRelease, PR: 44, Reason: lineHold})
			return err
		})
		r.quiet()
		r.wantUpdates(b, "#42@h42", "#44@h44")
		if got := r.events("a2", model.EventMergeHeld); len(got) != 0 {
			t.Errorf("merge_held of a2 = %q, want none: its merge must not start before a3 gets the turn", got)
		}
		r.lift(hold)
		r.wantUpdates(b, "#42@h42", "#44@h44")
		r.ci("a3", 44, forge.CheckSuccess)
		r.until(r.taskIn("a3", model.TaskDone))
		r.wantUpdates(b, "#42@h42", "#44@h44", "#43@h43")
		r.wantMerges(merged44)
	})
	t.Run("MG-46_a_hold_on_every_PR_keeps_the_turn_and_the_lift_starts_the_line_in_order", func(t *testing.T) {
		r, b, runs := lineRig(t, 3, 0)
		var hold string
		r.tx(func(ctx context.Context, tx *store.Tx) (err error) {
			hold, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: lineHold})
			return err
		})
		r.green(runs[2], runs[0], runs[1])
		for _, id := range []model.TaskID{"a1", "a2", "a3"} {
			if got := r.events(id, model.EventMergeHeld); len(got) != 1 {
				t.Errorf("merge_held of %s = %q, want one", id, got)
			}
		}
		r.wantMerges()
		r.lift(hold)
		r.until(r.taskIn("a3", model.TaskDone))
		r.wantUpdates(b, "#42@h42")
		r.wantMerges(merged44)
	})
	t.Run("MG-46_a_hold_on_every_PR_during_the_catch-up_keeps_the_turn", func(t *testing.T) {
		r, b, runs := lineRig(t, 2, 1)
		r.green(runs...)
		r.wantUpdates(b, "#42@h42")
		var hold string
		r.tx(func(ctx context.Context, tx *store.Tx) (err error) {
			hold, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: lineHold})
			return err
		})
		r.quiet()
		r.wantUpdates(b, "#42@h42")
		r.ci("a1", 42, forge.CheckSuccess)
		r.wantMerges()
		r.lift(hold)
		r.until(r.taskIn("a1", model.TaskDone))
		r.wantUpdates(b, "#42@h42", "#43@h43")
		r.wantMerges(merged42)
		if n := r.discarded(); n != 0 {
			t.Errorf("discarded green results = %d, want 0", n)
		}
	})
	t.Run("MG-46_a_PR_that_waits_for_the_go_does_not_keep_the_turn", func(t *testing.T) {
		r, b, runs := lineRig(t, 2, 0, func(p *config.Project) { p.Merge.Policy = config.MergePolicyGo })
		r.green(runs...)
		b.grow()
		r.goMerge("a1")
		r.quiet()
		r.wantUpdates(b, "#42@h42")
		r.goMerge("a2")
		r.quiet()
		r.wantUpdates(b, "#42@h42")
		// Nothing proves the catch-up pure, so the go ends and a1 asks again.
		r.ci("a1", 42, forge.CheckSuccess)
		r.wantUpdates(b, "#42@h42", "#43@h43")
		if got := len(r.events("a1", model.EventGoEnded)); got != 1 {
			t.Errorf("go_ended of a1 = %d, want 1", got)
		}
		r.wantMerges()
	})
}

// see SCENARIOS MG-43, MG-45
func TestMergeTurnCarriedGo(t *testing.T) {
	parallel(t)
	t.Run("MG-45_a_go_carried_over_the_catch-up_keeps_the_turn", func(t *testing.T) {
		r, b, runs := lineRig(t, 2, 0, func(p *config.Project) { p.Merge.Policy = config.MergePolicyGo })
		r.branches.(*pureBranches).parents = map[string]string{"h42+": "h42", "h43+": head43}
		r.green(runs...)
		b.grow()
		r.goMerge("a1")
		r.goMerge("a2")
		r.quiet()
		r.wantUpdates(b, "#42@h42")
		r.ci("a1", 42, forge.CheckSuccess)
		r.until(r.taskIn("a1", model.TaskDone))
		r.wantUpdates(b, "#42@h42", "#43@h43")
		r.wantMerges(merged42)
		r.ci("a2", 43, forge.CheckSuccess)
		r.until(r.taskIn("a2", model.TaskDone))
		r.wantMerges(merged42, merged43)
		if got := len(r.events("a1", model.EventGoCarried)) + len(r.events("a2", model.EventGoCarried)); got != 2 {
			t.Errorf("go_carried = %d, want one for each PR", got)
		}
		if got := r.discarded(); got != 0 {
			t.Errorf("green_discarded = %d, want 0", got)
		}
	})
}

// see SCENARIOS MG-47, MG-49
func TestMergeTurnLimit(t *testing.T) {
	r, b, runs := lineRig(t, 2, 1)
	r.green(runs...)
	r.wantUpdates(b, "#42@h42")
	r.advance(MergeTurnLimit - time.Minute)
	r.wantUpdates(b, "#42@h42")
	r.advance(time.Minute)
	r.wantUpdates(b, "#42@h42", "#43@h43")
	r.ci("a1", 42, forge.CheckSuccess)
	r.wantMerges()
	r.ci("a2", 43, forge.CheckSuccess)
	r.until(r.taskIn("a2", model.TaskDone))
	r.wantUpdates(b, "#42@h42", "#43@h43", "#42@h42+")
	if n := r.discarded(); n != 1 {
		t.Errorf("discarded green results = %d, want 1: the catch-up of #42 was for nothing", n)
	}
	r.ci("a1", 42, forge.CheckSuccess)
	r.until(r.taskIn("a1", model.TaskDone))
	r.wantMerges(merged43, merged42)
}

// see SCENARIOS MG-47: a PR alone in line keeps the turn past the limit.
func TestMergeTurnLimitAlone(t *testing.T) {
	r, b, runs := lineRig(t, 1, 1)
	r.green(runs...)
	r.advance(2 * MergeTurnLimit)
	r.ci("a1", 42, forge.CheckSuccess)
	r.until(r.taskIn("a1", model.TaskDone))
	r.wantUpdates(b, "#42@h42")
	r.wantMerges(merged42)
}

// see SCENARIOS MG-44, MG-46: an unreadable merge line starts nothing.
func TestMergeLineUnreadable(t *testing.T) {
	p := config.Project{Name: projAlpha}
	j := mergeJob{p: p, run: model.Run{ID: "r1", TaskID: "a1"}, pr: prNumber}
	steps := map[string]func(*MergeQueue) error{
		"MG-44_a_merge_enters_no_unreadable_line": func(q *MergeQueue) error {
			mine, err := q.takeTurn(t.Context(), j)
			if mine {
				t.Error("takeTurn on a closed store gave the turn")
			}
			return err
		},
		"MG-44_the_line_does_not_advance": func(q *MergeQueue) error { return q.advanceTurns(t.Context()) },
		"MG-50_a_merge_is_not_approved": func(q *MergeQueue) error {
			_, err := q.approval(t.Context(), j)
			return err
		},
		"MG-50_a_merge_is_not_bound": func(q *MergeQueue) error {
			job := j
			return q.bindApproval(t.Context(), &job)
		},
		"MG-50_a_go_is_not_compared": func(q *MergeQueue) error {
			_, err := q.approvedOther(t.Context(), "a1", "h1")
			return err
		},
		"MG-46_a_lift_starts_no_held_merge": func(q *MergeQueue) error { return q.retryHeld(t.Context(), projAlpha) },
	}
	for name, step := range steps {
		t.Run(name, func(t *testing.T) {
			q, host := newUnitQueue(t, Deps{Merger: unitMerger{}, Store: closedStore(t, clock.NewManual(epoch))})
			host.held["a1"] = j
			if err := step(q); err == nil {
				t.Error("error = nil on a closed store, want one")
			}
			if _, held := host.held["a1"]; !held {
				t.Error("the held merge is gone, want it kept for the retry")
			}
		})
	}
}

// see SCENARIOS MG-46: a drain neither reads nor advances the line; the step without it reads the closed store and fails.
func TestMergeLineDrain(t *testing.T) {
	sw := drain.New()
	q, host := newUnitQueue(t, Deps{Merger: unitMerger{}, Store: closedStore(t, clock.NewManual(epoch)), Drain: sw})
	host.held["a1"] = mergeJob{p: config.Project{Name: projAlpha}, run: model.Run{ID: "r1", TaskID: "a1"}, pr: prNumber}
	if err := q.advanceTurns(t.Context()); err == nil {
		t.Fatal("advanceTurns before the drain = nil on a closed store, want an error")
	}
	sw.Start()
	q.turnWake = epoch
	if err := q.advanceTurns(t.Context()); err != nil || !q.turnWake.IsZero() {
		t.Errorf("advanceTurns in a drain = %v, wake %v; want nil and no wake", err, q.turnWake)
	}
}

// failLineRead makes the store fail the at-th read of the merge lines after arm; the rig restarts to take the hook.
func (r *mergeRig) failLineRead(at int64) (arm func(), fired func() bool) {
	r.t.Helper()
	var left atomic.Int64
	r.storeOpts = append(r.storeOpts, store.WithReadHook(func(query string) error {
		if strings.Contains(query, "FROM merge_turns ORDER BY") && left.Add(-1) == 0 {
			return errStoreFault
		}
		return nil
	}))
	r.restart()
	return func() { left.Store(at) }, func() bool { return left.Load() <= 0 }
}

// see SCENARIOS MG-46: a merge that fails around taking the turn starts again without a restart or a lifted hold.
func TestMergeTurnFailedStart(t *testing.T) {
	parallel(t)
	// passes gives the turn of a1 up and advances the line in one loop step, which must fail.
	passes := func(r *mergeRig, before, after func(context.Context) error) {
		r.t.Helper()
		var err, setup error
		r.onLoop(func(ctx context.Context) {
			setup = errors.Join(r.s.parkTurn(ctx, "a1"), before(ctx))
			err = r.s.advanceTurns(ctx)
			setup = errors.Join(setup, after(ctx))
		})
		if setup != nil {
			r.t.Fatal(setup)
		}
		if err == nil {
			r.t.Fatal("advanceTurns = nil, want the injected fault")
		}
	}
	merges := func(r *mergeRig, b *lineBase) {
		r.t.Helper()
		r.settled()
		r.wantUpdates(b, "#42@h42", "#43@h43")
		r.ci("a2", 43, forge.CheckSuccess)
		r.until(r.taskIn("a2", model.TaskDone))
		r.wantMerges(merged43)
	}
	none := func(context.Context) error { return nil }
	for _, n := range []int{2, 3} {
		// The reads are the advance, the entry and the config of the merge.
		for at := int64(1); at <= 3; at++ {
			t.Run(fmt.Sprintf("MG-46_line_read_%d_fails_with_%d_PRs", at, n), func(t *testing.T) {
				r, b, runs := lineRig(t, n, 1)
				r.green(runs...)
				r.wantUpdates(b, "#42@h42")
				arm, fired := r.failLineRead(at)
				r.noBackground()
				passes(r, func(context.Context) error { arm(); return nil }, none)
				if !fired() {
					t.Fatal("the fault did not fire")
				}
				merges(r, b)
			})
		}
		t.Run(fmt.Sprintf("MG-46_the_lease_write_fails_with_%d_PRs", n), func(t *testing.T) {
			r, b, runs := lineRig(t, n, 1)
			r.green(runs...)
			r.wantUpdates(b, "#42@h42")
			passes(r, func(ctx context.Context) error {
				return r.exec(ctx, `CREATE TRIGGER fault_lease BEFORE INSERT ON leases WHEN NEW.kind = 'merge'
					BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
			}, func(ctx context.Context) error { return r.exec(ctx, `DROP TRIGGER fault_lease`) })
			merges(r, b)
		})
	}
}

// turnQueue is a unit queue of alpha whose tasks a1 (with the turn) and a2 (waiting) gate.
func turnQueue(t *testing.T) (*MergeQueue, *fakeMergeHost, model.MergeLine) {
	t.Helper()
	st := openStore(t)
	for _, id := range []model.TaskID{"a1", "a2"} {
		seedTask(t, st, model.Task{ID: id, Project: projAlpha, Title: "x", Shape: model.ShapePR})
	}
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		for _, id := range []model.TaskID{"a1", "a2"} {
			for _, state := range []model.TaskState{model.TaskRunning, model.TaskGating} {
				if err := tx.SetTaskState(ctx, id, state, ""); err != nil {
					return err
				}
			}
			if err := tx.EnterMergeLine(ctx, projAlpha, id); err != nil {
				return err
			}
		}
		return tx.TakeMergeTurn(ctx, "a1")
	}); err != nil {
		t.Fatal(err)
	}
	q, host := newUnitQueue(t, Deps{Merger: unitMerger{}, Store: st, Clock: clock.NewManual(epoch)})
	host.st = st
	host.held["a2"] = mergeJob{p: config.Project{Name: projAlpha}, run: model.Run{ID: "r2", TaskID: "a2"}, pr: prSecond}
	turns, err := st.MergeTurns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return q, host, model.MergeLineOf(turns, projAlpha)
}

// see SCENARIOS MG-45, MG-46
func TestMergeTurnGiveUp(t *testing.T) {
	giveUp := func(t *testing.T, q *MergeQueue, host *fakeMergeHost, line model.MergeLine) (*mergeJob, error) {
		t.Helper()
		next := host.held["a2"]
		return q.giveUpTurn(t.Context(), line[0], line, &next)
	}
	t.Run("MG-45_an_armed_gate_timer_alone_keeps_the_turn", func(t *testing.T) {
		q, host, line := turnQueue(t)
		if err := host.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "a1", Kind: gate.TimerRetry, DueAt: epoch})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if next, err := giveUp(t, q, host, line); err != nil || next != nil {
			t.Errorf("giveUpTurn = %v, %v; want the turn kept", next, err)
		}
		if want := epoch.Add(MergeTurnLimit); !q.turnWake.Equal(want) {
			t.Errorf("turn wake = %s, want %s", q.turnWake, want)
		}
	})
	t.Run("MG-46_a_holder_nothing_moves_on_is_parked", func(t *testing.T) {
		q, host, line := turnQueue(t)
		if next, err := giveUp(t, q, host, line); err != nil || next == nil || next.run.TaskID != "a2" {
			t.Fatalf("giveUpTurn = %v, %v; want a2", next, err)
		}
		turns, err := host.st.MergeTurns(t.Context())
		if err != nil || !turns[0].Parked || turns[0].Position != 1 {
			t.Errorf("line = %+v, %v; want a1 parked at its position", turns, err)
		}
	})
	t.Run("MG-46_an_unreadable_lease_keeps_the_turn", func(t *testing.T) {
		q, host, line := turnQueue(t)
		host.leaseErr = errUnitStore
		if next, err := giveUp(t, q, host, line); next != nil || !errors.Is(err, errUnitStore) {
			t.Errorf("giveUpTurn = %v, %v; want %v", next, err, errUnitStore)
		}
		if moves, err := q.turnMoves(t.Context(), "a1"); moves || !errors.Is(err, errUnitStore) {
			t.Errorf("turnMoves = %v, %v; want %v", moves, err, errUnitStore)
		}
	})
	t.Run("MG-46_a_failed_write_keeps_the_turn_and_the_held_merge", func(t *testing.T) {
		q, host, line := turnQueue(t)
		host.txErr = errUnitStore
		if next, err := giveUp(t, q, host, line); next != nil || !errors.Is(err, errUnitStore) {
			t.Errorf("giveUpTurn = %v, %v; want %v", next, err, errUnitStore)
		}
		if err := q.parkTurn(t.Context(), "a1"); !errors.Is(err, errUnitStore) {
			t.Errorf("parkTurn = %v, want %v", err, errUnitStore)
		}
		if err := q.advanceTurns(t.Context()); !errors.Is(err, errUnitStore) {
			t.Errorf("advanceTurns = %v, want %v", err, errUnitStore)
		}
		j := host.held["a2"]
		if mine, err := q.takeTurn(t.Context(), j); mine || !errors.Is(err, errUnitStore) {
			t.Errorf("takeTurn = %v, %v; want %v", mine, err, errUnitStore)
		}
		if _, held := host.held["a2"]; !held {
			t.Error("the held merge of a2 is gone after the failed write")
		}
	})
	t.Run("MG-46_an_unreadable_store_keeps_the_turn", func(t *testing.T) {
		q, host, line := turnQueue(t)
		if err := host.st.Close(); err != nil {
			t.Fatal(err)
		}
		if next, err := giveUp(t, q, host, line); next != nil || err == nil {
			t.Errorf("giveUpTurn = %v, %v; want an error", next, err)
		}
		if next, _, err := q.pastHold(t.Context(), line[0], line); next != nil || err == nil {
			t.Errorf("pastHold = %v, %v; want an error", next, err)
		}
	})
}
