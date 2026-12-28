package sched

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	projAlpha     = "alpha"
	projBash      = "beta"
	kindCC        = "claude"
	kindOC        = "opencode"
	kindHL        = "headless"
	stallAfter    = 10 * time.Minute
	workerTimeout = 60 * time.Minute
	workerMaxWall = 4 * workerTimeout
	titleLoop     = "loop"
	modelHaiku    = "haiku"
	modelOpus     = "opus"
	modelSonnet   = "sonnet"
	baseMain      = "main"
	pathAlpha     = "/r/alpha"
	textNoTodo    = "no todo"
	hostFar       = "far"
)

var epoch = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)

// The package's live heap is small and its garbage large, so the default setting collects all the time.
var _ = debug.SetGCPercent(400)

// closedStore returns a store seeded from the migrated template and already closed, so every call on it fails.
func closedStore(t *testing.T, clk clock.Clock) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), storetest.Path(t), clk, store.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return st
}

// The schema's default budgets.
var testBudgets = config.Budgets{FixRoundsPerRun: 2, RolloverPct: 75, MaxTokensPerRun: 3_000_000, MaxRunsPerTask: 3}

// testConfig is one fanin project alpha with two slots and one bash project beta.
func testConfig() config.Config {
	return config.Config{
		Forges: map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}, "gt": {Kind: config.ForgeGitea}},
		WorkerKinds: map[string]config.WorkerKind{
			kindCC: {Runtime: config.RuntimeHerdr, Models: []string{modelOpus, modelSonnet, modelHaiku}, DefaultModel: modelSonnet},
			kindOC: {Runtime: config.RuntimeHerdr},
			kindHL: {Runtime: config.RuntimeHeadless},
		},
		Projects: []config.Project{
			{Name: projAlpha, Path: pathAlpha, Host: config.HostLocal, Forge: "gh", Base: baseMain, WorkerKind: kindCC,
				MaxParallel: 2, MaxActivePRs: 1, MaxParkedPRs: 2, StallAfter: config.Duration(stallAfter), WorkerTimeout: config.Duration(workerTimeout),
				WorkerMaxWall: config.Duration(workerMaxWall), UnknownStatusLimit: config.Duration(unknownLimit),
				Loop: config.LoopFanin, Budgets: testBudgets,
				// Not taken over, so fanin answers nothing: a test of the auto answer drops the entry.
				AutoAnswer: &config.MovedKey{Value: false}},
			{Name: projBash, Path: "/r/beta", Host: config.HostLocal, Forge: "gh", Base: baseMain, WorkerKind: kindCC,
				MaxParallel: 1, MaxActivePRs: 1, MaxParkedPRs: 2, StallAfter: config.Duration(stallAfter), WorkerTimeout: config.Duration(workerTimeout),
				WorkerMaxWall: config.Duration(workerMaxWall), Loop: config.LoopBash, Budgets: testBudgets},
		},
	}
}

