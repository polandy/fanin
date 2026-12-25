package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

const (
	deferredTask = model.TaskID("a1")
	outsideFile  = "cmd/fanind/main.go"
)

var (
	scopedPaths = []string{scopeDir}
	blockedRes  = model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "which way?"}
	resetDue    = epoch.Add(resetIn + gate.RateLimitMargin)
)

// siteRig calls one gate step of an unstarted scheduler; the test runs what the step posts back to the loop.
type siteRig struct {
	h     *harness
	s     *Scheduler
	f     *fakeForge
	gates *fakeGates
	sc    *fakeScopes
	hy    *fakeHygiene
	p     config.Project
	task  model.Task
	run   model.Run
}

// newSiteRig seeds a1 in state with its first run in runState and res, and builds a scheduler over it.
func newSiteRig(t *testing.T, state model.TaskState, runState model.RunState, res model.Result) *siteRig {
	t.Helper()
	h := newHarness(t, mergeConfig())
	h.seedOpenPR(deferredTask, state)
	h.sql(fmt.Sprintf(`UPDATE runs SET state = '%s' WHERE task_id = '%s'`, runState, deferredTask))
	h.sql(fmt.Sprintf(`UPDATE tasks SET pr = %d WHERE id = '%s'`, heldPR, deferredTask))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunResult(ctx, RunID(deferredTask, 1), res)
	})
	r := &siteRig{h: h, f: &fakeForge{prs: []forge.PR{greenPR()}}, sc: newFakeScopes(), hy: &fakeHygiene{}}
	r.sc.state = forge.StatusSuccess
	r.gates = &fakeGates{forge: r.f}
	d := requiredDeps(t, mergeConfig())
	d.Store, d.Clock, d.Gates, d.Scopes, d.Hygiene = h.st, h.clk, r.gates, r.sc, r.hy
	d.Log = slog.New(slog.DiscardHandler)
	s, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	r.s, r.p = s, s.projects[0]
	r.task, r.run = h.task(deferredTask), h.run(RunID(deferredTask, 1))
	r.task.AllowedPaths = scopedPaths
	return r
}

// step runs the next answer a background step posts.
func (r *siteRig) step(t *testing.T) {
	t.Helper()
	fn := <-r.s.done
	fn(t.Context())
}

func (r *siteRig) wantDeferred(t *testing.T, kind string) {
	t.Helper()
	want := map[string]time.Time{}
	if kind != "" {
		want[kind] = resetDue
	}
	got := r.h.timers(deferredTask)
	if len(got) != len(want) || !got[kind].Equal(want[kind]) {
		t.Errorf("timers = %v, want %v", got, want)
	}
	if evs := r.h.events(deferredTask, model.EventForgeRateLimited); len(evs) != 1 {
		t.Errorf("rate limit events = %q, want one", evs)
	}
	if got := r.h.task(deferredTask).State; got == model.TaskNeedsOwner {
		t.Errorf("task state = %s, want no question", got)
	}
}

func (r *siteRig) wantAsked(t *testing.T) {
	t.Helper()
	if got := r.h.task(deferredTask).State; got != model.TaskNeedsOwner {
		t.Errorf("task state = %s, want the owner asked", got)
	}
	if evs := r.h.events(deferredTask, model.EventForgeRateLimited); len(evs) != 0 {
		t.Errorf("rate limit events = %q, want none", evs)
	}
}

// deferSite is one gate step that reads the forge.
type deferSite struct {
	name    string
	state   model.TaskState
	res     model.Result
	steps   int
	timer   string
	arrange func(r *siteRig, err error)
	call    func(t *testing.T, r *siteRig, err error) error
}

func failGates(r *siteRig, err error) { r.gates.err = err }

func failTidy(r *siteRig, err error) { r.hy.err = err }

