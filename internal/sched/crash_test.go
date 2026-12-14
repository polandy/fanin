package sched

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// The crash driver's sizes (SCENARIOS RP-12).
const (
	crashSeedCount = 4
	crashSteps     = 40
	// Under -race, which slows the driver tenfold, one seed of fewer steps replays part 0 of crashParts; the coverage
	// run replays part 0 of every seed, and make test-crash replays each part in its own go test.
	crashRaceSeeds = 1
	crashRaceSteps = 12
	crashParts     = 4
	crashAll       = "all"
)

// The extra invariants a crash or fault replay checks after its last restart.
const (
	violationTwoMerges   = "more than one merge call for one PR head"
	violationTwoHooks    = "more than one hook run for one merge"
	violationTwoVerdicts = "more than one green verdict for one PR head"
)

var (
	crashFlag  = flag.String("sched.crash", "", "all: TestCrashOrder replays every seed of TestRandomOrder, not only the first 4")
	crashIndex = flag.Int("sched.write", 0, "replay only this write index of TestCrashOrder; 0 replays every index")
	crashPart  = flag.String("sched.part", "", fmt.Sprintf("k/n: TestCrashOrder replays the write indexes i with "+
		"(i-1)%%n == k; unset is 0/%d under -race or cover and every index otherwise", crashParts))
)

// knownCrashFailing are replays (seed/mode/write) that still break an invariant, each with why; it only shrinks.
var knownCrashFailing = map[string]string{}

// crashUnwind is the panic value settle unwinds to the driver with once the store crashed.
type crashUnwind struct{}

// faultState is the write hook of a replay: it numbers the writes of fanind, skipping the harness's own, and
// injects the fault at its index.
type faultState struct {
	inject func(n int, op string) error
	// own is set by harness.tx inside its transaction, so the hook skips that write.
	own       atomic.Bool
	mu        sync.Mutex
	ops       []string
	fired     string
	crashed   chan struct{}
	crashOnce sync.Once
	// inject sees no write before arm; base is the count of writes before it, so inject numbers from 1.
	armed bool
	base  int
}

func newFaultState(inject func(int, string) error) *faultState {
	return &faultState{inject: inject, crashed: make(chan struct{})}
}

func (f *faultState) hook(_ int, op string) error {
	if f.own.Swap(false) {
		return nil
	}
	f.mu.Lock()
	f.ops = append(f.ops, op)
	n, armed := len(f.ops)-f.base, f.armed
	f.mu.Unlock()
	if f.inject == nil || !armed {
		return nil
	}
	err := f.inject(n, op)
	if err == nil {
		return nil
	}
	f.mu.Lock()
	if f.fired == "" {
		f.fired = fmt.Sprintf("write %d (%s)", n, op)
	}
	f.mu.Unlock()
	if errors.Is(err, storetest.ErrCrash) {
		f.crashOnce.Do(func() { close(f.crashed) })
	}
	return err
}

// arm numbers the writes from here on: the next one is write 1.
func (f *faultState) arm() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.armed, f.base = true, len(f.ops)
}

func (f *faultState) ownWrite() {
	if f != nil {
		f.own.Store(true)
	}
}

func (f *faultState) crashCh() <-chan struct{} {
	if f == nil {
		return nil
	}
	return f.crashed
}

func (f *faultState) crashedNow() bool {
	select {
	case <-f.crashCh():
		return true
	default:
		return false
	}
}

// exitedOn reports whether Run ended on an injected write, which the driver treats as a crash of fanind.
func (f *faultState) exitedOn(err error) bool {
	if f == nil || !injected(err) {
		return false
	}
	f.crashOnce.Do(func() { close(f.crashed) })
	return true
}

func injected(err error) bool {
	return errors.Is(err, storetest.ErrCrash) || errors.Is(err, errInjectedWrite)
}

func (f *faultState) unwindOnCrash() {
	if f.crashedNow() {
		panic(crashUnwind{})
	}
}

func (f *faultState) firedAt() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fired
}

// writes are the ops of the writes since arm.
func (f *faultState) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ops[f.base:])
}

// retryHeld moves the clock past RetryAfter while a failed step held the loop or a project at its latest wait.
func (f *faultState) retryHeld(h *harness) {
	if f != nil && h.held.Load() {
		h.clk.Advance(RetryAfter)
	}
}

// drain waits, bounded only by the test timeout, until the goroutines of a stopped scheduler have ended, so none of them acts after a restart.
func (h *harness) drain() {
	h.t.Helper()
	for h.s.background.Load() != 0 {
		runtime.Gosched()
	}
}