// harness runs one scheduler on a real store with the manual clock; until steps it to a condition.
type harness struct {
	remoteHosts map[string]bool // the wired worker hosts; nil wires none
	baseFeed    BaseFeed
	placer      Placer    // nil is the spread
	loads       LoadWatch // nil reads no load
	// hostCores and hostMirror are Deps.HostCores and Deps.HostMirror.
	hostCores  func(host string) (int, bool)
	hostMirror func(p config.Project, host string) error
	// platform, hostCheck and hostChanged are Deps.HostPlatform, Deps.HostCheck and Deps.HostChanged.
	platform    func(host string) (os, arch string)
	hostCheck   func(p config.Project, host string) HostCheck
	hostChanged chan struct{}
	// seeded counts the ledger runs seedLedger booked.
	seeded     int
	t          *testing.T
	cfg        config.Config
	path       string
	st         *store.Store
	clk        *clock.Manual
	rt         *fakeRuntime
	wt         *fakeWorktrees
	pk         *fakePicker
	planner    Planner
	up         *fakeUnpushed
	busy       BusyProbe
	nt         *fakeNotifier
	gates      PRGates
	opener     BranchOpener
	merger     Merger
	cleaner    Cleaner
	wipForge   WipForge
	baseCI     BaseCI
	ciFixes    CIFixes
	failLog    FailLogs
	mainTests  MainTests
	reviewText ReviewTexts
	preGo      PreGoCheck
	// branches and prs read the facts of a handover.
	branches BranchWork
	prs      PRViews
	// ocPush and ocReview deliver and review opencode branches.
	ocPush   OCDelivery
	ocReview OCReviewer
	reviewer PRReviewer
	// decisions is the DecisionReader of the scheduler; nil reads none.
	decisions DecisionReader
	verifier  PRVerifier
	arbiter   Arbiter
	scopes    ScopeChecks
	// usage reads the worker kinds' usage windows (SCENARIOS QD-4).
	usageReader UsageReader
	// beforeSpawn is the spawn's sync point (SCENARIOS IN-9).
	beforeSpawn func(id model.TaskID)
	clashes     ClashChecks
	baseSync    BaseSync
	hygiene     PRHygiene
	outages     ForgeOutages
	runStopper  CIRuns
	// temp keeps the runs' temp directories (SCENARIOS SP-39, SW-22).
	temp RunTemp
	// triager runs the failure triage (SCENARIOS TR-1, TR-3).
	triager Triager
	// far, when set, puts project alpha on the remote host hostFar with this health (SCENARIOS RH-31).
	far *fakeHosts
	// bots switches the auto-merge of bot PRs (SCENARIOS MG-38).
	bots BotMerges
	// questions takes the workers' dialogs and pane answers.
	questions Questions
	// hookRun, when set, runs the post-merge hook through a real hook.Hook on the current store.
	hookRun  runtime.Runner
	stateDir string
	// loopClk, when set, is the scheduler's clock in place of clk; it moves with clk.
	loopClk armedClock
	// drainSw is the drain switch the scheduler reads; nil never drains.
	drainSw *drain.State
	// reap is the trigger of one reaper pass; nil has none.
	reap   *ReapTrigger
	files  RunFiles
	skills Provisioner
	legacy LegacySkills
	// installer runs a maintain run's setup (SCENARIOS VF-59).
	installer Installer
	// beatFn feeds Deps.Beat; stats is the loop's counters.
	beatFn func()
	stats  *metrics.Loop
	// timings receives the loop's duration histograms (SCENARIOS OB-31 to OB-36).
	timings *metrics.Timings
	logs    *syncBuffer
	s       *Scheduler
	cancel  context.CancelFunc
	// cancelOnLoop posts cancel to the loop, so it runs between two steps.
	cancelOnLoop func()
	waiting      chan struct{}
	done         chan error
	// pokeMu guards poke, the wake settle posts while nothing counted is on its way to the loop; the loop withdraws it
	// at its next wait, before it hands that wait over, so it wakes only a parked loop.
	pokeMu sync.Mutex
	poke   *pokeWake
	// handing says the loop withdrew its wake and is handing its wait over; settle posts no wake meanwhile.
	handing bool
	// pokeLoop posts a no-op to the loop until expire closes; it reports whether the loop took it.
	pokeLoop func(expire <-chan struct{}) bool
	// posting counts the harness's own posts the loop has not taken yet.
	posting atomic.Int64
	// handed, when set before start, runs on the loop right after it handed a wait over, with that wait's number.
	handed func(wait int64)
	// woken, when set, runs on the driver right after settle posted a wake.
	woken func()
	// cursor is the loop's event cursor at its latest wait.
	cursor atomic.Int64
	// idle says the loop had no activity in flight and no unread event at its latest wait; an unreadable store is not idle.
	idle atomic.Bool
	// db is exec's connection, guarded by dbMu.
	dbMu sync.Mutex
	db   *sql.DB
	// ended is posted each time the scheduler's background count drops.
	ended signal
	// nudge fires whenever something that keeps settle from posting a wake may have ended.
	nudge broadcast
	// past ends the calls late holds once it is closed: noBackground, movedOn and stop close it through moveOn.
	past     chan struct{}
	pastOnce sync.Once
	// kept are the progress check's reads of the store as last written.
	kept keptReads
	// onWait, when set, runs on the loop at each wait before the driver sees it.
	onWait func()
	// look is onLoopUntil's condition, asked once at the loop's next wait: a post of the same turn may run after the
	// one that set it. The loop's own.
	look func()
	// held says a failed step held the loop or a project at the loop's latest wait (crash_test.go).
	held atomic.Bool
	// unchecked turns off the progress check for a test that removes a driver on purpose; seen dedupes reports.
	unchecked atomic.Bool
	// clockHook says retryFaults moves the clock past a failed step's retry at each wait.
	clockHook atomic.Bool
	seen      map[string]bool
	// phaseMu guards phasesSeen, the stored phases checkPhases compared, by phase (SCENARIOS RP-48).
	phaseMu sync.Mutex
	// rawMu keeps checkPhases out while a raw statement and the phase re-derivation after it run (RP-48).
	rawMu      sync.RWMutex
	phasesSeen map[model.TaskPhase]int
	// onViolation, when set, takes each violation instead of failing the test; onStuck takes the message of
	// giveUp: until gave up or a marker was dropped.
	onViolation func(string)
	onStuck     func(string)
	// beforeCheck, when set, runs on the loop goroutine as a progress check begins.
	beforeCheck func()
	// maxSteps bounds the loop steps of one until; zero is untilSteps, negative gives up before the first.
	maxSteps int
	// waits counts the loop's waits, each after its progress check.
	waits atomic.Int64
	// inWait is set while the loop runs the harness's own wait hook, whose store reads are no step's.
	inWait atomic.Bool
	// lastChanged is the store's change signal at the loop's previous wait; the loop's own.
	lastChanged <-chan struct{}
	// parks says the loop's latest wait followed a step without a store write and saw no background work, so it parks.
	parks atomic.Bool
	// last is the loop's state at its latest wait, for until's give-up.
	last atomic.Pointer[loopState]
	// snap is the store state at the loop's previous wait.
	snap *timerSnap
	// storeOpts are added to each reopen of the store; faults, when set, is the write fault the store's hook injects.
	storeOpts []store.Option
	faults    *faultState
	// passAt is the due time of the next pass at the previous wait; passed says a pass ran since (WD-25).
	passAt time.Time
	passed bool
}