func deferSites() []deferSite {
	running, gating := model.TaskRunning, model.TaskGating
	catchUp := func(t *testing.T, r *siteRig, _ error) error {
		return r.s.catchUpThenReview(t.Context(), r.p, r.run, r.task, heldPR, greenPR().HeadSHA)
	}
	hygiene := func(t *testing.T, r *siteRig, _ error) error {
		return r.s.hygieneHead(t.Context(), r.p, r.run, r.task, heldPR, greenPR())
	}
	scopeHead := func(t *testing.T, r *siteRig, _ error) error {
		return r.s.scopeHead(t.Context(), r.p, r.run, r.task, heldPR, greenPR())
	}
	repost := func(t *testing.T, r *siteRig, _ error) error { return r.s.repostScope(t.Context(), r.p, deferredTask) }
	scopeRed := func(t *testing.T, r *siteRig, _ error) error {
		return r.s.gateScopeRed(t.Context(), r.p, r.run, heldPR, "")
	}
	blocked := func(t *testing.T, r *siteRig, _ error) error {
		_, err := r.s.scopeBlocked(t.Context(), r.p, r.task, r.run, blockedRes)
		return err
	}
	gateRead := func(t *testing.T, r *siteRig, _ error) error {
		return r.s.gateTurn(t.Context(), r.p, r.run, heldPR)
	}
	checkHead := func(t *testing.T, r *siteRig, _ error) error {
		return r.s.checkHead(t.Context(), r.p, r.run, heldPR)
	}
	headUnread := func(t *testing.T, r *siteRig, err error) error {
		return r.s.headUnreadable(t.Context(), r.p, r.run, "#7", err)
	}
	filesUnread := func(t *testing.T, r *siteRig, err error) error {
		return r.s.filesUnreadable(t.Context(), r.p, r.run, "#7", err)
	}
	conflict := func(t *testing.T, r *siteRig, _ error) error {
		r.h.tx(func(ctx context.Context, tx *store.Tx) error {
			for range ConflictNudges {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkerNudged, Project: projAlpha,
					TaskID: deferredTask, RunID: r.run.ID, Detail: string(prompt.NudgeConflict)}); err != nil {
					return err
				}
			}
			return nil
		})
		_, err := r.s.conflictSpent(t.Context(), r.p, r.run, heldPR, "")
		return err
	}
	noop := func(*siteRig, error) {}
	return []deferSite{
		{name: "catch_up_gate_target", state: gating, res: donePR, timer: gate.TimerRetry, arrange: failGates, call: catchUp},
		{name: "catch_up_tidy", state: gating, res: donePR, steps: 1, timer: gate.TimerRetry, arrange: failTidy, call: catchUp},
		{name: "hygiene_gate_target", state: running, res: donePR, timer: TimerHeadRetry, arrange: failGates, call: hygiene},
		{name: "hygiene_tidy", state: running, res: donePR, steps: 1, timer: TimerHeadRetry, arrange: failTidy, call: hygiene},
		{name: "scope_gate_target", state: running, res: donePR, timer: TimerHeadRetry, arrange: failGates, call: scopeHead},
		{name: "scope_post", state: running, res: donePR, steps: 1, timer: TimerHeadRetry,
			arrange: func(r *siteRig, err error) { r.sc.err = err }, call: scopeHead},
		{name: "scope_files", state: running, res: donePR, steps: 1, timer: TimerHeadRetry,
			arrange: func(r *siteRig, err error) { r.sc.state, r.f.filesErr = forge.StatusFailure, err }, call: scopeHead},
		{name: "repost_gate_target", state: gating, res: donePR, timer: gate.TimerRetry, arrange: failGates, call: repost},
		{name: "repost_post", state: gating, res: donePR, steps: 1, timer: gate.TimerRetry,
			arrange: func(r *siteRig, err error) { r.sc.err = err }, call: repost},
		{name: "scope_red_gate_target", state: running, res: donePR, timer: TimerHeadRetry, arrange: failGates, call: scopeRed},
		{name: "scope_red_head", state: running, res: donePR, steps: 1, timer: TimerHeadRetry,
			arrange: func(r *siteRig, err error) { r.f.errs = []error{err} }, call: scopeRed},
		{name: "blocked_gate_target", state: running, res: blockedRes, timer: TimerHeadRetry, arrange: failGates, call: blocked},
		{name: "blocked_files", state: running, res: blockedRes, steps: 1, timer: TimerHeadRetry,
			arrange: func(r *siteRig, err error) { r.f.filesErr = err }, call: blocked},
		{name: "head_gate_target", state: running, res: donePR, timer: TimerHeadRetry, arrange: failGates, call: checkHead},
		{name: "conflict_spent", state: gating, res: donePR, timer: gate.TimerRetry, arrange: failGates, call: conflict},
		{name: "gate_read", state: gating, res: donePR, timer: gate.TimerRetry, arrange: failGates, call: gateRead},
		{name: "head_unreadable", state: running, res: donePR, timer: TimerHeadRetry, arrange: noop, call: headUnread},
		{name: "changed_files", state: gating, res: donePR, timer: gate.TimerRetry, arrange: noop, call: filesUnread},
	}
}