// guard runs fn and, when the store crashed inside it, stops the scheduler and starts a fresh one on the same file
// with set applied to its runtime; it reports whether that happened.
func (h *harness) guard(fn func(), set func(*fakeRuntime)) (crashed bool) {
	h.t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		if _, ok := r.(crashUnwind); !ok {
			panic(r)
		}
		h.crashRestart(set)
		crashed = true
	}()
	fn()
	return false
}

// crashRestart is the restart path after a crash: no further write, the same database file, a fresh scheduler.
func (h *harness) crashRestart(set func(*fakeRuntime)) {
	h.faults, h.storeOpts = nil, nil
	if err := h.endLoop(); err != nil && !injected(err) && !errors.Is(err, context.Canceled) {
		h.t.Errorf("Run after the crash = %v, want nil, the injected fault or the cancel", err)
	}
	h.cancel = nil
	h.drain()
	// The crashed step logged what its lost write never did; timerProgress starts over.
	h.snap = nil
	h.restartWith(set)
}

// guard is harness.guard for the order driver: a restart takes a fresh owner service and report service.
func (d *orderDriver) guard(fn func()) {
	d.r.t.Helper()
	if d.r.guard(fn, func(*fakeRuntime) { d.svc = d.r.withOwner() }) {
		d.rep = report.New(d.r.st, d.r.clk, slog.New(slog.DiscardHandler))
		d.trace = append(d.trace, "crash at "+d.faults.firedAt()+": restart")
	}
}

// runFaulted replays seed for steps steps with inject on fanind's writes (nil only counts them), restarts once more
// at the end and checks the extra invariants.
func runFaulted(t *testing.T, seed uint64, steps int, inject func(int, string) error) *orderDriver {
	t.Helper()
	d := newOrderDriver(t, seed)
	d.faults = newFaultState(inject)
	d.faults.arm()
	d.r.faults, d.r.storeOpts = d.faults, []store.Option{store.WithWriteHook(d.faults.hook)}
	d.r.reopen()
	d.svc = d.r.withOwner()
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("seed %d, fault at %s\n%s", seed, d.faults.firedAt(), strings.Join(d.trace, "\n"))
		}
	})
	d.guard(d.r.start)
	d.rep = report.New(d.r.st, d.r.clk, slog.New(slog.DiscardHandler))
	for i := range steps {
		d.guard(func() { d.step(i) })
	}
	d.guard(func() {
		d.trace = append(d.trace, d.restart(0, 0))
		d.settle()
	})
	d.checkOnce()
	return d
}

// checkOnce reports the extra invariants: one merge call per PR head, one hook run per merge, one green verdict
// per PR head.
func (d *orderDriver) checkOnce() {
	d.w.mu.Lock()
	for key, n := range d.w.merged {
		if n > 1 {
			d.violation(fmt.Sprintf("%s: %s (%d)", key, violationTwoMerges, n))
		}
	}
	d.w.mu.Unlock()
	merges, hooks := map[string]int{}, map[string]int{}
	for _, line := range d.r.log.all() {
		if pr, ok := strings.CutPrefix(line, "merge #"); ok {
			merges[pr]++
		} else if pr, ok := strings.CutPrefix(line, "hook #"); ok {
			hooks[pr]++
		}
	}
	for pr, n := range hooks {
		if n > merges[pr] {
			d.violation(fmt.Sprintf("#%s: %s (%d hooks, %d merges)", pr, violationTwoHooks, n, merges[pr]))
		}
	}
	verdicts := map[string]int{}
	evs, err := d.r.st.EventsAfter(d.r.t.Context(), 0, 1<<20)
	if err != nil {
		d.r.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Type != model.EventGateVerdict {
			continue
		}
		if v, err := model.GateVerdictOf(ev); err == nil && v.State == model.VerdictGreen {
			verdicts[fmt.Sprintf("#%d@%s", v.PR, v.Head)]++
		}
	}
	for key, n := range verdicts {
		if n > 1 {
			d.violation(fmt.Sprintf("%s: %s (%d)", key, violationTwoVerdicts, n))
		}
	}
}

