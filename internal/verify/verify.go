// Package verify runs a project's fast verify tier in a run's worktree for the worker's fanin_verify tool
// (docs/dev/spec/worker-contract.md, SCENARIOS AW-17 to AW-20, AW-67 to AW-69).
package verify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// ProgressPrefix starts the progress note verify sends before each step and with the outcome.
const ProgressPrefix = "verify: "

// StepMirror names the one step of a project whose quality.mirror is its verify tier (SCENARIOS QL-4).
const StepMirror = "mirror"

// StepScope names the scope check of a verify call: the branch's diff against allowed_paths (SCENARIOS GD-10).
const StepScope = "scope"

// scopeDiffTimeout bounds the git diff of the scope check, which lists a rename as its old and its new path.
const scopeDiffTimeout = 30 * time.Second

// headReadTimeout bounds each git read of the worktree's head and state for the Book.
const headReadTimeout = 30 * time.Second

// Refusals of a verify call; no command ran.
var (
	// ErrNotConfigured is a project without verify steps.
	ErrNotConfigured = errors.New("verify: no verify steps")
	// ErrNoWorktree is a run fanind made no worktree for, such as an opencode run in its sandbox.
	ErrNoWorktree = errors.New("verify: the run has no worktree")
	// ErrDeps is a Service built without one of its collaborators.
	ErrDeps = errors.New("verify: incomplete deps")
)

// Runs checks a run's token and records its heartbeats (internal/report).
type Runs interface {
	Current(ctx context.Context, id model.RunID, token string) (model.Run, model.Task, error)
	ProgressAttrs(ctx context.Context, id model.RunID, token, text string, attrs model.Attrs) error
}

// Deps are the Service's collaborators; Config, Runs, Runner, Clock, Leases and Tree are required.
type Deps struct {
	Config config.Source
	Runs   Runs
	Runner runtime.Runner
	// Hosts returns the runner of a remote host; nil refuses every remote project (RH-18).
	Hosts  HostRunners
	Clock  clock.Clock
	Leases *Leases
	// Tree returns the worktree path of a run of task with hint, false when the run has none.
	Tree func(ctx context.Context, p config.Project, task model.Task, hint string) (string, bool, error)
	// OnHost is the project on the host of task; sched.OnTaskHost is the real one (SCENARIOS LD-14).
	OnHost func(p config.Project, task model.Task) config.Project
	// TestFirst computes the test-first order before the steps; nil leaves that check out.
	TestFirst TestFirstFunc
	// Log defaults to slog.Default.
	Log *slog.Logger
	// Book, when set, records the outcome of each step run on a clean head (SCENARIOS GT-14).
	Book *Book
	// Temp makes the temp directory of the run's steps on host; nil leaves them fanind's TMPDIR (SCENARIOS SP-39).
	Temp func(ctx context.Context, host string, run model.RunID) (string, error)
	// Passed, when set, lets a call skip the steps that passed on the same clean commit (SCENARIOS AW-68).
	Passed *Passed
	// Stop, when closed, kills the running steps: fanind is stopping. A caller that hangs up kills none (AW-69).
	Stop <-chan struct{}
	// InFlight counts the tiers whose steps run and may refuse one; nil counts none (SCENARIOS RP-53).
	InFlight InFlight
	// Ends cancels the tiers of runs that ended; nil, as on the push paths, cancels none (SCENARIOS VF-64, VF-65).
	Ends *Ends
	// Reservations reads the series numbers a task holds (store.Store); nil takes no renumbered file as in scope.
	Reservations interface {
		Reservations(ctx context.Context, id model.TaskID) (map[string][]int, error)
	}
}

// InFlight counts a run's verify tier until end; its error refuses the tier before a step ran (internal/drain).
type InFlight interface {
	BeginVerify(run string) (end func(), err error)
	// Held closes once the drain holds verify runs: no further step starts; nil never closes.
	Held() <-chan struct{}
	// Cut closes once the hold reached its limit: the running step is asked to end; nil never closes.
	Cut() <-chan struct{}
}

// Service runs verify tiers.
type Service struct{ d Deps }

