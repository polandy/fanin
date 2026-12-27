package sched

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime"
)

// fakeRuntime records every start and observe; each observed agent gets a channel the test feeds.
type fakeRuntime struct {
	mu         sync.Mutex
	specs      []runtime.RunSpec
	observed   []runtime.RunHandle
	startErr   error
	observeErr error
	promptErr  error
	// promptErrs fails the prompts of single agents.
	promptErrs map[string]error
	stopErr    error
	pressErr   error
	typeErr    error
	// blocked are the agents in a dialog: like herdr, they refuse prompts and take only keys and typed text.
	blocked map[string]bool
	// prompts are the texts sent per agent, presses the keys, typed the typed texts; stopped are the stopped agents.
	prompts map[string][]string
	presses map[string][]string
	typed   map[string][]string
	stopped []string
	// block makes Start wait for its ctx; hold, when set, makes Start wait until it is closed.
	block bool
	hold  chan struct{}
	// stopHold, when set, makes Stop wait until it is closed.
	stopHold chan struct{}
	feeds    map[string]chan runtime.RunEvent
	// inFlight counts the events and feed ends a test handed over (feedEvent, closeFeed) that the loop has not
	// applied yet; applied is the scheduler's count of applied ones, nil outside a harness; ended marks relayed ends.
	inFlight atomic.Int64
	applied  atomic.Pointer[atomic.Int64]
	ended    map[string]bool
	// nudge, set by the harness, fires at each loop wait and at each event that leaves flight.
	nudge *broadcast
	// startSig gets one token per Start call, so a test can wait for a spawn the loop does not wake for.
	startSig chan struct{}
}

func newFakeRuntime() *fakeRuntime {
	return &fakeRuntime{startSig: make(chan struct{}, 64), feeds: map[string]chan runtime.RunEvent{}, prompts: map[string][]string{},
		presses: map[string][]string{}, typed: map[string][]string{}, blocked: map[string]bool{}, ended: map[string]bool{}}
}

func (f *fakeRuntime) Start(ctx context.Context, spec runtime.RunSpec) (runtime.RunHandle, error) {
	offLoop("Runtime.Start")
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	block, hold := f.block, f.hold
	f.mu.Unlock()
	select {
	case f.startSig <- struct{}{}:
	default:
	}
	if hold != nil {
		<-hold
	}
	if block {
		<-ctx.Done()
		return runtime.RunHandle{}, ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return runtime.RunHandle{}, f.startErr
	}
	return runtime.RunHandle{TaskID: spec.TaskID, RunID: spec.RunID, Project: spec.Project, Agent: spec.Agent,
		Workspace: "ws-" + spec.Project, Tab: "tab-" + spec.Agent, Pane: "pane-" + spec.Agent, Runtime: spec.Runtime}, nil
}

func (f *fakeRuntime) Prompt(_ context.Context, h runtime.RunHandle, text string) error {
	offLoop("Runtime.Prompt")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.blocked[h.Agent] {
		return fmt.Errorf("%w: %s is blocked and requires interactive input", runtime.ErrPromptRefused, h.Agent)
	}
	f.prompts[h.Agent] = append(f.prompts[h.Agent], text)
	if err := f.promptErrs[h.Agent]; err != nil {
		return err
	}
	return f.promptErr
}

func (f *fakeRuntime) Press(_ context.Context, h runtime.RunHandle, key string) error {
	offLoop("Runtime.Press")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pressErr != nil {
		return f.pressErr
	}
	f.presses[h.Agent] = append(f.presses[h.Agent], key)
	return nil
}

func (f *fakeRuntime) Type(_ context.Context, h runtime.RunHandle, text string) error {
	offLoop("Runtime.Type")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.typeErr != nil {
		return f.typeErr
	}
	f.typed[h.Agent] = append(f.typed[h.Agent], text)
	delete(f.blocked, h.Agent)
	return nil
}

func (f *fakeRuntime) typedTexts(agent string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.typed[agent]...)
}

func (f *fakeRuntime) inDialog(agent string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blocked[agent] = true
}

func (f *fakeRuntime) pressed(agent string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.presses[agent]...)
}

func (f *fakeRuntime) Stop(_ context.Context, h runtime.RunHandle) error {
	offLoop("Runtime.Stop")
	f.mu.Lock()
	hold := f.stopHold
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, h.Agent)
	return f.stopErr
}

func (f *fakeRuntime) sent(agent string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.prompts[agent]...)
}

func (f *fakeRuntime) stops() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.stopped...)
}