// parallelTests holds the tests that already run in parallel; a test may build several harnesses.
var parallelTests sync.Map

// parallel runs t in parallel once, however many harnesses it builds. A top-level test whose subtests build harnesses
// calls it first, so it overlaps the others instead of holding the sequential phase of the package.
func parallel(t *testing.T) {
	if _, again := parallelTests.LoadOrStore(t, true); !again {
		t.Parallel()
	}
}

// newHarness opens a migrated store with opts and wires fakes around it; start runs the scheduler on it.
func newHarness(t *testing.T, cfg config.Config, opts ...store.Option) *harness {
	t.Helper()
	parallel(t)
	clk := clock.NewManual(epoch)
	// A fuzz corpus entry's name holds '#', which a store path refuses; t.TempDir would carry it.
	dir, err := os.MkdirTemp("", "fanin-sched-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(dir, "fanin.db")
	storetest.CopyTo(t, path)
	h := &harness{t: t, cfg: cfg, path: path, clk: clk, rt: newFakeRuntime(), wt: &fakeWorktrees{}, pk: &fakePicker{},
		up: &fakeUnpushed{}, nt: &fakeNotifier{}, files: Files{Dir: t.TempDir(), DaemonURL: "http://127.0.0.1:1", Write: atomicfile.WriteUnsynced}, logs: &syncBuffer{}, stats: &metrics.Loop{}, timings: metrics.NewTimings(), seen: map[string]bool{},
		ended: make(signal, 1), past: make(chan struct{})}
	h.st, err = store.Open(t.Context(), path, clk, append([]store.Option{store.WithoutSync(),
		store.WithMaintenanceLimits(store.VacuumPageCap, store.VacuumFreelistMin, 0, store.WALCheckpointMin)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		h.stop()
		h.closeRaw()
		if err := h.st.Close(); err != nil {
			t.Error(err)
		}
	})
	return h
}

// start runs a fresh scheduler and returns once its first step is done.
func (h *harness) start() {
	h.t.Helper()
	// Not t.Context: that ends before the cleanups, wherever the loop is; stop ends it between steps.
	ctx, cancel := context.WithCancel(context.WithoutCancel(h.t.Context()))
	h.cancel, h.waiting, h.done = cancel, make(chan struct{}), make(chan error, 1)
	h.cancelOnLoop = func() { h.postOff(ctx, func(context.Context) { cancel() }) }
	if anyOpencode(h.cfg.Projects) && h.ocPush == nil && h.ocReview == nil {
		fake := &fakeOC{}
		h.ocPush, h.ocReview = fake, fake
	}
	var trees Worktrees
	if h.wt != nil {
		trees = h.wt
	}
	var post PostMerge
	if h.hookRun != nil {
		post = hook.New(h.st, runtime.Timed(h.hookRun, h.clk, slog.New(slog.DiscardHandler)), h.clk, slog.New(slog.DiscardHandler))
	}
	var clk clock.Clock = h.clk
	armed := func() time.Time { return time.Time{} }
	if h.loopClk != nil {
		clk, armed = h.loopClk, h.loopClk.Armed
	}
	s, err := New(Deps{Placer: h.placer, Loads: h.loads, HostCores: h.hostCores, HostMirror: h.hostMirror, HostPlatform: h.platform, HostCheck: h.hostCheck, HostChanged: h.hostChanged, Config: h.cfg, Store: h.st, Runtime: h.rt, Picker: h.pk, Planner: h.planner, Files: guardedFiles{h.files}, Temp: h.temp, Clock: clk,
		Unpushed: h.up, Busy: h.busy, Notify: h.nt, Gates: h.gates, Opener: h.opener, Merger: h.merger, Cleaner: h.cleaner, WipBranches: h.wipForge, Hook: post, BaseCI: h.baseCI, Outages: h.outages, CIRuns: h.runStopper, Triage: h.triager, CIFixes: h.ciFixes, Bots: h.bots, FailLog: guardLogs(h.failLog), MainTests: h.mainTests, ReviewText: h.reviewText, PreGo: h.preGo, Branches: h.branches, PRs: h.prs,
		RemoteHosts: h.remoteHosts, BaseFeed: h.baseFeed, StateDir: h.stateDir, OCDeliver: h.ocPush, OCReview: h.ocReview, Reviewer: h.reviewer, Decisions: h.decisions, Verifier: h.verifier, Arbiter: h.arbiter, Scopes: h.scopes, Usage: h.usageReader, Clashes: h.clashes, BaseSync: h.baseSync, Hygiene: h.hygiene, Owner: h.questions, Worktrees: trees, Skills: h.skills, Legacy: h.legacy, Installer: h.installer, Beat: h.beatFn, BeforeSpawn: h.beforeSpawn, Stats: h.stats, Timings: h.timings, Drain: h.drainSw, Reap: h.reap,
		Log: slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})), Waiting: func() {
			h.inWait.Store(true)
			changed := h.st.Changed()
			bg := h.s.background.Load()
			h.parks.Store(changed == h.lastChanged && bg == 0)
			h.lastChanged = changed
			h.cursor.Store(h.s.cursor)
			seq, err := h.st.LastEventSeq(h.ctx())
			h.idle.Store(err == nil && seq == h.s.cursor && len(h.s.inflight) == 0)
			h.held.Store(!h.s.retryAt.IsZero() || len(h.s.errHold) > 0)
			h.last.Store(&loopState{now: h.clk.Now(), pass: h.s.reconcileAt, retry: h.s.retryAt, held: maps.Clone(h.s.errHold),
				armed: armed(), cursor: h.s.cursor, seq: seq, background: bg, inflight: len(h.s.inflight)})
			h.checkProgress(ctx)
			if h.look != nil {
				h.look()
				h.look = nil
			}
			h.inWait.Store(false)
			if h.onWait != nil {
				h.onWait()
			}
			h.waits.Add(1)
			h.nudge.post()
			p := h.handOff() // before the handoff: a wake the driver posts after taking this wait is the next one's
			select {
			case h.waiting <- struct{}{}:
			case <-ctx.Done():
			}
			h.pokeMu.Lock()
			h.handing = false
			h.pokeMu.Unlock()
			h.nudge.post()
			if p != nil {
				close(p.handed)
			}
			if h.handed != nil {
				h.handed(h.waits.Load())
			}
		}})
	if err != nil {
		h.t.Fatal(err)
	}
	s.backgroundEnded = func() { h.ended.post(); h.nudge.post() }
	h.rt.nudge = &h.nudge
	h.s, h.lastChanged = s, h.st.Changed()
	h.rt.applied.Store(&s.applied)
	h.pokeLoop = func(expire <-chan struct{}) bool {
		select { // not postWithin: a wake must not count as the loop's background work
		case s.done <- func(context.Context) {}:
			return true
		case <-ctx.Done():
		case <-expire:
		}
		return false
	}
	h.moveFar()
	go func() { h.done <- runOnLoop(h.t, func() error { return h.s.Run(ctx) }) }()
	h.settle()
}

