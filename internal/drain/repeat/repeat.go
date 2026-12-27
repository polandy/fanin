// Package repeat runs a worker's verify or push again once after fanind's restart when a drain refused or cut it,
// bound to the head it was asked for (SCENARIOS RP-60 to RP-62).
package repeat

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// ErrDeps is a Repeater built without one of its collaborators.
var ErrDeps = errors.New("repeat: incomplete deps")

// Verifier runs a run's verify tier and reads its worktree's head (internal/verify).
type Verifier interface {
	Run(ctx context.Context, id model.RunID, token string) (faninmcp.VerifyResult, error)
	Head(ctx context.Context, id model.RunID, token string) (string, error)
}

// Pusher delivers a run's branch after its checks (internal/sched).
type Pusher interface {
	Push(ctx context.Context, id model.RunID, token string, in faninmcp.Push) (faninmcp.PushAnswer, error)
}

// Teller sends text into the pane of run of project.
type Teller func(ctx context.Context, project string, run model.Run, text string) error

// Deps are a Repeater's collaborators; Store, Verify, Push and Tell are required.
type Deps struct {
	Store  *store.Store
	Verify Verifier
	Push   Pusher
	Tell   Teller
	// Drain holds the replay while fanind drains; nil never drains.
	Drain *drain.State
	Log   *slog.Logger
	// AfterReplay, when set, runs after each pass of Watch (a test's signal).
	AfterReplay func()
	// Listed, when set, runs after Replay listed the rows and before it starts one (a test's seam).
	Listed func()
}

// Repeater stores the refused calls and replays them.
type Repeater struct {
	d Deps
	// kick wakes Watch for a row stored after its drain was canceled.
	kick chan struct{}
}

// New returns the Repeater; a missing collaborator is ErrDeps.
func New(d Deps) (*Repeater, error) {
	if d.Store == nil || d.Verify == nil || d.Push == nil || d.Tell == nil {
		return nil, fmt.Errorf("%w: set Store, Verify, Push and Tell on repeat.Deps", ErrDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Repeater{d: d, kick: make(chan struct{}, 1)}, nil
}

// tool names the worker's tool of kind.
func tool(kind store.RepeatKind) string {
	if kind == store.RepeatPush {
		return faninmcp.ToolPush
	}
	return faninmcp.ToolVerify
}

// Hold stores the call of kind that cause refused or cut, bound to the worktree's head, and returns the 503 text
// for the worker; push is the push's input. An unreadable head stores nothing and is an error.
func (r *Repeater) Hold(ctx context.Context, id model.RunID, token string, kind store.RepeatKind, push *faninmcp.Push,
	cause error) (string, error) {
	if kind == store.RepeatPush && push == nil {
		return "", fmt.Errorf("repeat: push of run %q without its input", id)
	}
	head, err := r.d.Verify.Head(ctx, id, token)
	if err != nil {
		return "", fmt.Errorf("repeat: read the head of run %q: %w", id, err)
	}
	rep := store.Repeat{RunID: id, Kind: kind, Head: head}
	if push != nil {
		rep.Branch, rep.Title, rep.Body = push.Branch, push.Title, push.Body
	}
	if err := r.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.PutRepeat(ctx, rep)
	}); err != nil {
		return "", fmt.Errorf("repeat: %w", err)
	}
	r.d.Log.InfoContext(ctx, "repeat: stored a call the drain refused", "run_id", string(id), "kind", string(kind),
		"head", head)
	if !r.d.Drain.Draining() {
		select {
		case r.kick <- struct{}{}:
		default:
		}
	}
	why := "fanind is draining for a restart"
	if errors.Is(cause, drain.ErrInterrupted) {
		why = "the deploy stopped your verify run before its verdict (not a failure, no fix round)"
	}
	return fmt.Sprintf("%s. fanind runs this %s again by itself once after the restart (or once the drain is "+
		"canceled), on head %s, and sends the "+
		"result to this pane: wait for it, do not call it again in a loop and do not report blocked for it. A new "+
		"commit drops the repeat; then call %s yourself.", why, tool(kind), head, tool(kind)), nil
}

// Taken drops the stored call of kind: the worker made it again itself and got its answer.
func (r *Repeater) Taken(ctx context.Context, id model.RunID, kind store.RepeatKind) error {
	if err := r.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.DropRepeat(ctx, id, kind)
	}); err != nil {
		return fmt.Errorf("repeat: %w", err)
	}
	return nil
}

// Watch replays the stored calls at start, each time a drain is canceled and when a row is stored after its drain
// ended, until ctx ends (SCENARIOS RP-60, RP-63). A failed replay is logged.
func (r *Repeater) Watch(ctx context.Context) {
	for {
		changed := r.d.Drain.Changed()
		if err := r.Replay(ctx); err != nil && ctx.Err() == nil {
			r.d.Log.ErrorContext(ctx, "repeat: replay of the calls the drain refused failed", "err", err)
		}
		if r.d.AfterReplay != nil {
			r.d.AfterReplay()
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-r.kick:
		}
	}
}