func (f *fakeRuntime) Observe(ctx context.Context, h runtime.RunHandle) (<-chan runtime.RunEvent, error) {
	offLoop("Runtime.Observe")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.observed = append(f.observed, h)
	if f.observeErr != nil {
		return nil, f.observeErr
	}
	in := f.feed(h.Agent)
	out := make(chan runtime.RunEvent)
	go func() {
		for {
			select {
			case ev, ok := <-in:
				if !ok {
					f.mu.Lock()
					first := !f.ended[h.Agent]
					f.ended[h.Agent] = true
					f.mu.Unlock()
					before := f.appliedNow()
					close(out)
					if first {
						f.landed(ctx, before)
					}
					return
				}
				if ctx.Err() != nil { // the select may take ev after a stop; it belongs to the next observer
					go func() { in <- ev }()
					close(out)
					return
				}
				before := f.appliedNow()
				select {
				case out <- ev:
					f.landed(ctx, before)
				case <-ctx.Done():
					f.landed(ctx, before)
					close(out)
					return
				}
			case <-ctx.Done():
				close(out)
				return
			}
		}
	}()
	return out, nil
}

// appliedNow is the scheduler's count of applied runtime events, zero outside a harness.
func (f *fakeRuntime) appliedNow() int64 {
	if a := f.applied.Load(); a != nil {
		return a.Load()
	}
	return 0
}

// landed waits until the loop applied one more runtime event than before or ctx ended, then counts one handed-over
// event or end as no longer in flight.
func (f *fakeRuntime) landed(ctx context.Context, before int64) {
	a := f.applied.Load()
	if a == nil {
		return
	}
	for {
		at := f.nudge.wait() // before the look: the loop counts an applied event before its next wait
		if a.Load() > before || ctx.Err() != nil {
			break
		}
		select {
		case <-at:
		case <-ctx.Done():
		}
	}
	f.inFlight.Add(-1)
	f.nudge.post()
}

func (f *fakeRuntime) feed(agent string) chan runtime.RunEvent {
	if f.feeds[agent] == nil {
		f.feeds[agent] = make(chan runtime.RunEvent)
	}
	return f.feeds[agent]
}

func (f *fakeRuntime) starts() []runtime.RunSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runtime.RunSpec(nil), f.specs...)
}

func (f *fakeRuntime) observes() []runtime.RunHandle {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runtime.RunHandle(nil), f.observed...)
}

// fakePicker answers every pick with res and err and records the requests.
type fakePicker struct {
	mu   sync.Mutex
	reqs []pick.Request
	res  pick.Result
	err  error
	// block makes Pick wait for its ctx.
	block bool
	// during, when set, runs inside Pick.
	during func()
}

func (f *fakePicker) Pick(ctx context.Context, req pick.Request) (pick.Result, error) {
	offLoop("Picker.Pick")
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	res, err, block, during := f.res, f.err, f.block, f.during
	f.mu.Unlock()
	if during != nil {
		during()
	}
	if block {
		<-ctx.Done()
		return pick.Result{}, ctx.Err()
	}
	return res, err
}

func (f *fakePicker) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

// fakeUnpushed answers every scan with commits and err and records the branches asked for.
type fakeUnpushed struct {
	mu       sync.Mutex
	commits  []string
	err      error
	branches []string
	hosts    []string // the project's host of each call
}

func (f *fakeUnpushed) Unpushed(_ context.Context, p config.Project, branch string) ([]string, error) {
	offLoop("Unpushed.Unpushed")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.branches, f.hosts = append(f.branches, branch), append(f.hosts, p.Host)
	return f.commits, f.err
}

func (f *fakeUnpushed) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.branches...)
}

// syncBuffer is a log sink the loop and its goroutines write concurrently; on, when set, sees every line.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	on  func(line string)
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.on != nil {
		b.on(string(p))
	}
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// size is the total written.
func (b *syncBuffer) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

// since returns what was written after the first n bytes, and the total written.
func (b *syncBuffer) since(n int) (string, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf.Bytes()[n:]), b.buf.Len()
}

// fakeBusy answers a fixed busy signal and counts its reads.
type fakeBusy struct {
	mu     sync.Mutex
	signal BusySignal
	err    error
	reads  int
}

func (f *fakeBusy) set(sig BusySignal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signal = sig
}

func (f *fakeBusy) Busy(_ context.Context, _ model.Run) (BusySignal, error) {
	offLoop("Busy.Busy")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.signal, f.err
}
