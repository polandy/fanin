// Package runtime is the seam for every external process: callers depend on Runner, never on os/exec.
package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Limits of the external calls, by kind; a caller picks the one that fits its command.
const (
	// GitTimeout bounds one local git call.
	GitTimeout = 2 * time.Minute
	// GitNetTimeout bounds a git call that talks to a remote (fetch, push, bundle).
	GitNetTimeout = 10 * time.Minute
	// ForgeTimeout bounds one forge CLI call.
	ForgeTimeout = 2 * time.Minute
	// PaneTimeout bounds one pane runtime call (herdr).
	PaneTimeout = 2 * time.Minute
	// ToolTimeout bounds one call of any other helper CLI (docker, signal-cli, sudo probes).
	ToolTimeout = 2 * time.Minute
)

// GitLimit returns the timeout for `git <args>`: GitNetTimeout when the subcommand talks to a remote.
func GitLimit(args ...string) time.Duration {
	for _, a := range args {
		switch a {
		case "fetch", "push", "pull", "clone", "ls-remote", "bundle":
			return GitNetTimeout
		}
	}
	return GitTimeout
}

// StderrTailLimit is the most stderr bytes an ExitError keeps.
const StderrTailLimit = 2048

// ErrEmptyArgv is returned when a Cmd has no program to run.
var ErrEmptyArgv = errors.New("runtime: empty argv; set Cmd.Argv to the program and its arguments")

// ErrNoTimeout is returned when a Cmd has no positive Timeout.
var ErrNoTimeout = errors.New("runtime: command without a timeout; set Cmd.Timeout to a positive limit")

// ErrTimeout is matched by every *TimeoutError.
var ErrTimeout = errors.New("runtime: command timed out")

// Cmd is one process invocation; Argv[0] is the program, resolved on PATH.
type Cmd struct {
	Argv []string
	// Timeout is required: the runner kills the process group once it has elapsed.
	Timeout time.Duration
	Stdin   []byte
	// Env entries (KEY=value) are added to the parent environment.
	Env []string
	Dir string
}

// Validate refuses a Cmd without a program or without a positive Timeout.
func (c Cmd) Validate() error {
	switch {
	case len(c.Argv) == 0:
		return ErrEmptyArgv
	case c.Timeout <= 0:
		return fmt.Errorf("%w: %q has timeout %s", ErrNoTimeout, c.Argv, c.Timeout)
	}
	return nil
}

// Result is the captured output of a process that exited 0.
type Result struct {
	Stdout []byte
	Stderr []byte
}

// Runner runs an external process to completion.
type Runner interface {
	// Run starts cmd and waits. A non-zero exit is an *ExitError; ctx cancellation kills the process.
	Run(ctx context.Context, cmd Cmd) (Result, error)
}

// Dialer starts a long-lived process and talks to it line by line over its stdin and stdout.
type Dialer interface {
	// Dial starts cmd; ctx bounds the process and cmd.Timeout is not used. A missing program wraps ErrProgramMissing.
	Dial(ctx context.Context, cmd Cmd) (Conn, error)
}

// Conn is one dialled process.
type Conn interface {
	// Send writes line and a newline to the process's stdin.
	Send(line []byte) error
	// Lines are the process's stdout lines; the channel closes once the process has ended.
	Lines() <-chan string
	// Close ends the process.
	Close() error
}

// ExitError reports a process that ran and exited non-zero.
type ExitError struct {
	Argv       []string
	Code       int
	StderrTail string
}

// Error names the command, the exit code and the stderr tail.
func (e *ExitError) Error() string {
	return fmt.Sprintf("runtime: %s exited with code %d: %s", strings.Join(e.Argv, " "), e.Code, e.StderrTail)
}

// Tail returns the trailing StderrTailLimit bytes of stderr without the final newline.
func Tail(stderr []byte) string {
	if len(stderr) > StderrTailLimit {
		stderr = stderr[len(stderr)-StderrTailLimit:]
	}
	return strings.TrimRight(string(stderr), "\n")
}

// TimeoutError reports a process killed because it ran past its Timeout.
type TimeoutError struct {
	Argv    []string
	Timeout time.Duration
}

// Error names the command and the limit.
func (e *TimeoutError) Error() string {
	return fmt.Sprintf("runtime: %s timed out after %s; check the tool is not waiting for input or a dead host",
		strings.Join(e.Argv, " "), e.Timeout)
}

// Is matches ErrTimeout.
func (e *TimeoutError) Is(target error) bool { return target == ErrTimeout }
