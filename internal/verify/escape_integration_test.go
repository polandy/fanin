//go:build integration

package verify

import (
	"context"
	"errors"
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

// heldFakeSSH is cutFakeSSH that keeps the remote line's output on the client's own output, as a step whose output
// fanind reads.
const heldFakeSSH = `#!/bin/sh
while [ "$1" = -o ]; do shift 2; done
shift
[ "$1" = -- ] && shift
setsid sh -c "$1" </dev/null &
wait $!
`

// holdWriter is a fifo the step's processes keep open for writing; the test's reader tells whether one is alive.
type holdWriter struct{ fd int }

// openHold waits until a process of the step opened fifo for writing and returns the reader.
func openHold(t *testing.T, fifo string) holdWriter {
	t.Helper()
	f, err := os.Open(fifo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	fd := int(f.Fd())
	if err := syscall.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	return holdWriter{fd: fd}
}

// alive reports whether a process still holds the fifo open for writing: EAGAIN while one does, EOF once none is left.
func (h holdWriter) alive(t *testing.T) bool {
	t.Helper()
	buf := make([]byte, 64)
	for {
		n, err := syscall.Read(h.fd, buf)
		switch {
		case errors.Is(err, syscall.EAGAIN):
			return true
		case err != nil:
			t.Fatalf("read the step's fifo: %v", err)
		case n == 0:
			return false
		}
	}
}

// localService is a service whose project alpha runs heavy step on this host in the git worktree tree.
func localService(t *testing.T, clk clock.Clock, tree string, step config.VerifyStep) *Service {
	t.Helper()
	r := exec.Runner{}
	s, err := New(Deps{Config: config.Config{Projects: []config.Project{project(projAlpha, config.HostLocal, step)}},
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

// TestRP59CutEndsEveryProcessOfTheStep covers SCENARIOS RP-59 with real processes: a cut that answers
// drain.ErrInterrupted leaves no process of the step alive, also one that moved into a process group or session of its
// own (timeout, setsid), on this host and through ssh, with the step's output held or redirected; a step without a
// group of its own is the control.
func TestRP59CutEndsEveryProcessOfTheStep(t *testing.T) {
	steps := []struct{ name, prefix string }{
		{"control_in_the_group", ""},
		{"timeout", "timeout 600 "},
		{"setsid", "setsid "},
	}
	outputs := []struct{ name, redirect string }{
		{"output_held", ""},
		{"output_redirected", " >/dev/null 2>&1"},
	}
	hosts := []struct {
		name, host string
		service    func(t *testing.T, clk clock.Clock, tree string, step config.VerifyStep) *Service
	}{
		{"local", config.HostLocal, localService},
		{"ssh_redirected", cutHost, func(t *testing.T, clk clock.Clock, tree string, step config.VerifyStep) *Service {
			return sshService(t, clk, tree, step, cutFakeSSH)
		}},
		{"ssh_held", cutHost, func(t *testing.T, clk clock.Clock, tree string, step config.VerifyStep) *Service {
			return sshService(t, clk, tree, step, heldFakeSSH)
		}},
	}
	for _, h := range hosts {
		for _, st := range steps {
			for _, out := range outputs {
				t.Run("RP-59_"+h.name+"_"+st.name+"_"+out.name, func(t *testing.T) {
					tree := gitTree(t)
					hold := filepath.Join(tree, "hold")
					if err := syscall.Mkfifo(hold, 0o600); err != nil {
						t.Fatal(err)
					}
					step := config.VerifyStep{Name: stepTest, Heavy: true,
						Run: st.prefix + "sleep 600 3>" + hold + out.redirect}
					clk := clock.NewManual(time.Unix(0, 0))
					ds := drain.New().WithHoldLimit(clk, func() time.Duration { return time.Minute })
					s := h.service(t, clk, tree, step)
					s.d.InFlight = ds
					done := make(chan error, 1)
					go func() {
						_, err := s.Run(context.Background(), flightRun, testToken)
						done <- err
					}()
					w := openHold(t, hold)
					ds.Start()
					clk.Advance(time.Minute)
					if !ds.CutHold(clk.Now()) {
						t.Fatal("the hold was not cut")
					}
					if err := <-done; !errors.Is(err, drain.ErrInterrupted) {
						t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
					}
					if w.alive(t) {
						t.Fatal("a process of the cut step is alive after the call answered; the repeat would overlap it")
					}
					next, err := s.d.Leases.Take(t.Context(), clk, h.host, "next", 0)
					if err != nil {
						t.Fatalf("Take after the cut = %v, want the free lease", err)
					}
					next()
				})
			}
		}
	}
}

// flaggedKillSSH is cutFakeSSH that refuses the kill script with ssh's exit 255 while file FLAG exists, after it wrote
// a line into the fifo that replaces KILLED, so the test sees each refused kill.
const flaggedKillSSH = `#!/bin/sh
while [ "$1" = -o ]; do shift 2; done
shift
[ "$1" = -- ] && shift
case $1 in *"kill -KILL"*) if [ -e FLAG ]; then echo refused > KILLED; exit 255; fi;; esac
setsid sh -c "$1" </dev/null >/dev/null 2>&1 &
wait $!
`

// TestRP59ALeftProcessKeepsTheCall covers SCENARIOS RP-59 with real processes on a fake worker host: the step's own
// command returned after a refused kill, but a process it moved into a session of its own is left; the call stays in
// flight and the lease held until a later kill ended that process too.
func TestRP59ALeftProcessKeepsTheCall(t *testing.T) {
	tree := gitTree(t)
	hold, gate, killed := filepath.Join(tree, "hold"), filepath.Join(tree, "gate"), filepath.Join(tree, "killed")
	for _, f := range []string{hold, gate, killed} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	flag := filepath.Join(tree, "refuse")
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// the step leaves a process in a session of its own and returns once gate is closed by the test
	step := config.VerifyStep{Name: stepTest, Heavy: true,
		Run: "setsid sleep 600 3>" + hold + " </dev/null >/dev/null 2>&1 & cat " + gate}
	clk := clock.NewManual(time.Unix(0, 0))
	ds := drain.New().WithHoldLimit(clk, func() time.Duration { return time.Minute })
	fake := strings.NewReplacer("KILLED", sshexec.Quote(killed), "FLAG", sshexec.Quote(flag)).Replace(flaggedKillSSH)
	s := sshService(t, clk, tree, step, fake)
	logs := &lockedBuffer{}
	s.d.Log, s.d.InFlight = slog.New(slog.NewTextHandler(logs, nil)), ds
	done := make(chan error, 1)
	go func() {
		_, err := s.Run(context.Background(), flightRun, testToken)
		done <- err
	}()
	w := openHold(t, hold)
	ds.Start()
	clk.Advance(time.Minute)
	if !ds.CutHold(clk.Now()) {
		t.Fatal("the hold was not cut")
	}
	if _, err := os.ReadFile(killed); err != nil {
		t.Fatalf("wait for the refused kill: %v", err)
	}
	refused := make(chan error, 1)
	go func() {
		_, err := os.ReadFile(killed)
		refused <- err
	}()
	g, err := os.OpenFile(gate, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	// the command returned; the kill that follows is refused too, and the call waits for the next one
	select {
	case err := <-refused:
		if err != nil {
			t.Fatalf("wait for the second refused kill: %v", err)
		}
	case err := <-done:
		t.Fatalf("Run = %v with a process of the step left, want it in flight", err)
	}
	for clk.Pending() == 0 {
		select {
		case err := <-done:
			t.Fatalf("Run = %v with a process of the step left, want it in flight", err)
		default:
		}
	}
	var busy *BusyError
	if _, err := s.d.Leases.Take(t.Context(), clk, cutHost, "other", 0); !errors.As(err, &busy) {
		t.Errorf("Take for another owner = %v, want busy", err)
	}
	if !w.alive(t) {
		t.Fatal("the left process is gone before the kill was allowed")
	}
	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
	clk.Advance(killRetry)
	if err := <-done; !errors.Is(err, drain.ErrInterrupted) {
		t.Fatalf("Run = %v, want drain.ErrInterrupted", err)
	}
	if w.alive(t) {
		t.Error("the left process is alive after the call answered")
	}
	if got := logs.String(); !strings.Contains(got, CannotCutLog) {
		t.Errorf("log = %q, want %q", got, CannotCutLog)
	}
	next, err := s.d.Leases.Take(t.Context(), clk, cutHost, "next", 0)
	if err != nil {
		t.Fatalf("Take after the call answered = %v, want the free lease", err)
	}
	next()
}
