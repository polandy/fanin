package sched

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	projDelta, pathDelta     = "delta", "/r/delta"
	projEpsilon, pathEpsilon = "epsilon", "/r/epsilon"
	// idleStall keeps the fixture's stall and timeout timers past the hour the bounded test advances.
	idleStall = 24 * time.Hour
	// idleFar is the due time of the fixture's own timers, past every clock the tests reach.
	idleFar = 30 * 24 * time.Hour
	// idlePasses is how many passes run over the fixed point.
	idlePasses = 5
	// fixedPointPasses bounds the passes that bring the fixture to its fixed point.
	fixedPointPasses = 20
	// passSteps bounds the loop steps of one pass until the loop is idle again.
	passSteps = 50
	// idleStep is how far the clock moves between two passes of the idle hour.
	idleStep = time.Minute
	// idleEventsPerTaskHour and idleRowsPerTaskHour bound what an idle hour writes per task beyond idleHourAllowed.
	idleEventsPerTaskHour = 0
	idleRowsPerTaskHour   = 0
)

// The store's names of the write transactions the base watch makes, as store.WithWriteHook sees them.
const (
	opRearm       = "Transition()"
	opAcquireLock = "AcquireLock"
)

// idleHourAllowed lists an idle hour's base watch writes: a timer re-arm and a project lock take and release each.
func idleHourAllowed(projects int) storetest.Writes {
	fires := projects * int(time.Hour/BaseWatchEvery)
	return storetest.Writes{
		Ops:       map[string]int{opRearm: fires, opAcquireLock: fires, opReleaseLock: fires},
		Rows:      map[string]int{tableTimers: fires + projects},
		Signalled: true,
	}
}

// beyond returns what got wrote past allowed.
func beyond(got, allowed storetest.Writes) storetest.Writes {
	return storetest.Writes{Ops: excess(got.Ops, allowed.Ops), Rows: excess(got.Rows, allowed.Rows), Events: got.Events,
		Signalled: got.Signalled && !allowed.Signalled}
}

func excess(got, allowed map[string]int) map[string]int {
	out := map[string]int{}
	for k, n := range got {
		if n > allowed[k] {
			out[k] = n - allowed[k]
		}
	}
	return out
}

// idleRig is a scheduler over the idle fixture with its store's writes counted.
type idleRig struct {
	*harness
	wc *storetest.WriteCount
	// tasks is the number of tasks in the fixture.
	tasks int
	// changed is the store's Changed channel at the loop's latest wait, read on the loop only.
	changed <-chan struct{}
	// still says the step before the loop's latest wait committed no Transition, so nothing on the store wakes it.
	still atomic.Bool
	// reaped says the loop had taken the latest reap request at its latest wait.
	reaped atomic.Bool
}

// idleFixture starts the scheduler on four projects with a queued task per wait kind and a timer of every kind.
func idleFixture(t *testing.T, opts ...store.Option) *idleRig {
	t.Helper()
	cfg := testConfig()
	base := cfg.Projects[0]
	base.MaxParallel, base.MaxActivePRs, base.FixLaneSlots = 1, 2, 1
	base.Merge = config.Merge{LockWait: config.Duration(lockWait), LockLease: config.Duration(lockLease)}
	base.StallAfter, base.WorkerTimeout, base.WorkerMaxWall = config.Duration(idleStall), config.Duration(idleStall), config.Duration(4*idleStall)
	gamma, delta, epsilon := base, base, base
	gamma.Name, gamma.Path, gamma.MaxActivePRs = projGamma, pathGamma, 1
	delta.Name, delta.Path = projDelta, pathDelta
	epsilon.Name, epsilon.Path = projEpsilon, pathEpsilon
	cfg.Projects = []config.Project{base, gamma, delta, epsilon}
	h := newHarness(t, cfg)
	r := &idleRig{harness: h, wc: storetest.NewWriteCount(t, h.path)}
	h.storeOpts = append([]store.Option{store.WithWriteHook(r.wc.Hook)}, opts...)
	h.reopen()
	h.onWait = func() {
		changed := h.st.Changed()
		r.still.Store(changed == r.changed)
		r.reaped.Store(len(h.reap.C()) == 0)
		r.changed = changed
	}
	h.reap, h.baseCI = NewReapTrigger(), &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}

	r.seedGatingIn(projGamma, "g1")
	far := epoch.Add(idleFar)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, kind := range []string{gate.TimerRetry, gate.TimerWait, gate.TimerSettle, gate.TimerPoll} {
			if _, err := tx.ArmTimer(ctx, store.Timer{Project: projGamma, TaskID: "g1", Kind: kind, DueAt: far}); err != nil {
				return err
			}
		}
		if _, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, Kind: intake.CronTimerPrefix + "nightly", DueAt: far}); err != nil {
			return err
		}
		if _, err := tx.SetHold(ctx, model.Hold{Project: projDelta, Kind: model.HoldStop, Reason: "idle fixture"}); err != nil {
			return err
		}
		_, err := tx.RequestPause(ctx, projEpsilon)
		return err
	})
	h.start()
	h.startOwner("a1")
	lane := ownerTask("f1")
	lane.FixLane = true
	h.addTask(lane)
	h.until(h.runIn(RunID("f1", 1), model.RunWorking))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, kind := range []string{TimerAwait, TimerHeadRetry, TimerAutoResume, TimerForgeOutage, TimerCIHold} {
			if _, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "a1", Kind: kind, DueAt: far}); err != nil {
				return err
			}
		}
		return nil
	})
	lane2 := ownerTask("f2")
	lane2.FixLane = true
	pred := ownerTask("a3")
	pred.After = []model.TaskID{"a2"}
	queued := []model.Task{ownerTask("a2"), pred, ownerTask("a4"), lane2,
		inProject(ownerTask("g2"), projGamma), inProject(ownerTask("d1"), projDelta), inProject(ownerTask("e1"), projEpsilon)}
	for _, task := range queued {
		h.addTask(task)
	}
	open, err := h.st.OpenTasks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r.tasks = len(open)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: "a4", Project: projAlpha, Question: "alpha: which base?",
			Options: []model.Option{{Label: baseMain}, {Label: "next"}}})
		return err
	})
	h.quiet()
	return r
}