func (s deferSite) do(t *testing.T, err error) *siteRig {
	t.Helper()
	r := newSiteRig(t, s.state, model.RunReported, s.res)
	s.arrange(r, err)
	if callErr := s.call(t, r, err); callErr != nil {
		t.Fatal(callErr)
	}
	for range s.steps {
		r.step(t)
	}
	return r
}

// see SCENARIOS GH-106
func TestForgeDeferEveryCaller(t *testing.T) {
	parallel(t)
	for _, site := range deferSites() {
		t.Run("GH-106_every_caller_defers/"+site.name, func(t *testing.T) {
			site.do(t, limited(resetIn)).wantDeferred(t, site.timer)
		})
	}

	for _, name := range []string{"gate_read", "hygiene_tidy", "scope_gate_target"} {
		t.Run("GH-35_an_auth_failure_still_asks/"+name, func(t *testing.T) {
			for _, site := range deferSites() {
				if site.name == name {
					site.do(t, forge.ErrAuth).wantAsked(t)
				}
			}
		})
	}

	t.Run("GH-106_a_running_task_whose_run_has_not_reported_gets_no_timer", func(t *testing.T) {
		r := newSiteRig(t, model.TaskRunning, model.RunWorking, donePR)
		deferred, err := r.s.deferForge(t.Context(), r.p, r.run, "#7", limited(resetIn))
		if err != nil || !deferred {
			t.Fatalf("deferForge = %v, %v, want deferred", deferred, err)
		}
		r.wantDeferred(t, "")
	})

	t.Run("GH-106_a_task_that_waits_on_the_owner_is_not_deferred", func(t *testing.T) {
		r := newSiteRig(t, model.TaskPaused, model.RunReported, donePR)
		deferred, err := r.s.deferForge(t.Context(), r.p, r.run, "#7", limited(resetIn))
		if err != nil || deferred {
			t.Errorf("deferForge = %v, %v, want the caller to go on as before", deferred, err)
		}
	})

	t.Run("GH-94_the_spent_resets_still_ask_once", func(t *testing.T) {
		r := newSiteRig(t, model.TaskGating, model.RunReported, donePR)
		spent := fmt.Errorf("%w: %w", gate.ErrUnreachable, limited(resetIn))
		if err := r.s.askOwnerErr(t.Context(), r.p, r.run, model.StopGate, spent, "gate unreachable"); err != nil {
			t.Fatal(err)
		}
		r.wantAsked(t)
	})

	t.Run("GH-106_a_store_error_while_picking_the_retry_is_returned_without_a_question", func(t *testing.T) {
		r := newSiteRig(t, model.TaskGating, model.RunReported, donePR)
		r.s.d.Store = closedStore(t, r.h.clk)
		err := r.s.askOwnerErr(t.Context(), r.p, r.run, model.StopGate, limited(resetIn), "x")
		if err == nil || errors.Is(err, forge.ErrRateLimited) {
			t.Fatalf("askOwnerErr = %v, want the store error", err)
		}
		if evs := r.h.events(deferredTask, model.EventTaskState); len(evs) != 0 {
			t.Errorf("task states = %q, want none", evs)
		}
	})
}

