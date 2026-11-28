// Package hook runs a project's post-merge hook under a merge hold (concept D4, SCENARIOS MG-1, MG-4, MG-5).
package hook

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// The shell that runs the hook command and its flag.
const (
	Shell     = "sh"
	ShellFlag = "-c"
)

// The environment the hook gets on top of fanind's; there is no lane variable.
const (
	EnvProject = "FANIN_PROJECT"
	EnvPR      = "FANIN_PR"
)

// FailedPrefix leads the reason of the hold a failed hook leaves.
const FailedPrefix = "failed: "

// Sentinel errors of the package.
var (
	// ErrFailed matches a hook that ran and failed; its hold stays.
	ErrFailed = errors.New("hook: post-merge hook failed")
	// ErrInvalid matches a request that cannot run.
	ErrInvalid = errors.New("hook: invalid request")
)

// RunningReason is the reason of the hold while the hook after pr runs.
func RunningReason(pr int) string {
	return "post-merge hook after #" + strconv.Itoa(pr) + " running; the deploy state is unknown until it ends"
}

// TimeoutLine is the last line of a hook killed after d (SCENARIOS MG-10).
func TimeoutLine(d time.Duration) string { return "post-merge hook timed out after " + d.String() }

// Request is one hook run after the merge of PR in Project.
type Request struct {
	Project string
	Task    model.TaskID
	PR      int
	// Command is the project's post_merge_hook; empty runs nothing.
	Command string
	// Dir is fanind's state directory, the hook's working directory.
	Dir string
	// Hold is the kind of hold the hook keeps: HoldMerge (the default when empty) or HoldStop (SCENARIOS MG-9).
	Hold model.HoldKind
	// Timeout kills the hook after it; zero runs it without one (SCENARIOS MG-10).
	Timeout time.Duration
}

// FailedError is a hook that ran and failed: merges of Project stay held by HoldID until the owner lifts it.
type FailedError struct {
	Project  string
	PR       int
	HoldID   string
	LastLine string
	Err      error
}

// Error names the project, the PR, the last output line and the lift command.
func (e *FailedError) Error() string {
	return fmt.Sprintf("hook: post-merge hook of project %q after #%d failed: %s; merging held until 'fanin hold lift %s'",
		e.Project, e.PR, e.LastLine, e.HoldID)
}

// Unwrap returns ErrFailed and the cause.
func (e *FailedError) Unwrap() []error { return []error{ErrFailed, e.Err} }

// Hook runs post-merge hooks and keeps their holds in the store.
type Hook struct {
	st  *store.Store
	r   runtime.Runner
	clk clock.Clock
	log *slog.Logger
}

// New returns a Hook that records in st, runs through r and times the hook on clk.
func New(st *store.Store, r runtime.Runner, clk clock.Clock, log *slog.Logger) *Hook {
	return &Hook{st: st, r: r, clk: clk, log: log}
}

// Run writes the request's hold, runs the hook and lifts the hold on success. A failed or timed-out hook leaves the
// hold with its last output line and returns a *FailedError; a ctx that ends inside the hook leaves the running hold
// (MG-5).
func (h *Hook) Run(ctx context.Context, req Request) error {
	if req.Command == "" {
		return nil
	}
	if err := req.validate(); err != nil {
		return err
	}
	ref := "#" + strconv.Itoa(req.PR)
	var id string
	err := h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		if id, err = tx.SetHold(ctx, model.Hold{Project: req.Project, Kind: req.holdKind(),
			Reason: RunningReason(req.PR)}); err != nil {
			return err
		}
		return req.event(ctx, tx, model.EventHookStarted, ref)
	})
	if err != nil {
		return fmt.Errorf("hook: hold project %q before the hook after %s: %w", req.Project, ref, err)
	}
	res, timedOut, runErr := h.run(ctx, req)
	if ctx.Err() != nil {
		return fmt.Errorf("hook: post-merge hook of project %q after %s cut off; hold %s stays: %w", req.Project, ref,
			id, ctx.Err())
	}
	if runErr == nil {
		err := h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.LiftHold(ctx, id); err != nil {
				return err
			}
			return req.event(ctx, tx, model.EventHookFinished, ref)
		})
		if err != nil {
			return fmt.Errorf("hook: lift hold %s after the hook of project %q: %w", id, req.Project, err)
		}
		return nil
	}
	last := tail(res, runErr)
	if timedOut {
		last = TimeoutLine(req.Timeout)
	}
	failed := &FailedError{Project: req.Project, PR: req.PR, HoldID: id, LastLine: last, Err: runErr}
	err = h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetHoldReason(ctx, id, FailedPrefix+failed.LastLine); err != nil {
			return err
		}
		return req.event(ctx, tx, model.EventHookFailed, failed.Error())
	})
	if err != nil {
		return fmt.Errorf("hook: record the failed hook of project %q after %s (hold %s): %w", req.Project, ref, id,
			err)
	}
	return failed
}

// run runs the hook command, killed after req.Timeout; timedOut says the timeout killed it.
func (h *Hook) run(ctx context.Context, req Request) (res runtime.Result, timedOut bool, err error) {
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var fired atomic.Bool
	if req.Timeout > 0 {
		after := h.clk.After(req.Timeout)
		safego.Go(rctx, h.log, func(ctx context.Context) {
			select {
			case <-after:
				fired.Store(true)
				cancel()
			case <-ctx.Done():
			}
		})
	}
	res, err = h.r.Run(rctx, runtime.Cmd{Argv: []string{Shell, ShellFlag, req.Command}, Dir: req.Dir,
		Env: []string{EnvProject + "=" + req.Project, EnvPR + "=" + strconv.Itoa(req.PR)}})
	return res, fired.Load(), err
}

func (req Request) holdKind() model.HoldKind {
	if req.Hold == "" {
		return model.HoldMerge
	}
	return req.Hold
}

func (req Request) validate() error {
	switch {
	case req.holdKind() != model.HoldMerge && req.holdKind() != model.HoldStop:
		return fmt.Errorf("%w: hold kind %q for the hook of project %q; set Request.Hold to %s or %s", ErrInvalid,
			req.Hold, req.Project, model.HoldMerge, model.HoldStop)
	case req.Project == "":
		return fmt.Errorf("%w: no project; set Request.Project", ErrInvalid)
	case req.PR <= 0:
		return fmt.Errorf("%w: PR %d of project %q; set Request.PR to the merged PR", ErrInvalid, req.PR, req.Project)
	case req.Dir == "":
		return fmt.Errorf("%w: no state directory for the hook of project %q; set Request.Dir", ErrInvalid,
			req.Project)
	}
	return nil
}

func (req Request) event(ctx context.Context, tx *store.Tx, typ model.EventType, detail string) error {
	_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: req.Project, TaskID: req.Task, Detail: detail})
	return err
}

// tail is the last non-empty line of stderr, else of stdout, else the error text.
func tail(res runtime.Result, err error) string {
	var exit *runtime.ExitError
	if errors.As(err, &exit) {
		if l := last(exit.StderrTail); l != "" {
			return l
		}
	}
	for _, out := range [][]byte{res.Stderr, res.Stdout} {
		if l := last(string(out)); l != "" {
			return l
		}
	}
	return err.Error()
}

func last(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n\t "), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