// stop ends the scheduler by ctx and checks that Run returned nil.
func (h *harness) stop() {
	h.t.Helper()
	if h.cancel == nil {
		return
	}
	// The steps after the test's last check never had the progress check: ctx ended with the test.
	defer h.unchecked.Store(h.unchecked.Swap(true))
	h.moveOn()
	if err := h.endLoop(); err != nil {
		h.t.Errorf("Run after cancel = %v, want nil", err)
	}
	releaseHeld(h.t)
	h.drain()
	h.cancel = nil
}

// endLoop cancels the loop's ctx on the loop, between two steps, and returns what Run returned.
func (h *harness) endLoop() error {
	h.cancelOnLoop()
	for {
		select {
		case <-h.waiting:
		case err := <-h.done:
			h.cancel()
			return err
		}
	}
}

// broadcast wakes every goroutine that took its channel from wait before the next post.
type broadcast struct {
	mu sync.Mutex
	ch chan struct{}
}

// wait returns the channel the next post closes.
func (b *broadcast) wait() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch == nil {
		b.ch = make(chan struct{})
	}
	return b.ch
}

// post closes the channel wait handed out and starts a fresh one.
func (b *broadcast) post() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch != nil {
		close(b.ch)
	}
	b.ch = make(chan struct{})
}

