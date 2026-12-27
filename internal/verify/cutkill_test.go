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
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// remoteRunner fakes a step on a worker host: the local call ends with its context, as the ssh client does, while the
// step's process group keeps running on the host until the kill script names its group file.
type remoteRunner struct {
	mu      sync.Mutex
	started chan struct{}
	running map[string]bool // group file -> the group still runs on the host
	unnamed int             // steps run without a group file, which nothing can end on the host
	killed  int
	killErr error
}

// errKillCanceled is a kill whose context had ended: the ssh client would not even start.
var errKillCanceled = errors.New("kill started with an ended context")

func (h *remoteRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	h.mu.Lock()
	switch {
	case len(cmd.Argv) > 4 && cmd.Argv[2] == killScript:
		defer h.mu.Unlock()
		if ctx.Err() != nil {
			return runtime.Result{}, errKillCanceled
		}
		if h.killErr != nil {
			return runtime.Result{}, h.killErr
		}
		if h.running[cmd.Argv[4]] {
			delete(h.running, cmd.Argv[4])
			h.killed++
		}
		return runtime.Result{}, nil
	case len(cmd.Argv) > 4 && cmd.Argv[2] == cleanScript:
		h.mu.Unlock()
		return runtime.Result{}, nil
	case len(cmd.Argv) > 4 && cmd.Argv[2] == wrapScript:
		h.running[cmd.Argv[4]] = true
	default:
		h.unnamed++
	}
	h.mu.Unlock()
	close(h.started)
	<-ctx.Done()
	return runtime.Result{}, ctx.Err()
}

// see SCENARIOS RP-59: a drain cut ends the step on its host, not only the local call: watched or not, the step runs
// under the wrapper and the cut runs the kill script there before the drain's count ends.
func TestRP59CutKillsTheStepOnItsHost(t *testing.T) {
	for _, watched := range []bool{true, false} {
		name := "unwatched_push_tier"
		if watched {
			name = "watched_tier"
		}
		t.Run(name, func(t *testing.T) {
			runs := runsOf(map[model.RunID]string{flightRun: projAlpha})
			h := &remoteRunner{started: make(chan struct{}), running: map[string]bool{}}
			clk := clock.NewManual(time.Unix(0, 0))
			ds := drain.New().WithHoldLimit(clk, func() time.Duration { return time.Minute })
			s := newService(t, h, clk, runs, project(projAlpha, "", lint))
			s.d.InFlight = ds
			if watched {
				book := &endBook{ended: map[model.RunID]bool{}, checked: make(chan model.RunID, 1)}
				s.d.Ends = NewEnds(book.check, newBell().changed, s.Leases(), s.d.Log)
			}
			done := make(chan error, 1)
			go func() {
				_, err := s.Run(t.Context(), flightRun, testToken)
				done <- err
			}()
			<-h.started
			ds.Start()
			clk.Advance(time.Minute)
			if !ds.CutHold(clk.Now()) {
				t.Fatal("the hold was not cut")
			}
			if err := <-done; !errors.Is(err, drain.ErrInterrupted) {
				t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
			}
			<-ds.VerifyIdle()
			h.mu.Lock()
			defer h.mu.Unlock()
			if len(h.running) != 0 || h.unnamed != 0 || h.killed != 1 {
				t.Errorf("on the host: %d groups still run, %d steps without a group file, %d killed; want the one "+
					"step killed", len(h.running), h.unnamed, h.killed)
			}
		})
	}
}

// see SCENARIOS RP-59: a kill after a cut that fails is logged as the cut's, not as the end of a run, and the call
// still answers drain.ErrInterrupted.
func TestRP59CutKillFails(t *testing.T) {
	runs := runsOf(map[model.RunID]string{flightRun: projAlpha})
	h := &remoteRunner{started: make(chan struct{}), running: map[string]bool{}, killErr: errors.New("no git on the host")}
	clk := clock.NewManual(time.Unix(0, 0))
	ds := drain.New().WithHoldLimit(clk, func() time.Duration { return time.Minute })
	s := newService(t, h, clk, runs, project(projAlpha, "", lint))
	s.d.InFlight = ds
	logs := &lockedBuffer{}
	s.d.Log = slog.New(slog.NewTextHandler(logs, nil))
	done := make(chan error, 1)
	go func() {
		_, err := s.Run(t.Context(), flightRun, testToken)
		done <- err
	}()
	<-h.started
	ds.Start()
	clk.Advance(time.Minute)
	if !ds.CutHold(clk.Now()) {
		t.Fatal("the hold was not cut")
	}
	if err := <-done; !errors.Is(err, drain.ErrInterrupted) {
		t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
	}
	if got := logs.String(); !strings.Contains(got, CannotCutLog) || strings.Contains(got, CannotEndLog) {
		t.Errorf("log = %q; want %q and not %q", got, CannotCutLog, CannotEndLog)
	}
}