// crashSeeds are the seeds TestCrashOrder replays: the first crashSeedCount, every one with -sched.crash=all.
func crashSeeds(t *testing.T) []uint64 {
	t.Helper()
	switch *crashFlag {
	case "":
	case crashAll:
		return orderSeeds()
	default:
		t.Fatalf("-sched.crash=%q; give %q or leave it unset", *crashFlag, crashAll)
	}
	if *orderSeedFlag != "" {
		seed, err := strconv.ParseUint(*orderSeedFlag, 10, 64)
		if err != nil {
			t.Fatalf("-sched.seed=%q: %v; give a decimal seed", *orderSeedFlag, err)
		}
		return []uint64{seed}
	}
	if raceDetector {
		return orderSeeds()[:crashRaceSeeds]
	}
	return orderSeeds()[:crashSeedCount]
}

// crashPartition is the part k of n write indexes TestCrashOrder replays.
func crashPartition(t *testing.T) (k, n int) {
	t.Helper()
	if *crashPart == "" {
		if (raceDetector || testing.CoverMode() != "") && *crashFlag == "" {
			return 0, crashParts
		}
		return 0, 1
	}
	k, n, err := parsePart(*crashPart)
	if err != nil {
		t.Fatal(err)
	}
	return k, n
}

// parsePart reads the k/n of -sched.part.
func parsePart(s string) (k, n int, err error) {
	ks, ns, ok := strings.Cut(s, "/")
	k, kerr := strconv.Atoi(ks)
	n, nerr := strconv.Atoi(ns)
	if !ok || kerr != nil || nerr != nil || n < 1 || k < 0 || k >= n {
		return 0, 0, fmt.Errorf("%w: -sched.part=%q; give k/n with 0 <= k < n, e.g. 0/%d", errBadPart, s, crashParts)
	}
	return k, n, nil
}

// replayed reports whether TestCrashOrder replays write index n in part k of parts.
func replayed(n, k, parts int) bool {
	if *crashIndex > 0 {
		return n == *crashIndex
	}
	return (n-1)%parts == k
}

// crashLength is the number of steps each TestCrashOrder replay drives.
func crashLength() int {
	if *orderStepsFlag > 0 {
		return *orderStepsFlag
	}
	if raceDetector {
		return crashRaceSteps
	}
	return crashSteps
}

// replayModes are the two faults injected at each write index.
var replayModes = []struct {
	name   string
	inject func(n int) func(int, string) error
}{
	{"crash", storetest.CrashAt},
	{"fault", func(n int) func(int, string) error { return storetest.FailAt(n, errInjectedWrite) }},
}

var errInjectedWrite = errors.New("injected write fault")

var errBadPart = errors.New("bad crash replay part")

// see SCENARIOS RP-12
func TestCrashOrder(t *testing.T) {
	parallel(t)
	steps := crashLength()
	part, parts := crashPartition(t)
	for _, seed := range crashSeeds(t) {
		t.Run(fmt.Sprintf("RP-12_seed_%d", seed), func(t *testing.T) {
			rec := runFaulted(t, seed, steps, nil)
			if found := rec.violations(); len(found) > 0 {
				t.Fatalf("the recorded run of seed %d broke the invariants:\n%s", seed, strings.Join(found, "\n"))
			}
			writes := rec.faults.writes()
			for n := 1; n <= len(writes); n++ {
				if !replayed(n, part, parts) {
					continue
				}
				for _, mode := range replayModes {
					// RP-39 covers a failed counter write; its fault replay only adds run time
					if mode.name == "fault" && writes[n-1] == "BumpEventAttempt" {
						continue
					}
					t.Run(fmt.Sprintf("%s_at_%d", mode.name, n), func(t *testing.T) {
						d := runFaulted(t, seed, steps, mode.inject(n))
						key := fmt.Sprintf("%d/%s/%d", seed, mode.name, n)
						if err := judgeReplay(knownCrashFailing, key, d.violations()); err != nil {
							t.Errorf("%v\nreplay: go test ./internal/sched -run 'TestCrashOrder$/RP-12_seed_%d$/%s_at_%d$' -sched.seed=%d -sched.crash=%s -sched.write=%d",
								err, seed, mode.name, n, seed, crashAll, n)
						}
					})
				}
			}
		})
	}
}

// judgeReplay is judgeSeed for one replay key.
func judgeReplay(known map[string]string, key string, found []string) error {
	why, listed := known[key]
	switch {
	case listed && len(found) == 0:
		return fmt.Errorf("replay %s passes now but knownCrashFailing lists it (%s): remove it from the list", key, why)
	case !listed && len(found) > 0:
		return fmt.Errorf("replay %s broke the scheduler invariants:\n%s", key, strings.Join(found, "\n"))
	}
	return nil
}
