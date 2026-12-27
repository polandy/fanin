package verify

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// remoteRunner fakes a step on a worker host: the local call ends with its context, as the ssh client does, while the
// step's process group keeps running on the host until the kill script names its group file. It keeps the step's
// group file and cancel marker as the scripts would.
type remoteRunner struct {
	mu       sync.Mutex
	started  chan struct{}
	running  map[string]bool // group file -> the group still runs on the host
	files    map[string]bool // group files and cancel markers in the worktree's git dir
	unnamed  int             // steps run without a group file, which nothing can end on the host
	killed   int
	kills    chan struct{} // one value per kill call
	killErr  error
	late     bool     // the wrapper starts only when the test calls startWrapper
	wrappers []string // group file, cancel marker of each late wrapper
}

func newRemoteRunner() *remoteRunner {
	return &remoteRunner{started: make(chan struct{}), running: map[string]bool{}, files: map[string]bool{},
		kills: make(chan struct{}, 8)}
}

// errKillCanceled is a kill whose context had ended: the ssh client would not even start.
var errKillCanceled = errors.New("kill started with an ended context")

func (h *remoteRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	h.mu.Lock()
	switch {
	case len(cmd.Argv) > 5 && cmd.Argv[2] == killScript:
		defer h.mu.Unlock()
		defer func() { h.kills <- struct{}{} }()
		return runtime.Result{}, h.kill(ctx, cmd.Argv[4], cmd.Argv[5])
	case len(cmd.Argv) > 5 && cmd.Argv[2] == cleanScript:
		delete(h.files, cmd.Argv[4])
		delete(h.files, cmd.Argv[5])
		h.mu.Unlock()
		return runtime.Result{}, nil
	case len(cmd.Argv) > 5 && cmd.Argv[2] == wrapScript && h.late:
		h.wrappers = append(h.wrappers, cmd.Argv[4], cmd.Argv[5])
	case len(cmd.Argv) > 5 && cmd.Argv[2] == wrapScript:
		h.running[cmd.Argv[4]], h.files[cmd.Argv[4]] = true, true
	default:
		h.unnamed++
	}
	h.mu.Unlock()
	close(h.started)
	<-ctx.Done()
	return runtime.Result{}, ctx.Err()
}

// kill is the kill script: it leaves the marker, ends a running group and removes both files, and answers
// killNoGroup without a group file.
func (h *remoteRunner) kill(ctx context.Context, group, cancel string) error {
	if ctx.Err() != nil {
		return errKillCanceled
	}
	if h.killErr != nil {
		return h.killErr
	}
	h.files[cancel] = true
	if !h.files[group] {
		return &runtime.ExitError{Code: killNoGroup}
	}
	if h.running[group] {
		delete(h.running, group)
		h.killed++
	}
	delete(h.files, group)
	delete(h.files, cancel)
	return nil
}

// startWrapper starts the late wrapper on the host and reports whether it ran its step: a marker stops it.
func (h *remoteRunner) startWrapper() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	group, cancel := h.wrappers[0], h.wrappers[1]
	if h.files[cancel] {
		delete(h.files, cancel)
		return false
	}
	h.running[group], h.files[group] = true, true
	return true
}

// cutRig is a service of project alpha on the fake host with a drain whose hold limit is a minute.
type cutRig struct {
	s    *Service
	h    *remoteRunner
	clk  *signalClock
	ds   *drain.State
	logs *lockedBuffer
}

func newCutRig(t *testing.T, h *remoteRunner, step config.VerifyStep) *cutRig {
	t.Helper()
	clk := &signalClock{Manual: clock.NewManual(time.Unix(0, 0)), armed: make(chan time.Duration, 8)}
	r := &cutRig{h: h, clk: clk, ds: drain.New().WithHoldLimit(clk.Manual, func() time.Duration { return time.Minute }),
		logs: &lockedBuffer{}}
	r.s = newService(t, h, clk, runsOf(map[model.RunID]string{flightRun: projAlpha}), project(projAlpha, "", step))
	r.s.d.InFlight = r.ds
	r.s.d.Log = slog.New(slog.NewTextHandler(r.logs, nil))
	stop := make(chan struct{})
	r.s.d.Stop = stop
	t.Cleanup(func() { close(stop) })
	return r
}

// cut runs the tier, cuts the hold once the step started and returns the call's error.
func (r *cutRig) cut(t *testing.T) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := r.s.Run(context.Background(), flightRun, testToken)
		done <- err
	}()
	<-r.h.started
	r.ds.Start()
	r.clk.Manual.Advance(time.Minute)
	if !r.ds.CutHold(r.clk.Now()) {
		t.Fatal("the hold was not cut")
	}
	err := <-done
	<-r.ds.VerifyIdle()
	return err
}