// armed returns the armed timer of kind.
func (r *siteRig) armed(t *testing.T, kind string) store.Timer {
	t.Helper()
	timers, err := r.h.st.ArmedTimers(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, tm := range timers {
		if tm.Kind == kind {
			return tm
		}
	}
	t.Fatalf("no armed %s timer in %v", kind, timers)
	return store.Timer{}
}

func (r *siteRig) event(t *testing.T, typ model.EventType) {
	t.Helper()
	r.h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: deferredTask, RunID: r.run.ID})
		return err
	})
}

// blockedRetry defers the weighing of a blocked report and returns its armed head retry.
func blockedRetry(t *testing.T) (*siteRig, store.Timer) {
	t.Helper()
	r := newSiteRig(t, model.TaskRunning, model.RunReported, blockedRes)
	r.event(t, model.EventResultReported)
	r.gates.err = limited(resetIn)
	if _, err := r.s.scopeBlocked(t.Context(), r.p, r.task, r.run, blockedRes); err != nil {
		t.Fatal(err)
	}
	r.gates.err = nil
	return r, r.armed(t, TimerHeadRetry)
}

func (r *siteRig) fireHead(t *testing.T, tm store.Timer) {
	t.Helper()
	if err := r.s.fireHeadRetry(t.Context(), r.p, tm, r.task, r.h.runs(deferredTask)); err != nil {
		t.Fatal(err)
	}
}

// see SCENARIOS GH-106
func TestForgeDeferBlockedReport(t *testing.T) {
	parallel(t)
	t.Run("GH-106_a_blocked_report_is_weighed_after_the_reset", func(t *testing.T) {
		r, tm := blockedRetry(t)
		r.f.files = []string{outsideFile}
		r.fireHead(t, tm)
		r.step(t)
		if got := r.f.filesRead; got != 1 {
			t.Fatalf("files reads = %d, want the report weighed", got)
		}
		if got := r.h.task(deferredTask).State; got == model.TaskRunning {
			if evs := r.h.events(deferredTask, model.EventScopeWidened); len(evs) == 0 {
				t.Errorf("task state = %s without a widening, want the blocked report acted on", got)
			}
		}
	})

	t.Run("GH-106_a_blocked_report_with_no_scope_to_weigh_blocks_after_the_reset", func(t *testing.T) {
		r, tm := blockedRetry(t)
		r.task.AllowedPaths = nil
		r.fireHead(t, tm)
		if got := r.h.task(deferredTask).State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want the blocked report to ask", got)
		}
	})

	t.Run("GH-106_a_stale_head_retry_does_not_weigh_it_twice", func(t *testing.T) {
		r, tm := blockedRetry(t)
		r.event(t, model.EventResultReported)
		r.fireHead(t, tm)
		if got := r.h.timers(deferredTask); len(got) != 0 {
			t.Errorf("timers = %v, want the stale one gone", got)
		}
		if got := r.h.task(deferredTask).State; got != model.TaskRunning || r.f.filesRead != 0 {
			t.Errorf("task state = %s, files reads = %d, want it untouched", got, r.f.filesRead)
		}
	})

	t.Run("GH-106_a_head_retry_without_a_rate_limit_leaves_a_blocked_run_alone", func(t *testing.T) {
		r := newSiteRig(t, model.TaskRunning, model.RunReported, blockedRes)
		r.event(t, model.EventResultReported)
		r.h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: deferredTask, Kind: TimerHeadRetry, DueAt: epoch})
			return err
		})
		r.fireHead(t, r.armed(t, TimerHeadRetry))
		if got := r.h.task(deferredTask).State; got != model.TaskRunning || r.f.filesRead != 0 {
			t.Errorf("task state = %s, files reads = %d, want it untouched", got, r.f.filesRead)
		}
	})
}