// New returns the service; a missing collaborator is ErrDeps.
func New(d Deps) (*Service, error) {
	if d.Runs == nil || d.Runner == nil || d.Clock == nil || d.Leases == nil || d.Tree == nil || d.OnHost == nil {
		return nil, fmt.Errorf("%w: set Runs, Runner, Clock, Leases, Tree and OnHost on verify.Deps", ErrDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d}, nil
}

// Run runs the steps of the run's project in order in its worktree and stops at the first that fails, times out
// or finds the host lease busy. A step that cannot be run at all is an error, never a verdict. A step that passed
// on the same clean commit is not run again; a step that runs is not cut when ctx ends, but none starts after it. The
// note about files outside an advisory scope comes with ErrNotConfigured too.
func (s *Service) Run(ctx context.Context, id model.RunID, token string) (faninmcp.VerifyResult, error) {
	run, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return faninmcp.VerifyResult{}, err
	}
	p, ok := s.d.Config.Current().Project(task.Project)
	steps := tierOf(p)
	if !ok {
		return faninmcp.VerifyResult{}, notConfigured(task.Project)
	}
	p = s.d.OnHost(p, task)
	tree, ok, err := s.d.Tree(ctx, p, task, run.Hint)
	if err != nil {
		return faninmcp.VerifyResult{}, fmt.Errorf("verify: resolve the worktree of task %s: %w", task.ID, err)
	}
	if !ok {
		if len(steps) == 0 {
			return faninmcp.VerifyResult{}, notConfigured(task.Project)
		}
		return faninmcp.VerifyResult{}, fmt.Errorf("%w: run %q of project %q; run the checks in the sandbox",
			ErrNoWorktree, id, p.Name)
	}
	r, err := s.runner(p)
	if err != nil {
		return faninmcp.VerifyResult{}, err
	}
	log := s.d.Log.With("task_id", string(task.ID), "run_id", string(id), "project", p.Name)
	scoped, err := s.scope(ctx, r, p, task, tree)
	if err != nil {
		return scoped, err
	}
	if scoped.Outcome != faninmcp.OutcomePass {
		log.WarnContext(ctx, "verify: paths outside allowed_paths", "detail", scoped.Detail)
		return scoped, s.d.Runs.ProgressAttrs(ctx, id, token, ProgressPrefix+string(scoped.Outcome),
			model.Attrs{model.AttrVerifyOutcome: string(scoped.Outcome)})
	}
	res, err := s.checks(ctx, id, token, r, p, tree, log)
	res.Note = scoped.Note
	return res, err
}

// notConfigured is the ErrNotConfigured of project.
func notConfigured(project string) error {
	return fmt.Errorf("%w: project %q; add verify steps to projects/%s.yaml or run the checks in the worktree",
		ErrNotConfigured, project, project)
}

// checks runs the test-first check and the steps of p in tree; without steps it is ErrNotConfigured.
func (s *Service) checks(ctx context.Context, id model.RunID, token string, r runtime.Runner, p config.Project,
	tree string, log *slog.Logger) (faninmcp.VerifyResult, error) {
	steps := tierOf(p)
	var held, cut <-chan struct{}
	if len(steps) > 0 && s.d.InFlight != nil {
		end, err := s.d.InFlight.BeginVerify(string(id))
		if err != nil {
			return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q: %w", p.Name, err)
		}
		defer end()
		held, cut = s.d.InFlight.Held(), s.d.InFlight.Cut()
	}
	te, unwatch := s.d.Ends.begin(id)
	defer unwatch()
	if res, err := s.testFirst(ctx, r, p, tree, log); err != nil || res.Outcome != faninmcp.OutcomePass {
		if err == nil {
			log.WarnContext(ctx, "verify: the test-first order is broken", "detail", res.Detail)
			err = s.d.Runs.ProgressAttrs(ctx, id, token, ProgressPrefix+StepTestFirst,
				model.Attrs{model.AttrVerifyStep: StepTestFirst})
			if err == nil {
				err = s.d.Runs.ProgressAttrs(ctx, id, token, ProgressPrefix+string(res.Outcome),
					model.Attrs{model.AttrVerifyOutcome: string(res.Outcome)})
			}
		}
		return res, err
	}
	if len(steps) == 0 {
		return faninmcp.VerifyResult{}, notConfigured(p.Name)
	}
	res, err := s.steps(ctx, id, token, &tier{r: r, p: p, tree: tree, owner: string(id), end: te, log: log, held: held,
		cut: cut})
	if errors.Is(err, ErrRunEnded) {
		reason, _ := te.ended()
		log.InfoContext(ctx, CanceledLog, "reason", reason)
	}
	return res, err
}

