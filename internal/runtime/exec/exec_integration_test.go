//go:build integration && linux

package exec_test

import (
	"os"
	"path/filepath"
	gosync "runtime"
	"strconv"
	"time"

	"context"
	"errors"
	"github.com/polandy/fanin/internal/clock"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"golang.org/x/sys/unix"
)

func TestRunCapturesOutputStdinEnvDir(t *testing.T) {
	dir := t.TempDir()
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Timeout: time.Minute,
		Argv:    []string{"sh", "-c", "cat; echo \"$FANIN_T\"; pwd; echo err >&2"},
		Stdin:   []byte("in\n"),
		Env:     []string{"FANIN_T=v"},
		Dir:     dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(res.Stdout), "in\nv\n"+dir+"\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if string(res.Stderr) != "err\n" {
		t.Errorf("stderr = %q", res.Stderr)
	}
}

func TestRunExitErrorCarriesCodeAndStderrTail(t *testing.T) {
	_, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{Argv: []string{"sh", "-c", "echo bad >&2; exit 7"}, Timeout: time.Minute})
	var ee *runtime.ExitError
	if !errors.As(err, &ee) || ee.Code != 7 || !strings.Contains(ee.StderrTail, "bad") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunStartFailureAndEmptyArgv(t *testing.T) {
	if _, err := (exec.Runner{}).Run(context.Background(), runtime.Cmd{Argv: []string{"/nonexistent/fanin-bin"}, Timeout: time.Minute}); err == nil {
		t.Error("want start error")
	}
	if _, err := (exec.Runner{}).Run(context.Background(), runtime.Cmd{}); !errors.Is(err, runtime.ErrEmptyArgv) {
		t.Errorf("err = %v, want ErrEmptyArgv", err)
	}
}

func fileHasPID(path string) bool {
	raw, err := os.ReadFile(path)
	return err == nil && strings.HasSuffix(string(raw), "\n")
}

// openPidfd pins the child named in path while it is still alive, before the timeout fires.
func openPidfd(t *testing.T, path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
		return -1
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Errorf("child pid %q: %v", raw, err)
		return -1
	}
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		t.Errorf("pidfd_open %d: %v", pid, err)
		return -1
	}
	return fd
}

func TestRunKillsTheProcessGroupAtTheLimit(t *testing.T) {
	t.Run("FP-9_a_hanging_process_and_its_child_are_killed_when_the_manual_clock_reaches_the_limit", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "child.pid")
		clk := clock.NewManual(time.Unix(0, 0))
		pidfds := make(chan int, 1)
		go func() {
			for !fileHasPID(pidFile) || clk.Pending() == 0 {
				gosync.Gosched()
			}
			pidfds <- openPidfd(t, pidFile)
			clk.Advance(time.Minute)
		}()
		// The child keeps stdout open, so Run returns only once it is dead.
		_, err := exec.Runner{Clock: clk}.Run(context.Background(), runtime.Cmd{
			Argv:    []string{"sh", "-c", "sleep 600 & echo $! > " + pidFile + "; wait"},
			Timeout: time.Minute,
		})
		if !errors.Is(err, runtime.ErrTimeout) {
			t.Fatalf("err = %v, want ErrTimeout", err)
		}
		pidfd := <-pidfds
		defer unix.Close(pidfd)
		// A pidfd turns readable once the process has exited; no timeout, Run already saw its pipe close.
		fds := []unix.PollFd{{Fd: int32(pidfd), Events: unix.POLLIN}}
		if _, perr := unix.Poll(fds, -1); perr != nil {
			t.Fatalf("poll pidfd: %v", perr)
		}
		if fds[0].Revents&unix.POLLIN == 0 {
			t.Errorf("child pidfd revents = %#x, want POLLIN (exited)", fds[0].Revents)
		}
	})

	t.Run("FP-8_the_exec_runner_refuses_a_command_without_a_timeout", func(t *testing.T) {
		_, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{Argv: []string{"true"}})
		if !errors.Is(err, runtime.ErrNoTimeout) {
			t.Errorf("err = %v, want ErrNoTimeout", err)
		}
	})
}

func TestRunMissingProgramIsErrProgramMissing(t *testing.T) {
	_, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{Argv: []string{"fanin-no-such-program"}, Timeout: time.Minute})
	if !errors.Is(err, runtime.ErrProgramMissing) {
		t.Fatalf("err = %v, want ErrProgramMissing", err)
	}
}

func TestRunMissingDirNamesTheDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	_, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Timeout: time.Minute, Argv: []string{"sh", "-c", "true"}, Dir: missing})
	if !errors.Is(err, runtime.ErrDirMissing) || !strings.Contains(err.Error(), missing) {
		t.Fatalf("Run = %v, want ErrDirMissing naming %s", err, missing)
	}
}