// see SCENARIOS GH-106
func TestForgeDeferWidenedScope(t *testing.T) {
	parallel(t)
	t.Run("GH-106_a_widened_scope_is_posted_again_before_the_gate_reads", func(t *testing.T) {
		r := newSiteRig(t, model.TaskGating, model.RunReported, donePR)
		r.gates.err = limited(resetIn)
		if err := r.s.repostScope(t.Context(), r.p, deferredTask); err != nil {
			t.Fatal(err)
		}
		r.gates.err = nil
		r.h.clk.Advance(resetIn + gate.RateLimitMargin)
		r.task = r.h.task(deferredTask)
		if err := r.s.fireGate(t.Context(), r.p, r.armed(t, gate.TimerRetry), r.task, r.h.runs(deferredTask)); err != nil {
			t.Fatal(err)
		}
		if r.s.busy[deferredTask] != turnIdle {
			t.Error("gate turn started before the scope was posted")
		}
		r.step(t)
		if got := len(r.sc.posted()); got != 1 {
			t.Fatalf("scope posts = %d, want 1", got)
		}
		if due := r.armed(t, gate.TimerRetry).DueAt; !due.Equal(r.h.clk.Now()) {
			t.Errorf("re-gate due %v, want now", due)
		}
		if len(r.s.scopeOwed) != 0 {
			t.Errorf("scope still owed: %v", r.s.scopeOwed)
		}
	})
}

// see SCENARIOS GH-106
func TestForgeDeferGateTarget(t *testing.T) {
	parallel(t)
	for name, wrap := range map[string]string{
		"verify_status_read":   "read acme/alpha#42 to post its verify statuses: %w",
		"required_checks_read": "read the required checks of acme/alpha main: %w",
	} {
		t.Run("GH-106_a_limit_while_building_the_gate_target_waits/"+name, func(t *testing.T) {
			r := prRig(t, outageConfig(), pendingPR(), greenPR())
			gates := &fakeGates{forge: r.f}
			r.gates = gates
			r.start()
			r.report(r.startPR("a1", ""), donePR)
			r.until(r.logged(GateWaits))
			r.noBackground()
			gates.err = fmt.Errorf(wrap, limited(resetIn))
			r.advance(gate.WatchInterval)
			r.until(func() bool { return r.timers("a1")[gate.TimerRetry].Equal(resetDue) })
			if got := r.task("a1").State; got != model.TaskGating {
				t.Fatalf("task state = %s, want %s", got, model.TaskGating)
			}
			if evs := r.events("a1", model.EventForgeRateLimited); len(evs) != 1 {
				t.Errorf("rate limit events = %q, want one", evs)
			}
			r.noBackground()
			gates.err = nil
			r.advance(resetDue.Sub(r.clk.Now()))
			if !r.nextTimer(gate.TimerSettle) {
				t.Fatalf("task state = %s before the settle read", r.task("a1").State)
			}
			r.until(r.hasEvent("a1", model.EventGateVerdict))
			if got := r.task("a1").State; got == model.TaskNeedsOwner {
				t.Errorf("task state = %s, want the gate to go on", got)
			}
		})
	}
}

