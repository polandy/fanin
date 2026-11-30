//go:build integration

package exec_test

import (
	"os"
	"path/filepath"
	gosync "runtime"
	"strconv"
	"syscall"
	"time"

	"context"
	"errors"
	"github.com/polandy/fanin/internal/clock"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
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

func TestRunKillsTheProcessGroupAtTheLimit(t *testing.T) {
	t.Run("FP-9_a_hanging_process_and_its_child_are_killed_when_the_manual_clock_reaches_the_limit", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "child.pid")
		clk := clock.NewManual(time.Unix(0, 0))
		go func() {
			for !fileHasPID(pidFile) || clk.Pending() == 0 {
				gosync.Gosched()
			}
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
		raw, rerr := os.ReadFile(pidFile)
		if rerr != nil {
			t.Fatal(rerr)
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		if kerr := syscall.Kill(pid, 0); kerr == nil {
			if st, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); !strings.Contains(string(st), ") Z") {
				t.Errorf("child %d survived the timeout", pid)
			}
		}
	})

	t.Run("FP-8_the_exec_runner_refuses_a_command_without_a_timeout", func(t *testing.T) {
		_, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{Argv: []string{"true"}})
		if !errors.Is(err, runtime.ErrNoTimeout) {
			t.Errorf("err = %v, want ErrNoTimeout", err)
		}
	})
}
