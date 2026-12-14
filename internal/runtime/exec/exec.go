// Package exec is the only production code that starts real processes.
package exec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	osexec "os/exec"
	"syscall"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
)

// killWaitDelay is how long Wait lets pipes drain after the kill before it closes them.
const killWaitDelay = 2 * time.Second

// Runner runs commands with os/exec under their Cmd.Timeout; the zero value uses the wall clock.
type Runner struct {
	// Clock times the limits; nil means the wall clock.
	Clock clock.Clock
	// Log receives the timer goroutine's panics; nil means slog.Default.
	Log *slog.Logger
	// Secrets are the variable names no child gets, unless a Cmd allows one for its call.
	Secrets []string
}

// Run starts cmd, captures stdout and stderr and maps a non-zero exit to *runtime.ExitError and a run past
// Cmd.Timeout to *runtime.TimeoutError after killing the whole process group.
func (r Runner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	var clk clock.Clock = clock.Real{}
	if r.Clock != nil {
		clk = r.Clock
	}
	log := r.Log
	if log == nil {
		log = slog.Default()
	}
	return runtime.SerialiseGit(runtime.Timed(process{secrets: r.Secrets}, clk, log), clk).Run(ctx, cmd)
}

type process struct{ secrets []string }

func (p process) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if err := cmd.CheckDir(); err != nil {
		return runtime.Result{}, err
	}
	c := osexec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = killWaitDelay
	c.Dir = cmd.Dir
	c.Env = cmd.Environ(os.Environ(), p.secrets)
	if cmd.Stdin != nil {
		c.Stdin = bytes.NewReader(cmd.Stdin)
	}
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	res := func() runtime.Result { return runtime.Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()} }
	if err := c.Run(); err != nil {
		var ee *osexec.ExitError
		if errors.As(err, &ee) && ctx.Err() == nil {
			return res(), &runtime.ExitError{Argv: cmd.Argv, Code: ee.ExitCode(), StderrTail: runtime.Tail(stderr.Bytes())}
		}
		if errors.Is(err, osexec.ErrNotFound) {
			return res(), fmt.Errorf("run %q: %w: %w", cmd.Argv[0], runtime.ErrProgramMissing, err)
		}
		return res(), fmt.Errorf("run %q: %w", cmd.Argv[0], err)
	}
	return res(), nil
}