// signal wakes the one goroutine that waits on it; a post nobody waits for yet is kept.
type signal chan struct{}

func (s signal) post() {
	select {
	case s <- struct{}{}:
	default:
	}
}

// untilOff waits until cond holds, letting the loop run whatever background goroutines post meanwhile. It looks
// again at each loop wait and each end of background work; await waits for a call that a fake still holds.
func (h *harness) untilOff(cond func() bool) {
	for !cond() {
		select {
		case <-h.waiting:
		case <-h.ended:
		}
	}
}

// moveOn ends the calls late holds, now and from here on.
func (h *harness) moveOn() { h.pastOnce.Do(func() { close(h.past) }) }

// noBackground waits until no counted goroutine is left and the loop parks: the step after the last post wrote
// nothing and started nothing, so no step runs until the test moves the store, the clock or the loop.
func (h *harness) noBackground() {
	h.t.Helper()
	h.moveOn()
	for range parkSteps {
		h.untilOff(func() bool { return h.s.background.Load() == 0 })
		h.onLoop(func(context.Context) {})
		if h.parks.Load() {
			return
		}
	}
	h.t.Fatalf("%s: the loop still writes or starts work after %d empty steps; loop at its latest wait: %s",
		h.t.Name(), parkSteps, h.last.Load())
}

// late holds a fake's background call until the driver waits for background work or moved on without it: the latest
// answer the scheduler can get. A driver that skips noBackground then always meets the answer too late.
func (h *harness) late() { <-h.past }

// movedOn ends the calls late holds and waits until the loop took their answers.
func (h *harness) movedOn() {
	h.t.Helper()
	h.moveOn()
	h.untilOff(func() bool { return h.s.background.Load() == 0 })
}

// parkSteps bounds the empty steps noBackground gives the loop to park.
const parkSteps = 1000

// parkedWakes is how many steps in a row until wakes and sees park before it gives up: a test's own goroutine, such
// as one feeding a fake runtime, has had its turn by then.
const parkedWakes = 100

// settle waits until the loop is about to block once more; under a crash it unwinds to the driver (crash_test.go).
// It never waits for a step nobody owes: once nothing counted is on its way to the loop, it wakes the loop itself.
func (h *harness) settle() {
	h.t.Helper()
	h.step()
}