func inProject(task model.Task, project string) model.Task {
	task.Project = project
	return task
}

// seedGatingIn stores owner task id of project in gating with a reported run that opened PR heldPR.
func (r *idleRig) seedGatingIn(project string, id model.TaskID) {
	r.t.Helper()
	r.addTask(inProject(ownerTask(id), project))
	run := RunID(id, 1)
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1, Slot: 1, Branch: heldBranch, Token: "t",
			Worker: model.Worker{Agent: AgentName(id, 1)}}); err != nil {
			return err
		}
		return tx.SetRunResult(ctx, run, model.Result{Kind: model.ResultDonePR, PR: heldPR, Branch: heldBranch})
	})
	r.sql(`UPDATE tasks SET state = 'gating' WHERE id = '` + string(id) + `'`)
	r.sql(`UPDATE runs SET state = 'reported' WHERE task_id = '` + string(id) + `'`)
}

// pass runs one full pass until the loop idles with no background work, or fails with what it wrote.
func (r *idleRig) pass() {
	r.t.Helper()
	stuck := false
	r.maxSteps, r.onStuck = passSteps, func(string) { stuck = true }
	defer func() { r.maxSteps, r.onStuck = 0, nil }()
	n := r.waits.Load()
	r.reap.Request()
	for steps := 0; !stuck; steps++ {
		r.until(func() bool {
			last := r.last.Load()
			return r.waits.Load() > n && last != nil && !last.now.Before(r.clk.Now()) && r.idle.Load() && r.still.Load() &&
				r.reaped.Load()
		})
		if r.calm() || steps >= passSteps {
			break
		}
	}
	if stuck || r.s.background.Load() != 0 {
		r.t.Fatalf("the loop is not idle %d steps after a pass; it wrote %s", passSteps, r.wc.Since(r.t))
	}
}

// calm waits until no background work is left and reports true, or reports false once the loop waits again first.
func (r *idleRig) calm() bool {
	for r.s.background.Load() != 0 {
		select {
		case <-r.waiting:
			return false
		case <-r.ended:
		}
	}
	return true
}

// fixedPoint runs passes until one writes nothing.
func (r *idleRig) fixedPoint() {
	r.t.Helper()
	var last storetest.Writes
	for range fixedPointPasses {
		r.wc.Mark(r.t, r.st)
		r.pass()
		if last = r.wc.Since(r.t); last.Empty() {
			return
		}
	}
	r.t.Fatalf("no fixed point after %d passes; the last one wrote %s", fixedPointPasses, last)
}

// checkWaits fails unless each queued task's latest queue_waiting event names its wait kind.
func (r *idleRig) checkWaits() {
	r.t.Helper()
	want := map[model.TaskID]model.WaitKind{"a2": model.WaitSlotsBusy, "a3": model.WaitPredecessor,
		"a4": model.WaitOwnerQuestion, "f2": model.WaitFixLane, "g2": model.WaitActivePR, "d1": model.WaitHold,
		"e1": model.WaitProjectPaused}
	for id, k := range want {
		evs, err := r.st.Events(r.t.Context(), id)
		if err != nil {
			r.t.Fatal(err)
		}
		var got string
		for _, ev := range evs {
			if ev.Type == model.EventQueueWaiting {
				got = ev.Attrs[model.AttrKind]
			}
		}
		if got != string(k) {
			r.t.Errorf("wait kind of %s = %q, want %q", id, got, k)
		}
	}
}

// see SCENARIOS SQ-27
func TestIdlePassWritesNothing(t *testing.T) {
	parallel(t)
	t.Run("SQ-27_a_pass_over_an_unchanged_state_writes_nothing", func(t *testing.T) {
		r := idleFixture(t)
		r.fixedPoint()
		r.checkWaits()
		r.wc.Mark(t, r.st)
		for range idlePasses {
			r.pass()
		}
		if got := r.wc.Since(t); !got.Empty() {
			t.Errorf("%d idle passes wrote %s; want nothing", idlePasses, got)
		}
	})
}

// see SCENARIOS SQ-28
func TestIdlePassBoundedOverTime(t *testing.T) {
	parallel(t)
	t.Run("SQ-28_an_idle_hour_writes_only_the_listed_periodic_writes", func(t *testing.T) {
		r := idleFixture(t)
		r.fixedPoint()
		r.wc.Mark(t, r.st)
		for range time.Hour / idleStep {
			r.clk.Advance(idleStep)
			r.pass()
		}
		got := r.wc.Since(t)
		allowed := idleHourAllowed(len(r.cfg.Projects))
		over := beyond(got, allowed)
		events, rows := idleEventsPerTaskHour*r.tasks, idleRowsPerTaskHour*r.tasks
		if sum(over.Events) > events || sum(over.Rows) > rows || over.Txs() > rows || over.Signalled {
			t.Errorf("an idle hour over %d tasks wrote %s beyond the allow-list %s; want at most %d events and %d rows",
				r.tasks, over, allowed, events, rows)
		}
	})
}

func sum[K comparable](m map[K]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}