// see SCENARIOS RP-59: a drain cut ends the step on its host, not only the local call: watched or not, the step runs
// under the wrapper and the cut runs the kill script there before the drain's count ends; the kill leaves no file.
func TestRP59CutKillsTheStepOnItsHost(t *testing.T) {
	for _, watched := range []bool{true, false} {
		name := "unwatched_push_tier"
		if watched {
			name = "watched_tier"
		}
		t.Run(name, func(t *testing.T) {
			r := newCutRig(t, newRemoteRunner(), lint)
			if watched {
				book := &endBook{ended: map[model.RunID]bool{}, checked: make(chan model.RunID, 1)}
				r.s.d.Ends = NewEnds(book.check, newBell().changed, r.s.Leases(), r.s.d.Log)
			}
			if err := r.cut(t); !errors.Is(err, drain.ErrInterrupted) {
				t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
			}
			r.h.mu.Lock()
			defer r.h.mu.Unlock()
			if len(r.h.running) != 0 || r.h.unnamed != 0 || r.h.killed != 1 || len(r.h.files) != 0 {
				t.Errorf("on the host: %d groups still run, %d steps without a group file, %d killed, files %v; want "+
					"the one step killed and no file left", len(r.h.running), r.h.unnamed, r.h.killed, r.h.files)
			}
			if strings.Contains(r.logs.String(), CannotCutLog) {
				t.Errorf("log = %q, want no failed kill", r.logs.String())
			}
		})
	}
}

// see SCENARIOS RP-59: a kill after a cut that fails is unknown, not a step gone: the call answers
// drain.ErrInterrupted and the drain goes on, but the host lease stays held and the group file stays until a repeated
// kill confirms the group gone; the failure is logged as the cut's, not as the end of a run.
func TestRP59CutKillFailsKeepsTheLease(t *testing.T) {
	h := newRemoteRunner()
	h.killErr = errors.New("ssh: connection reset")
	r := newCutRig(t, h, unit)
	if err := r.cut(t); !errors.Is(err, drain.ErrInterrupted) {
		t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
	}
	if got := r.logs.String(); !strings.Contains(got, CannotCutLog) || strings.Contains(got, CannotEndLog) {
		t.Errorf("log = %q; want %q and not %q", got, CannotCutLog, CannotEndLog)
	}
	<-h.kills
	retry := <-r.clk.armed
	if _, err := r.s.d.Leases.Take(t.Context(), r.clk, "", "second", 0); !errors.Is(err, ErrBusy) {
		t.Fatalf("Take after the failed kill = %v, want ErrBusy: no second heavy step while the first may run", err)
	}
	h.mu.Lock()
	kept := len(h.files) == 1 && len(h.running) == 1
	h.killErr = nil
	h.mu.Unlock()
	if !kept {
		t.Errorf("files %v, running %v; want the group file kept for a repeated kill", h.files, h.running)
	}
	r.clk.Manual.Advance(retry)
	<-h.kills
	next, err := r.s.d.Leases.Take(t.Context(), r.clk, "", "next", testTimeout)
	if err != nil {
		t.Fatalf("Take after the confirmed kill = %v, want the lease", err)
	}
	next()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.files) != 0 || len(h.running) != 0 || h.killed != 1 {
		t.Errorf("files %v, running %v, killed %d; want the group ended and no file left", h.files, h.running, h.killed)
	}
}

// see SCENARIOS RP-59: a cut while the step is just starting finds no group file; the cancel marker stays, so the
// wrapper that starts afterwards removes it and never runs the step.
func TestRP59LateWrapperAfterACutNeverRuns(t *testing.T) {
	h := newRemoteRunner()
	h.late = true
	r := newCutRig(t, h, unit)
	if err := r.cut(t); !errors.Is(err, drain.ErrInterrupted) {
		t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
	}
	if h.startWrapper() {
		t.Fatal("the wrapper started after the cut ran its step")
	}
	if len(h.files) != 0 || strings.Contains(r.logs.String(), CannotCutLog) {
		t.Errorf("files %v, log %q; want the marker gone with the wrapper and no failed kill", h.files, r.logs.String())
	}
	next, err := r.s.d.Leases.Take(t.Context(), r.clk, "", "next", 0)
	if err != nil {
		t.Fatalf("Take after the cut = %v, want the free lease", err)
	}
	next()
}