// step is settle; it reports whether the step was one settle woke and it parked: it wrote nothing and started nothing.
func (h *harness) step() (parked bool) {
	h.t.Helper()
	h.faults.unwindOnCrash()
	var p *pokeWake
	for {
		gone := h.nudge.wait() // before wake looks, so an end after its look still fires
		if p == nil {
			if p = h.wake(); p != nil && h.woken != nil {
				h.woken()
			}
		}
		var spin <-chan struct{}
		var handed chan struct{}
		if p == nil {
			spin = gone // background work or a post is on its way: look again once some of it is gone
		} else {
			handed = p.handed
		}
		select {
		case <-h.waiting:
			if p != nil {
				<-p.settled
				parked = p.woke && p.parked
			}
			h.faults.retryHeld(h)
			return parked
		case err := <-h.done:
			h.withdrawPoke()
			h.done <- err // stop reads it in the cleanup; without it that read waits forever
			if h.faults.exitedOn(err) {
				h.faults.unwindOnCrash()
			}
			h.t.Fatalf("Run returned early: %v", err)
		case <-h.faults.crashCh():
			h.withdrawPoke()
			h.faults.unwindOnCrash()
			h.faults.retryHeld(h)
			return false
		case <-spin:
		case <-handed:
			p = nil // withdrawn at a wait another reader took: post a fresh wake
		}
	}
}

// pokeWake is one wake settle posted: woke says the loop took it, parked that the step it woke parked; handed closes
// once the loop handed over the wait it was withdrawn at.
type pokeWake struct {
	expire       chan struct{}
	res          chan bool
	settled      chan struct{}
	handed       chan struct{}
	woke, parked bool
}

// wake posts a wake to the loop unless one is pending or counted work, a fed event or a reap request is on its way.
func (h *harness) wake() *pokeWake {
	h.t.Helper()
	if n := h.rt.inFlight.Load(); n < 0 {
		h.t.Fatalf("runtime events in flight = %d: an event was fed without feedEvent, so settle could never wake the loop", n)
	}
	h.pokeMu.Lock()
	defer h.pokeMu.Unlock()
	if h.poke != nil || h.handing || h.s.background.Load() != 0 || h.posting.Load() != 0 || h.rt.inFlight.Load() != 0 || len(h.reap.C()) != 0 ||
		len(h.hostChanged) != 0 {
		return nil
	}
	p := &pokeWake{expire: make(chan struct{}), res: make(chan bool, 1), settled: make(chan struct{}),
		handed: make(chan struct{})}
	h.poke = p
	poke := h.pokeLoop
	go func() { p.res <- poke(p.expire) }()
	return p
}

// withdrawPoke ends the pending wake and records whether the loop took it; the loop calls it at each wait before the handoff.
func (h *harness) withdrawPoke() *pokeWake {
	return h.takePoke(false)
}

// handOff is withdrawPoke at a wait, which it marks as being handed over until the loop clears handing.
func (h *harness) handOff() *pokeWake {
	return h.takePoke(true)
}

// takePoke ends the pending wake, setting handing to handing.
func (h *harness) takePoke(handing bool) *pokeWake {
	h.pokeMu.Lock()
	p := h.poke
	h.poke = nil
	h.handing = handing
	h.pokeMu.Unlock()
	if p == nil {
		return nil
	}
	close(p.expire)
	p.woke, p.parked = <-p.res, h.parks.Load()
	close(p.settled)
	return p
}

// postOff posts fn to the loop from a fresh goroutine, counted in posting until the loop took it or ctx ended.
func (h *harness) postOff(ctx context.Context, fn func(context.Context)) <-chan bool {
	s, ok := h.s, make(chan bool, 1)
	h.posting.Add(1)
	go func() {
		defer h.posted()
		ok <- s.post(ctx, fn)
	}()
	return ok
}

// posted counts one of the harness's own posts as taken.
func (h *harness) posted() {
	h.posting.Add(-1)
	h.nudge.post()
}

// armedClock is a loop clock that reports the deadline of the wake armed last.
type armedClock interface {
	clock.Clock
	Armed() time.Time
}

// untilSteps bounds the loop steps of one until.
const untilSteps = 100_000