// Replay runs each stored call once, side by side, unless fanind drains; it returns when all have ended. A failed
// read of the store is an error; a failed call reaches the worker's pane.
func (r *Repeater) Replay(ctx context.Context) error {
	if r.d.Drain.Draining() {
		return nil
	}
	reps, err := r.d.Store.Repeats(ctx)
	if err != nil {
		return fmt.Errorf("repeat: %w", err)
	}
	if r.d.Listed != nil {
		r.d.Listed()
	}
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		errs []error
	)
	for _, rep := range reps {
		wg.Add(1)
		safego.Go(ctx, r.d.Log, func(ctx context.Context) {
			defer wg.Done()
			if err := r.replay(ctx, rep); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// replay runs rep once: a run that ended gets nothing, a moved head drops it, a start a crash cut asks the worker
// to call again.
func (r *Repeater) replay(ctx context.Context, rep store.Repeat) error {
	log := r.d.Log.With("run_id", string(rep.RunID), "kind", string(rep.Kind))
	run, task, live, err := r.live(ctx, rep.RunID)
	if err != nil {
		return err
	}
	log = log.With("task_id", string(task.ID), "project", task.Project)
	if !live {
		log.InfoContext(ctx, "repeat: the run ended; dropped")
		return r.drop(ctx, rep)
	}
	listed := rep
	var took bool
	if err := r.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) (err error) {
		rep, took, err = tx.StartRepeat(ctx, listed.RunID, listed.Kind)
		return err
	}); err != nil {
		return fmt.Errorf("repeat: %w", err)
	}
	if !took && !listed.Started {
		log.InfoContext(ctx, "repeat: taken over or started elsewhere since the listing; left alone")
		return nil
	}
	if !took {
		rep = listed
		log.WarnContext(ctx, "repeat: a restart cut this repeat after its start; not run again")
		r.tell(ctx, log, task.Project, run, fmt.Sprintf("fanind restarted while it repeated your %s on head %s; "+
			"call %s again", tool(rep.Kind), rep.Head, tool(rep.Kind)))
		return r.dropStarted(ctx, rep)
	}
	token := string(run.Token)
	head, err := r.d.Verify.Head(ctx, rep.RunID, token)
	if err != nil {
		log.WarnContext(ctx, "repeat: the head cannot be read; the worker is told to call again", "err", err)
		r.tell(ctx, log, task.Project, run, fmt.Sprintf("fanind could not read your worktree's head to repeat your "+
			"%s after the drain (%v); call %s again", tool(rep.Kind), err, tool(rep.Kind)))
		return r.dropStarted(ctx, rep)
	}
	if head != rep.Head {
		log.InfoContext(ctx, "repeat: the head moved; dropped", "want", rep.Head, "head", head)
		return r.dropStarted(ctx, rep)
	}
	text, err := r.call(ctx, rep, token)
	// a stop during the call still ends the row, so the next start does not take it for one a crash cut
	ctx = context.WithoutCancel(ctx)
	if errors.Is(err, drain.ErrDraining) {
		log.InfoContext(ctx, "repeat: fanind drains again; kept for the next replay")
		if err := r.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.UnstartRepeat(ctx, rep.RunID, rep.Kind)
		}); err != nil {
			return fmt.Errorf("repeat: %w", err)
		}
		return nil
	}
	if run, _, live, err = r.live(ctx, rep.RunID); err != nil {
		return err
	}
	if live {
		r.tell(ctx, log, task.Project, run, text)
	}
	log.InfoContext(ctx, "repeat: done", "told", live)
	return r.dropStarted(ctx, rep)
}

// call runs rep and renders its answer for the worker; only a drain refusal is an error.
func (r *Repeater) call(ctx context.Context, rep store.Repeat, token string) (string, error) {
	prefix := fmt.Sprintf("fanind repeated your %s after the drain, on head %s: ", tool(rep.Kind), rep.Head)
	if rep.Kind == store.RepeatPush {
		// the whole push counts as one in the drain, as on the push route (RP-20)
		end, err := r.d.Drain.BeginVerify(string(rep.RunID))
		if err != nil {
			return prefix + err.Error(), err
		}
		defer end()
		ans, err := r.d.Push.Push(ctx, rep.RunID, token, faninmcp.Push{Branch: rep.Branch, Title: rep.Title,
			Body: rep.Body})
		if err != nil {
			return prefix + err.Error(), err
		}
		return prefix + ans.Text(), nil
	}
	res, err := r.d.Verify.Run(ctx, rep.RunID, token)
	if err != nil {
		return prefix + "it could not run: " + err.Error(), err
	}
	return prefix + res.Text(), nil
}

// live reads run id and its task and reports whether both are still open.
func (r *Repeater) live(ctx context.Context, id model.RunID) (model.Run, model.Task, bool, error) {
	run, err := r.d.Store.Run(ctx, id)
	if err != nil {
		return model.Run{}, model.Task{}, false, fmt.Errorf("repeat: %w", err)
	}
	task, err := r.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return model.Run{}, model.Task{}, false, fmt.Errorf("repeat: %w", err)
	}
	return run, task, !run.State.Terminal() && !task.State.Terminal(), nil
}

func (r *Repeater) tell(ctx context.Context, log *slog.Logger, project string, run model.Run, text string) {
	if err := r.d.Tell(ctx, project, run, text); err != nil {
		log.WarnContext(ctx, "repeat: cannot tell the worker", "err", err)
	}
}

func (r *Repeater) drop(ctx context.Context, rep store.Repeat) error {
	return r.Taken(ctx, rep.RunID, rep.Kind)
}

// dropStarted deletes rep's row once this replay started it; a newer call stored meanwhile stays.
func (r *Repeater) dropStarted(ctx context.Context, rep store.Repeat) error {
	if err := r.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.DropStartedRepeat(ctx, rep.RunID, rep.Kind)
	}); err != nil {
		return fmt.Errorf("repeat: %w", err)
	}
	return nil
}
