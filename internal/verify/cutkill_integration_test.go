//go:build integration

package verify

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/runtime/sshexec"
)

// cutFakeSSH runs the remote line in a session of its own, as sshd without a terminal does: killing the local client
// leaves the remote command running.
const cutFakeSSH = `#!/bin/sh
while [ "$1" = -o ]; do shift 2; done
shift
[ "$1" = -- ] && shift
setsid sh -c "$1" </dev/null >/dev/null 2>&1 &
wait $!
`

const cutHost = "w1"

// sshService is a service whose project alpha runs heavy step on host w1 through sshexec and fakeSSH, in the
// git worktree tree.
func sshService(t *testing.T, clk clock.Clock, tree string, step config.VerifyStep, fakeSSH string) *Service {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, sshexec.Program), []byte(fakeSSH), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := sshexec.New(exec.Runner{}, sshexec.Config{Name: cutHost, Address: cutHost})
	s, err := New(Deps{Config: config.Config{Projects: []config.Project{project(projAlpha, cutHost, step)}},
		Runs: runsOf(map[model.RunID]string{flightRun: projAlpha}), Runner: r, Clock: clk, Leases: NewLeases(),
		OnHost: onHost, Hosts: func(string) (runtime.Runner, error) { return r, nil },
		Tree: func(context.Context, config.Project, model.Task, string) (string, bool, error) {
			return tree, true, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestRP59CutEndsTheRemoteStep covers SCENARIOS RP-59 with real processes on a fake worker host: a cut ends the step
// on the host before the call returns and the lease is free; after a cancel the repeated step is the only one alive.
func TestRP59CutEndsTheRemoteStep(t *testing.T) {
	tree := gitTree(t)
	hold := filepath.Join(tree, "hold")
	if err := syscall.Mkfifo(hold, 0o600); err != nil {
		t.Fatal(err)
	}
	// the step's process keeps the fifo open for writing until it is gone; the reader sees EOF only then
	step := config.VerifyStep{Name: stepTest, Run: "exec sleep 600 > " + hold, Heavy: true}
	clk := clock.NewManual(time.Unix(0, 0))
	ds := drain.New().WithHoldLimit(clk, func() time.Duration { return time.Minute })
	s := sshService(t, clk, tree, step, cutFakeSSH)
	s.d.InFlight = ds

	cutOne := func(t *testing.T) {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			_, err := s.Run(context.Background(), flightRun, testToken)
			done <- err
		}()
		alive, err := os.Open(hold)
		if err != nil {
			t.Fatal(err)
		}
		defer alive.Close()
		ds.Start()
		clk.Advance(time.Minute)
		if !ds.CutHold(clk.Now()) {
			t.Fatal("the hold was not cut")
		}
		if err := <-done; !errors.Is(err, drain.ErrInterrupted) {
			t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
		}
		if _, err := io.ReadAll(alive); err != nil {
			t.Fatalf("read the step's fifo = %v, want EOF once the step is gone", err)
		}
		next, err := s.d.Leases.Take(t.Context(), clk, cutHost, "next", 0)
		if err != nil {
			t.Fatalf("Take after the cut = %v, want the free lease", err)
		}
		next()
	}
	t.Run("RP-59_a_cut_ends_the_step_on_the_host", cutOne)
	t.Run("RP-59_after_a_cancel_the_repeated_step_is_the_only_one", func(t *testing.T) {
		if _, err := ds.Cancel(); err != nil {
			t.Fatal(err)
		}
		// the first step's writer is gone (EOF above), so the fifo's only writer now is the repeated step
		cutOne(t)
	})
}

// TestRP59CutOfALocalStepLogsNoFailedKill covers SCENARIOS RP-59 with a local step: the runner already ended the
// step's group with the cut, so the kill finds the group gone, which counts as ended, and logs nothing.
func TestRP59CutOfALocalStepLogsNoFailedKill(t *testing.T) {
	tree := gitTree(t)
	hold := filepath.Join(tree, "hold")
	if err := syscall.Mkfifo(hold, 0o600); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewManual(time.Unix(0, 0))
	ds := drain.New().WithHoldLimit(clk, func() time.Duration { return time.Minute })
	r := exec.Runner{}
	step := config.VerifyStep{Name: stepTest, Run: "exec sleep 600 > " + hold, Heavy: true}
	s, err := New(Deps{Config: config.Config{Projects: []config.Project{project(projAlpha, config.HostLocal, step)}},
		Runs: runsOf(map[model.RunID]string{flightRun: projAlpha}), Runner: r, Clock: clk, Leases: NewLeases(),
		OnHost: onHost, Hosts: func(string) (runtime.Runner, error) { return r, nil },
		Tree: func(context.Context, config.Project, model.Task, string) (string, bool, error) {
			return tree, true, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	logs := &lockedBuffer{}
	s.d.Log, s.d.InFlight = slog.New(slog.NewTextHandler(logs, nil)), ds
	done := make(chan error, 1)
	go func() {
		_, err := s.Run(context.Background(), flightRun, testToken)
		done <- err
	}()
	alive, err := os.Open(hold)
	if err != nil {
		t.Fatal(err)
	}
	defer alive.Close()
	ds.Start()
	clk.Advance(time.Minute)
	if !ds.CutHold(clk.Now()) {
		t.Fatal("the hold was not cut")
	}
	if err := <-done; !errors.Is(err, drain.ErrInterrupted) {
		t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
	}
	if _, err := io.ReadAll(alive); err != nil {
		t.Fatalf("read the step's fifo = %v, want EOF once the step is gone", err)
	}
	if got := logs.String(); strings.Contains(got, CannotCutLog) {
		t.Errorf("log = %q, want no failed kill for a group the runner already ended", got)
	}
	next, err := s.d.Leases.Take(t.Context(), clk, config.HostLocal, "next", 0)
	if err != nil {
		t.Fatalf("Take after the cut = %v, want the free lease", err)
	}
	next()
}

// refusingKillSSH is cutFakeSSH that refuses the kill script with ssh's exit 255, after it wrote a line into the fifo
// named by $FANIN_TEST_KILLED, so the test sees the kill tried.
const refusingKillSSH = `#!/bin/sh
while [ "$1" = -o ]; do shift 2; done
shift
[ "$1" = -- ] && shift
case $1 in *"kill -KILL"*) echo refused > "$FANIN_TEST_KILLED"; exit 255;; esac
setsid sh -c "$1" </dev/null >/dev/null 2>&1 &
wait $!
`

// TestRP59FailedRemoteKillKeepsTheCall covers SCENARIOS RP-59 with real processes on a fake worker host whose kill
// fails: the call stays in flight and the lease held until the step's command returned by itself.
func TestRP59FailedRemoteKillKeepsTheCall(t *testing.T) {
	tree := gitTree(t)
	hold, gate, killed := filepath.Join(tree, "hold"), filepath.Join(tree, "gate"), filepath.Join(tree, "killed")
	for _, f := range []string{hold, gate, killed} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FANIN_TEST_KILLED", killed)
	// the step writes into hold until gate is closed by the test
	step := config.VerifyStep{Name: stepTest, Run: "cat " + gate + " > " + hold, Heavy: true}
	clk := clock.NewManual(time.Unix(0, 0))
	ds := drain.New().WithHoldLimit(clk, func() time.Duration { return time.Minute })
	s := sshService(t, clk, tree, step, refusingKillSSH)
	logs := &lockedBuffer{}
	s.d.Log, s.d.InFlight = slog.New(slog.NewTextHandler(logs, nil)), ds
	done := make(chan error, 1)
	go func() {
		_, err := s.Run(context.Background(), flightRun, testToken)
		done <- err
	}()
	alive, err := os.Open(hold)
	if err != nil {
		t.Fatal(err)
	}
	defer alive.Close()
	ds.Start()
	clk.Advance(time.Minute)
	if !ds.CutHold(clk.Now()) {
		t.Fatal("the hold was not cut")
	}
	if _, err := os.ReadFile(killed); err != nil {
		t.Fatalf("wait for the refused kill: %v", err)
	}
	select {
	case err := <-done:
		t.Fatalf("Run = %v after the failed kill, want it in flight", err)
	default:
	}
	var busy *BusyError
	if _, err := s.d.Leases.Take(t.Context(), clk, cutHost, "other", 0); !errors.As(err, &busy) {
		t.Errorf("Take for another owner = %v, want busy", err)
	}
	w, err := os.OpenFile(gate, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, drain.ErrInterrupted) {
		t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
	}
	if _, err := io.ReadAll(alive); err != nil {
		t.Fatalf("read the step's fifo = %v, want EOF", err)
	}
	if got := logs.String(); !strings.Contains(got, CannotCutLog) {
		t.Errorf("log = %q, want %q", got, CannotCutLog)
	}
	next, err := s.d.Leases.Take(t.Context(), clk, cutHost, "next", 0)
	if err != nil {
		t.Fatalf("Take after the step returned = %v, want the free lease", err)
	}
	next()
}

