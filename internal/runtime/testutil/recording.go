// Package testutil holds the hand-written fakes for the runtime seam.
package testutil

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/polandy/fanin/internal/runtime"
)

// ErrUnexpectedCall is returned by a RecordingRunner for a call that is unscripted or has the wrong argv.
var ErrUnexpectedCall = errors.New("testutil: unexpected runner call")

// TB is the part of testing.TB the runner needs.
type TB interface {
	Helper()
	Errorf(format string, args ...any)
}

// Reply is a scripted answer; a non-zero ExitCode becomes a *runtime.ExitError.
type Reply struct {
	Stdout   string
	Stderr   string
	ExitCode int
	// Hang blocks the call until its context is done, as a process that never answers does; it then
	// returns the context's cause.
	Hang bool
	// Err, when set, is returned as is instead of a result.
	Err error
}

type expectation struct {
	argv  []string
	reply Reply
}

// RecordingRunner answers calls from a script in order and fails the test on any deviation.
type RecordingRunner struct {
	tb    TB
	mu    sync.Mutex
	queue []expectation
	calls []runtime.Cmd
	hung  chan struct{}
}

// NewRecordingRunner returns an empty runner reporting failures to tb.
func NewRecordingRunner(tb TB) *RecordingRunner {
	return &RecordingRunner{tb: tb, hung: make(chan struct{}, hungBuffer)}
}

// hungBuffer is how many hanging calls may start before a test reads Hung.
const hungBuffer = 16

// Hung receives one value each time a call with Reply.Hang starts to block, so a test advances its clock only then.
func (r *RecordingRunner) Hung() <-chan struct{} { return r.hung }

// Expect queues the exact argv of the next call and its answer.
func (r *RecordingRunner) Expect(argv []string, reply Reply) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queue = append(r.queue, expectation{argv: argv, reply: reply})
}

// Run records cmd and answers it from the script.
func (r *RecordingRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	r.tb.Helper()
	if err := cmd.Validate(); err != nil {
		r.tb.Errorf("call %q: %v", cmd.Argv, err)
		return runtime.Result{}, err
	}
	r.mu.Lock()
	r.calls = append(r.calls, cmd)
	res, hang, err := r.answer(cmd)
	r.mu.Unlock()
	if hang {
		r.hung <- struct{}{}
		<-ctx.Done()
		return runtime.Result{}, context.Cause(ctx)
	}
	return res, err
}

func (r *RecordingRunner) answer(cmd runtime.Cmd) (res runtime.Result, hang bool, err error) {
	r.tb.Helper()
	if len(r.queue) == 0 {
		r.tb.Errorf("unscripted call %q", cmd.Argv)
		return runtime.Result{}, false, fmt.Errorf("%w: %q", ErrUnexpectedCall, cmd.Argv)
	}
	next := r.queue[0]
	r.queue = r.queue[1:]
	if !slices.Equal(next.argv, cmd.Argv) {
		r.tb.Errorf("argv = %q, want %q", cmd.Argv, next.argv)
		return runtime.Result{}, false, fmt.Errorf("%w: got %q, want %q", ErrUnexpectedCall, cmd.Argv, next.argv)
	}
	if next.reply.Hang {
		return runtime.Result{}, true, nil
	}
	if next.reply.Err != nil {
		return runtime.Result{}, false, next.reply.Err
	}
	res = runtime.Result{Stdout: []byte(next.reply.Stdout), Stderr: []byte(next.reply.Stderr)}
	if next.reply.ExitCode != 0 {
		return res, false, &runtime.ExitError{Argv: cmd.Argv, Code: next.reply.ExitCode, StderrTail: runtime.Tail(res.Stderr)}
	}
	return res, false, nil
}

// Calls returns every recorded call in order.
func (r *RecordingRunner) Calls() []runtime.Cmd {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

// Done fails the test for every scripted call that never happened.
func (r *RecordingRunner) Done() {
	r.tb.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.queue {
		r.tb.Errorf("expected call never made: %q", e.argv)
	}
}