// see SCENARIOS GH-107
func TestForgeDeferKeepsTheMerge(t *testing.T) {
	parallel(t)
	t.Run("GH-107_a_limited_re_gate_keeps_the_merge", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		gates := &fakeGates{forge: r.f}
		r.gates = gates
		r.start()
		r.ready("a1", prNumber)
		r.noBackground()
		r.stop()
		r.dropReadyHead("a1") // the merge then re-gates
		r.restartWith(func(*fakeRuntime) {})
		r.noBackground()
		gates.err = limited(resetIn)
		r.goMerge("a1")
		r.until(func() bool { return r.timers("a1")[gate.TimerRetry].Equal(resetDue) })
		if got := r.log.all(); len(got) != 0 {
			t.Fatalf("merges = %v before the reset, want none", got)
		}
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Fatalf("task state = %s, want the go to stand", got)
		}
		r.noBackground()
		gates.err = nil
		r.advance(resetDue.Sub(r.clk.Now()))
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	for _, tc := range []struct {
		name     string
		after    forge.PR
		restarts int
		want     []string
	}{
		{"still_open", greenPR(), 0, []string{merged42, merged42, hooked42}},
		{"already_merged", mergedPR(), 0, []string{merged42, hooked42}},
		{"still_open_over_a_second_restart", greenPR(), 1, []string{merged42, merged42, hooked42}},
		{"already_merged_over_a_second_restart", mergedPR(), 1, []string{merged42, hooked42}},
	} {
		t.Run("GH-107_a_limited_read_of_a_resumed_merge_keeps_it/"+tc.name, func(t *testing.T) {
			r := newMergeRig(t, mergeConfig())
			gates := &fakeGates{forge: r.f}
			r.gates = gates
			r.ciFixes = &fakeCIFixes{merged: map[int]bool{prNumber: tc.after.State == forge.StateMerged}}
			m := &blockingMerger{log: r.log, f: r.f, after: tc.after, in: make(chan struct{}, 1)}
			r.merger = m
			r.start()
			r.report(r.startPR("a1", ""), donePR)
			r.await(m.in)
			r.stop()
			gates.err = limited(resetIn)
			r.restartWith(func(*fakeRuntime) {})
			r.until(func() bool { return r.timers("a1")[gate.TimerRetry].Equal(resetDue) })
			if got := r.task("a1").State; got == model.TaskNeedsOwner {
				t.Fatalf("task state = %s, want the merge kept", got)
			}
			r.noBackground()
			for range tc.restarts {
				r.stop()
				r.restartWith(func(*fakeRuntime) {})
				r.noBackground()
			}
			gates.err = nil
			r.advance(resetDue.Sub(r.clk.Now()))
			r.until(r.taskIn("a1", model.TaskDone))
			if diff := cmp.Diff(tc.want, r.log.all()); diff != "" {
				t.Errorf("merges (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS GH-106, SC-6
func TestForgeDeferLeftScope(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		fail func(r *siteRig)
		lift func(r *siteRig)
		step int
	}{
		{"gate_target", func(r *siteRig) { r.gates.err = limited(resetIn) }, func(r *siteRig) { r.gates.err = nil }, 0},
		{"head_read", func(r *siteRig) { r.f.errs = []error{limited(resetIn)} }, func(r *siteRig) { r.f.errs = nil }, 2},
	} {
		t.Run("GH-106_a_scope_left_as_is_is_gated_red_after_the_reset/"+tc.name, func(t *testing.T) {
			r := newSiteRig(t, model.TaskRunning, model.RunReported, donePR)
			r.sc.state, r.f.files = forge.StatusFailure, []string{outsideFile}
			r.event(t, model.EventResultReported)
			r.h.tx(func(ctx context.Context, tx *store.Tx) error {
				id, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: deferredTask,
					Project: projAlpha, RunID: r.run.ID, Kind: model.QuestionScope, Question: ffQuestion, WidenPaths: []string{outsideFile}, Head: greenPR().HeadSHA,
					Options: []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}})
				if err != nil {
					return err
				}
				return tx.AnswerQuestion(ctx, id, model.ScopeLeave, model.AnsweredByOwner)
			})
			tc.fail(r)
			if err := r.s.gateScopeRed(t.Context(), r.p, r.run, heldPR, greenPR().HeadSHA); err != nil {
				t.Fatal(err)
			}
			for range tc.step {
				r.step(t)
			}
			tc.lift(r)
			r.h.clk.Advance(resetIn + gate.RateLimitMargin)
			r.fireHead(t, r.armed(t, TimerHeadRetry))
			r.step(t)
			if got := r.h.task(deferredTask).State; got != model.TaskGating {
				t.Errorf("task state = %s, want %s", got, model.TaskGating)
			}
			if got := r.sc.posted(); len(got) != 0 {
				t.Errorf("scope posts = %v, want the red status left alone", got)
			}
			if evs := r.h.events(deferredTask, model.EventScopeWidened); len(evs) != 0 {
				t.Errorf("widenings = %q, want none", evs)
			}
		})
	}
}