// steps runs the steps of c's project in order and books their outcomes on a clean head.
func (s *Service) steps(ctx context.Context, id model.RunID, token string, c *tier) (faninmcp.VerifyResult, error) {
	r, p, tree, log := c.r, c.p, c.tree, c.log
	steps := tierOf(p)
	st, err := s.state(ctx, r, p, tree)
	if err != nil && s.d.Book != nil {
		return faninmcp.VerifyResult{}, err
	}
	head := ""
	if s.d.Book != nil && st.clean {
		head = st.head
	}
	env, err := s.env(ctx, p, id)
	if err != nil {
		return faninmcp.VerifyResult{}, err
	}
	c.env, c.st = env, st
	skip := s.reusedAtStart(c, steps)
	res := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}
	var book []StepStatus
	for i, step := range steps {
		if skip[i] && c.st.sameTracked(st) {
			log.InfoContext(ctx, "verify: step passed on this commit before, not run again", "step", step.Name)
			res.Passed = append(res.Passed, step.Name)
			book = append(book, StepStatus{Name: step.Name, State: forge.StatusSuccess, Summary: DescriptionPass})
			continue
		}
		if err := c.refused(); err != nil {
			return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q step %q: %w", p.Name, step.Name, err)
		}
		if err := s.d.Runs.ProgressAttrs(ctx, id, token, ProgressPrefix+step.Name,
			model.Attrs{model.AttrVerifyStep: step.Name}); err != nil {
			return faninmcp.VerifyResult{}, err
		}
		out, err := s.step(ctx, c, step)
		if err != nil {
			return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q step %q: %w", p.Name, step.Name, err)
		}
		if ctx.Err() != nil {
			return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q: the caller left during step %q, which "+
				"ended %s; call %s again: %w", p.Name, step.Name, out.Outcome, faninmcp.ToolVerify, context.Cause(ctx))
		}
		if out.Outcome != faninmcp.OutcomePass {
			out.Passed = res.Passed
			res = out
			book = append(book, StepStatus{Name: step.Name, State: forge.StatusFailure, Summary: out.Detail})
			break
		}
		res.Passed = append(res.Passed, step.Name)
		book = append(book, StepStatus{Name: step.Name, State: forge.StatusSuccess, Summary: DescriptionPass})
	}
	if head != "" && res.Outcome != faninmcp.OutcomeBusy {
		s.d.Book.Record(p.Name, head, book)
	}
	log.InfoContext(ctx, "verify: done", "outcome", string(res.Outcome), "step", res.Step)
	return res, s.d.Runs.ProgressAttrs(ctx, id, token, ProgressPrefix+string(res.Outcome),
		model.Attrs{model.AttrVerifyOutcome: string(res.Outcome)})
}

// step runs one step, under the host lease when it is heavy, and settles its pass. The step runs until it ends,
// its limit or fanind's stop, also when ctx ends meanwhile: the work of a caller that hung up is kept (AW-69).
func (s *Service) step(ctx context.Context, c *tier, step config.VerifyStep) (faninmcp.VerifyResult, error) {
	if err := c.refused(); err != nil {
		return faninmcp.VerifyResult{}, err
	}
	limit := c.p.VerifyTimeout.Std()
	run, cancel := s.detached(ctx)
	defer cancel()
	if step.Heavy {
		wait, stopWait := s.untilStopped(ctx, c)
		release, err := s.d.Leases.Take(wait, s.d.Clock, c.p.Host, c.owner, limit)
		stopWait()
		if err == nil {
			defer release()
		}
		if cause := c.refused(); cause != nil {
			return faninmcp.VerifyResult{}, cause
		}
		var busy *BusyError
		if errors.As(err, &busy) {
			return faninmcp.VerifyResult{Outcome: faninmcp.OutcomeBusy, Step: step.Name, Detail: fmt.Sprintf(
				"another heavy verify step holds host %s; waited %s, place %d of %d in the queue, kept for %s: call %s again",
				c.p.Host, limit, busy.Place, busy.Waiting, KeepPlace, faninmcp.ToolVerify)}, nil
		}
		if err != nil {
			return faninmcp.VerifyResult{}, err
		}
		if s.d.Passed != nil {
			// The wait may have been long: the tree may have moved, or another call passed this step meanwhile.
			s.reread(run, c)
			if s.reused(c, step) {
				return faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}, nil
			}
		}
	}
	res, err := s.runStep(run, c, step, limit)
	if cause := c.stopped(); cause != nil {
		return faninmcp.VerifyResult{}, cause
	}
	var exit *runtime.ExitError
	out := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}
	switch {
	case err == nil:
	case errors.Is(err, runtime.ErrTimeout):
		out = faninmcp.VerifyResult{Outcome: faninmcp.OutcomeTimeout, Step: step.Name,
			Detail: fmt.Sprintf("killed after %s; set verify_timeout or make the step faster", limit),
			Log:    excerpt(res)}
	case errors.As(err, &exit):
		out = faninmcp.VerifyResult{Outcome: faninmcp.OutcomeFail, Step: step.Name,
			Detail: "exit " + strconv.Itoa(exit.Code), Log: excerpt(res)}
	default:
		return faninmcp.VerifyResult{}, err
	}
	s.settle(run, c, step, out.Outcome)
	return out, nil
}