// loopState is what the loop showed at its latest wait; armed is the deadline of the wake it armed, zero if unknown.
type loopState struct {
	now, pass, retry, armed time.Time
	held                    map[string]time.Time
	cursor, seq, background int64
	inflight                int
}

// settled says the loop waited with every event read, no lease activity in flight and no background goroutine.
func (l *loopState) settled() bool {
	return l != nil && l.seq == l.cursor && l.inflight == 0 && l.background == 0
}

// parkedLate says the loop waits on a wake armed after now while work of its own was due at now.
func (l *loopState) parkedLate() bool {
	if l == nil || !l.armed.After(l.now) {
		return false
	}
	due := []time.Time{l.pass, l.retry}
	for _, at := range l.held {
		due = append(due, at)
	}
	for _, at := range due {
		if !at.IsZero() && !at.After(l.now) {
			return true
		}
	}
	return false
}

// heldPast says a failed step holds the loop or a project past now: no step reads an event until the clock moves.
func (l *loopState) heldPast(now time.Time) bool {
	if l == nil {
		return false
	}
	if l.retry.After(now) {
		return true
	}
	for _, at := range l.held {
		if at.After(now) {
			return true
		}
	}
	return false
}

func (l *loopState) String() string {
	if l == nil {
		return "no wait yet"
	}
	return fmt.Sprintf("now=%s pass_due=%s retry_at=%s held=%v wake_armed=%s cursor=%d last_seq=%d inflight=%d background=%d",
		l.now.Format(time.RFC3339), l.pass.Format(time.RFC3339), l.retry.Format(time.RFC3339), l.held,
		l.armed.Format(time.RFC3339), l.cursor, l.seq, l.inflight, l.background)
}

// until lets the loop step until cond holds. It fails with the test's name and the loop's state at its latest wait
// past untilSteps, or once the loop parks on a wake armed after work that was due.
func (h *harness) until(cond func() bool) {
	h.t.Helper()
	h.untilRead(cond, false)
}

// untilRead is until; with read, cond needs a step that reads events, so it also fails at once while a failed step
// holds the loop past the test clock's now, which only the test can move (a fault harness moves it in settle).
func (h *harness) untilRead(cond func() bool, read bool) {
	h.t.Helper()
	limit := h.maxSteps
	if limit == 0 {
		limit = untilSteps
	}
	parked := 0
	for steps := 0; !cond(); steps++ {
		last := h.last.Load()
		held := read && h.faults == nil && h.loopClk == nil && !h.clockHook.Load() && last.heldPast(h.clk.Now())
		if steps >= limit || last.parkedLate() || held || parked >= parkedWakes {
			why := ""
			switch {
			case held:
				why = " held by a failed step; move the clock past its retry first"
			case parked >= parkedWakes:
				why = fmt.Sprintf(": the loop parked with nothing due, the last %d steps until woke wrote nothing and "+
					"started nothing; move the store, the clock or the loop", parked)
			}
			h.giveUp(fmt.Sprintf("%s: until gave up after %d steps%s; background=%d; loop at its latest wait: %s",
				h.t.Name(), steps, why, h.s.background.Load(), last))
			return
		}
		if h.step() {
			parked++
		} else {
			parked = 0
		}
	}
}

// send hands ev to the agent's observer and waits until the loop applied it.
func (h *harness) send(agent string, ev runtime.RunEvent) {
	h.t.Helper()
	n := h.s.applied.Load()
	h.rt.mu.Lock()
	feed := h.rt.feed(agent)
	h.rt.mu.Unlock()
	h.feedEvent(feed, ev)
	h.until(func() bool { return h.s.applied.Load() > n })
	h.quiet()
}

// feedEvent hands ev to feed off the driver goroutine, counted in flight until the loop applied it.
func (h *harness) feedEvent(feed chan runtime.RunEvent, ev runtime.RunEvent) {
	h.rt.inFlight.Add(1)
	go func() { feed <- ev }()
}

// closeFeed ends the agent's event stream and waits until the loop saw the end.
func (h *harness) closeFeed(agent string) {
	h.t.Helper()
	n := h.s.applied.Load()
	h.rt.mu.Lock()
	h.rt.inFlight.Add(1)
	close(h.rt.feed(agent))
	h.rt.mu.Unlock()
	h.until(func() bool { return h.s.applied.Load() > n })
	h.quiet()
}

