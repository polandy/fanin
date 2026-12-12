// Package hook runs a project's post-merge hook under a merge hold (concept D4, SCENARIOS MG-1, MG-4, MG-5).
package hook

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// The shell that runs the hook command and its flag.
const (
	Shell     = "sh"
	ShellFlag = "-c"
)

// The environment the hook gets on top of fanind's; there is no lane variable (SCENARIOS MG-21).
const (
	EnvProject     = "FANIN_PROJECT"
	EnvPR          = "FANIN_PR"
	EnvMergeSHA    = "FANIN_MERGE_SHA"
	EnvHookRunID   = "FANIN_HOOK_RUN_ID"
	EnvTaskID      = "FANIN_TASK_ID"
	EnvHookAttempt = "FANIN_HOOK_ATTEMPT"
)

// The attempts of a hook: the first run, and the one retry after a restart cut it off (SCENARIOS RP-26).
const (
	FirstAttempt = 1
	RetryAttempt = 2
)

// shortSHA is how many characters of the merge sha the run id keeps, git's default short form.
const shortSHA = 7

// DefaultTimeout bounds a hook whose Request.Timeout is zero (SCENARIOS MG-10).
const DefaultTimeout = 30 * time.Minute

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

// RunID is the hook run id of task's merge of sha, the same for every attempt; the task id alone without a sha
// (SCENARIOS MG-21).
func RunID(task model.TaskID, sha string) string {
	if sha == "" {
		return string(task)
	}
	return string(task) + "-" + sha[:min(len(sha), shortSHA)]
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
	// Timeout kills the hook after it; zero means DefaultTimeout (SCENARIOS MG-10).
	Timeout time.Duration
	// Result is the file the hook's Outcome is written to when it ends; empty writes none (SCENARIOS RP-24).
	Result string
	// MergeSHA is the merged PR head the hook deploys (SCENARIOS MG-21).
	MergeSHA string
	// Attempt is FirstAttempt (the default when zero) or RetryAttempt (SCENARIOS RP-26).
	Attempt int
	// HoldID is the running hold a retry keeps; empty writes a new one.
	HoldID string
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
	return fmt.Sprintf("hook: post-merge hook of project %q after #%d failed: %s; project held until 'fanin hold lift %s'",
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

// New returns a Hook that records in st and runs through r, which enforces the hook's timeout; clk stamps the
// result file and log takes a result file that cannot be written.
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
	id := req.HoldID
	err := h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if id == "" {
			var err error
			if id, err = tx.SetHold(ctx, model.Hold{Project: req.Project, Kind: req.holdKind(),
				Reason: RunningReason(req.PR)}); err != nil {
				return err
			}
		}
		return req.event(ctx, tx, model.EventHookStarted, ref)
	})
	if err != nil {
		return fmt.Errorf("hook: hold project %q before the hook after %s: %w", req.Project, ref, err)
	}
	res, timedOut, runErr := h.run(ctx, req)
	if ctx.Err() != nil && runErr != nil {
		return fmt.Errorf("hook: post-merge hook of project %q after %s cut off; hold %s stays: %w", req.Project, ref,
			id, ctx.Err())
	}
	o := h.outcome(res, timedOut, runErr, req.Timeout)
	if req.Result != "" {
		if err := writeOutcome(req.Result, o); err != nil {
			h.log.WarnContext(ctx, "hook: result file not written; a restart before the end is recorded treats "+
				"the hook as cut off", "project", req.Project, "task_id", req.Task, "path", req.Result, "err", err)
		}
	}
	if ctx.Err() != nil {
		return fmt.Errorf("hook: post-merge hook of project %q after %s ended at a stop; hold %s stays: %w",
			req.Project, ref, id, ctx.Err())
	}
	return Record(ctx, h.st, req, id, o, runErr)
}

// outcome is the Outcome of a hook run that ended with runErr.
func (h *Hook) outcome(res runtime.Result, timedOut bool, runErr error, timeout time.Duration) Outcome {
	o := Outcome{FinishedAt: h.clk.Now()}
	switch {
	case runErr == nil:
	case timedOut:
		o.ExitCode, o.LastLine = ExitUnknown, TimeoutLine(cmp.Or(timeout, DefaultTimeout))
	default:
		o.ExitCode, o.LastLine = ExitUnknown, tail(res, runErr)
		var exit *runtime.ExitError
		if errors.As(runErr, &exit) {
			o.ExitCode = exit.Code
		}
	}
	return o
}

// Record ends hold id of req's hook by o: exit 0 lifts it, any other exit keeps it with o.LastLine and returns a
// *FailedError wrapping cause (SCENARIOS MG-5, RP-24).
func Record(ctx context.Context, st *store.Store, req Request, id string, o Outcome, cause error) error {
	ref := "#" + strconv.Itoa(req.PR)
	if o.ExitCode == 0 {
		err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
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
	failed := &FailedError{Project: req.Project, PR: req.PR, HoldID: id, LastLine: o.LastLine, Err: cause}
	err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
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
	res, err = h.r.Run(ctx, runtime.Cmd{Argv: []string{Shell, ShellFlag, req.Command}, Dir: req.Dir,
		Timeout: cmp.Or(req.Timeout, DefaultTimeout),
		Env: []string{EnvProject + "=" + req.Project, EnvPR + "=" + strconv.Itoa(req.PR), EnvMergeSHA + "=" + req.MergeSHA,
			EnvHookRunID + "=" + RunID(req.Task, req.MergeSHA), EnvTaskID + "=" + string(req.Task),
			EnvHookAttempt + "=" + strconv.Itoa(req.attempt())}})
	return res, errors.Is(err, runtime.ErrTimeout), err
}

func (req Request) holdKind() model.HoldKind {
	if req.Hold == "" {
		return model.HoldMerge
	}
	return req.Hold
}

func (req Request) attempt() int { return cmp.Or(req.Attempt, FirstAttempt) }

func (req Request) validate() error {
	switch {
	case req.attempt() != FirstAttempt && req.attempt() != RetryAttempt:
		return fmt.Errorf("%w: attempt %d of the hook of project %q; set Request.Attempt to %d or %d", ErrInvalid,
			req.Attempt, req.Project, FirstAttempt, RetryAttempt)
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