// runStep runs step's command, under the kill wrapper when the tier is watched or can be cut; a run that ended or a cut
// meanwhile answers its stopped error once the command returned. A step its wrapper could not clean up after has its
// files removed.
func (s *Service) runStep(run context.Context, c *tier, step config.VerifyStep, limit time.Duration) (runtime.Result,
	error) {
	cmd := runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, step.Run}, Dir: c.tree, Env: c.env, Timeout: limit}
	if c.end == nil && c.cut == nil {
		return c.r.Run(run, cmd)
	}
	files := newStepFiles()
	cmd.Argv = files.wrapped(step.Run)
	stopKill := s.killOnEnd(run, c, files)
	res, err := c.r.Run(run, cmd)
	killFailed := stopKill()
	stopped := c.stopped()
	var exit *runtime.ExitError
	if killFailed || stopped == nil && err != nil && !errors.As(err, &exit) {
		s.removeStepFiles(run, c, files)
	}
	if stopped != nil {
		return runtime.Result{}, stopped
	}
	return res, err
}

// detached returns a context for a step with ctx's values that ends only with its cancel or when Stop closes.
func (s *Service) detached(ctx context.Context) (context.Context, context.CancelFunc) {
	run, cancel := context.WithCancel(context.WithoutCancel(ctx))
	if s.d.Stop != nil {
		safego.Go(run, s.d.Log, func(run context.Context) {
			select {
			case <-s.d.Stop:
				cancel()
			case <-run.Done():
			}
		})
	}
	return run, cancel
}

// env is what every step of run id gets on top of the runner's environment.
func (s *Service) env(ctx context.Context, p config.Project, id model.RunID) ([]string, error) {
	env := []string{hook.EnvProject + "=" + p.Name}
	if s.d.Temp == nil {
		return env, nil
	}
	dir, err := s.d.Temp(ctx, p.Host, id)
	if err != nil {
		return nil, fmt.Errorf("verify: project %q: %w", p.Name, err)
	}
	return append(env, runtime.TempEnv(dir)...), nil
}

// excerpt is the end of stdout then stderr, capped by faninmcp.VerifyLogLines and faninmcp.VerifyLogBytes.
func excerpt(res runtime.Result) string {
	out := strings.TrimRight(string(res.Stdout), "\n")
	if errOut := strings.TrimRight(string(res.Stderr), "\n"); errOut != "" {
		out = strings.TrimLeft(out+"\n"+errOut, "\n")
	}
	lines := strings.Split(out, "\n")
	out = strings.Join(lines[max(0, len(lines)-faninmcp.VerifyLogLines):], "\n")
	if len(out) <= faninmcp.VerifyLogBytes {
		return out
	}
	cut := len(out) - faninmcp.VerifyLogBytes
	for cut < len(out) && !utf8Start(out[cut]) {
		cut++
	}
	if nl := strings.IndexByte(out[cut:], '\n'); nl >= 0 {
		cut += nl + 1
	}
	return out[cut:]
}

// utf8Start reports whether b starts a UTF-8 sequence.
func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// tierOf is the project's verify tier: its quality.mirror as the one step when set, else its verify steps.
func tierOf(p config.Project) []config.VerifyStep {
	if p.Quality != nil && p.Quality.Mirror != "" {
		return []config.VerifyStep{{Name: StepMirror, Run: p.Quality.Mirror}}
	}
	return p.Verify
}