// restart stops the scheduler, reopens the store and starts a fresh scheduler with a fresh runtime.
func (h *harness) restart() {
	h.t.Helper()
	h.stop()
	h.restartWith(func(*fakeRuntime) {})
}

// startOwner adds an owner task and waits until its first run works.
func (h *harness) startOwner(id model.TaskID) model.Run {
	h.t.Helper()
	h.addTask(ownerTask(id))
	h.until(h.runIn(RunID(id, 1), model.RunWorking))
	return h.run(RunID(id, 1))
}

// advance moves the clock and waits for a full step at the new time.
func (h *harness) advance(d time.Duration) {
	h.t.Helper()
	h.clk.Advance(d)
	h.quiet()
}

// quiet appends a marker event and waits until a step read it: every step before it is done, the positive
// signal for an absence assertion. It fails at once while a failed step holds the loop past the clock's now.
// It may return before the loop handed over the wait that read the marker; the next settle or until takes it.
func (h *harness) quiet() {
	h.t.Helper()
	seq := h.marker()
	h.untilRead(func() bool { return h.cursor.Load() >= seq }, true)
}

// markerDetail marks an event a test appends only to wake the loop.
const markerDetail = "marker"

// marker appends a marker event and returns its seq. It fails the test when the event budget dropped the marker: that
// write wakes nobody, and a wait for its seq 0 would hold at once (SCENARIOS SQ-22).
func (h *harness) marker() int64 {
	h.t.Helper()
	var seq int64
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		var err error
		seq, err = tx.AppendEvent(ctx, model.Event{Type: model.EventNotified, Project: projAlpha, Detail: markerDetail})
		return err
	})
	if seq == 0 {
		h.giveUp(fmt.Sprintf("%s: marker dropped, over the budget of %d events per %s; move the clock or wake the loop with onLoop",
			h.t.Name(), model.ObservationEventLimit, model.EventBudgetWindow))
	}
	return seq
}

// giveUp fails the test with msg, or hands msg to onStuck when set.
func (h *harness) giveUp(msg string) {
	h.t.Helper()
	if h.onStuck == nil {
		h.t.Fatal(msg)
	}
	h.onStuck(msg)
}

// ctx is the test's context without its end: a query under a context that can end costs two goroutines.
func (h *harness) ctx() context.Context { return context.WithoutCancel(h.t.Context()) }

func (h *harness) tx(fn func(ctx context.Context, tx *store.Tx) error) {
	h.t.Helper()
	if err := h.st.Transition(h.ctx(), func(ctx context.Context, tx *store.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		h.faults.ownWrite()
		return nil
	}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) addTask(task model.Task) {
	h.t.Helper()
	if task.Project == "" {
		task.Project = projAlpha
	}
	if task.Shape == "" {
		task.Shape = model.ShapePR
	}
	h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.CreateTask(ctx, task) })
}

func (h *harness) task(id model.TaskID) model.Task {
	h.t.Helper()
	task, err := h.st.Task(h.ctx(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return task
}

func (h *harness) runs(id model.TaskID) []model.Run {
	h.t.Helper()
	runs, err := h.st.Runs(h.ctx(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return runs
}

func (h *harness) run(id model.RunID) model.Run {
	h.t.Helper()
	run, err := h.st.Run(h.ctx(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return run
}

func (h *harness) timers(id model.TaskID) map[string]time.Time {
	h.t.Helper()
	all, err := h.st.ArmedTimers(h.ctx())
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[string]time.Time{}
	for _, tm := range all {
		if tm.TaskID == id {
			out[tm.Kind] = tm.DueAt
		}
	}
	return out
}

func (h *harness) runIn(id model.RunID, states ...model.RunState) func() bool {
	return func() bool {
		run, err := h.st.Run(h.ctx(), id)
		if err != nil {
			return false
		}
		for _, s := range states {
			if run.State == s {
				return true
			}
		}
		return false
	}
}

func (h *harness) taskIn(id model.TaskID, state model.TaskState) func() bool {
	return func() bool { return h.task(id).State == state }
}
