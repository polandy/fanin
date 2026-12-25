// Package verify runs a project's fast verify tier in a run's worktree for the worker's fanin_verify tool
// (docs/dev/spec/worker-contract.md, SCENARIOS AW-17 to AW-20, AW-67 to AW-69).
package verify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/scope"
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
	// Reservations reads the series numbers a task holds; nil takes no renumbered file as in scope (CH-95).
	Reservations Reservations
}

// Reservations reads the numbers a task reserved, by series pattern (store.Store).
type Reservations interface {
	Reservations(ctx context.Context, id model.TaskID) (map[string][]int, error)
}

// InFlight counts a run's verify tier until end; its error refuses the tier before a step ran (internal/drain).
type InFlight interface {
	BeginVerify(run string) (end func(), err error)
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
// on the same clean commit is not run again; a step that runs is not cut when ctx ends, but none starts after it.
func (s *Service) Run(ctx context.Context, id model.RunID, token string) (faninmcp.VerifyResult, error) {
	run, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return faninmcp.VerifyResult{}, err
	}
	p, ok := s.d.Config.Current().Project(task.Project)
	steps := tierOf(p)
	notConfigured := fmt.Errorf("%w: project %q; add verify steps to projects/%s.yaml or run the "+
		"checks in the worktree", ErrNotConfigured, task.Project, task.Project)
	if !ok {
		return faninmcp.VerifyResult{}, notConfigured
	}
	p = s.d.OnHost(p, task)
	tree, ok, err := s.d.Tree(ctx, p, task, run.Hint)
	if err != nil {
		return faninmcp.VerifyResult{}, fmt.Errorf("verify: resolve the worktree of task %s: %w", task.ID, err)
	}
	if !ok {
		if len(steps) == 0 {
			return faninmcp.VerifyResult{}, notConfigured
		}
		return faninmcp.VerifyResult{}, fmt.Errorf("%w: run %q of project %q; run the checks in the sandbox",
			ErrNoWorktree, id, p.Name)
	}
	r, err := s.runner(p)
	if err != nil {
		return faninmcp.VerifyResult{}, err
	}
	log := s.d.Log.With("task_id", string(task.ID), "run_id", string(id), "project", p.Name)
	if res, err := s.scope(ctx, r, p, task, tree); err != nil || res.Outcome != faninmcp.OutcomePass {
		if err == nil {
			log.WarnContext(ctx, "verify: paths outside allowed_paths", "detail", res.Detail)
			err = s.d.Runs.ProgressAttrs(ctx, id, token, ProgressPrefix+string(res.Outcome),
				model.Attrs{model.AttrVerifyOutcome: string(res.Outcome)})
		}
		return res, err
	}
	if len(steps) == 0 {
		return faninmcp.VerifyResult{}, notConfigured
	}
	if s.d.InFlight != nil {
		end, err := s.d.InFlight.BeginVerify(string(id))
		if err != nil {
			return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q: %w", p.Name, err)
		}
		defer end()
	}
	st, err := s.state(ctx, r, p, tree)
	if err != nil && s.d.Book != nil {
		return faninmcp.VerifyResult{}, err
	}
	head := ""
	if s.d.Book != nil && st.clean {
		head = st.head
	}
	env := []string{hook.EnvProject + "=" + p.Name}
	if s.d.Temp != nil {
		dir, err := s.d.Temp(ctx, p.Host, id)
		if err != nil {
			return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q: %w", p.Name, err)
		}
		env = append(env, runtime.TempEnv(dir)...)
	}
	c := &tier{r: r, p: p, tree: tree, env: env, owner: string(id), st: st}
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

// scope compares the branch's changed paths with the task's allowed_paths, read now, with the matcher the gate's
// fanin/scope uses. A task without allowed_paths is not checked; a diff that cannot be read is an error.
func (s *Service) scope(ctx context.Context, r runtime.Runner, p config.Project, task model.Task, tree string) (faninmcp.VerifyResult,
	error) {
	pass := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}
	if len(task.AllowedPaths) == 0 {
		return pass, nil
	}
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "diff", "--name-only", "--no-renames", "-z",
		remote + "/" + p.Base + "...HEAD"}, Dir: tree, Timeout: scopeDiffTimeout})
	if err != nil {
		return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q: list the changed paths against %s/%s: %w; "+
			"fetch the base branch and try again", p.Name, remote, p.Base, err)
	}
	var files []string
	for f := range strings.SplitSeq(string(res.Stdout), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	out := scope.Outside(task.AllowedPaths, files)
	if len(out) == 0 {
		return pass, nil
	}
	patches, err := s.diffPatches(ctx, r, p, tree, slices.Concat(out, scope.RegistryFiles()))
	if err != nil {
		return faninmcp.VerifyResult{}, err
	}
	follow := scope.ImportFollowUps(task.AllowedPaths, out, patches)
	out = slices.DeleteFunc(out, func(o string) bool { return slices.Contains(follow, o) })
	facts := scope.Facts{Allowed: task.AllowedPaths, Text: task.Prompt, Shared: p.ScopeSharedPaths,
		Read: s.readFile(ctx, r, p, tree), List: s.listDir(ctx, r, p, tree)}
	if p.Quality != nil {
		facts.Guard = p.Quality.GuardPaths
	}
	if facts, err = s.renumberFacts(ctx, r, p, task, tree, facts, out, patches); err != nil {
		return faninmcp.VerifyResult{}, err
	}
	out, _, err = scope.Resolve(facts, out, patches)
	if err != nil {
		return faninmcp.VerifyResult{}, fmt.Errorf("verify: project %q: %w", p.Name, err)
	}
	if len(out) == 0 {
		return pass, nil
	}
	return faninmcp.VerifyResult{Outcome: faninmcp.OutcomeFail, Step: StepScope,
		Detail: fmt.Sprintf("changed paths outside allowed_paths: %d", len(out)),
		Log: "outside allowed_paths " + strings.Join(task.AllowedPaths, ", ") + ":\n" + strings.Join(out, "\n") +
			"\nRevert the change to each path (a rename or deletion counts by both paths), or report blocked with " +
			"reason needs_decision and widen_paths naming the paths; fanind then widens the scope or asks the owner."}, nil
}

// diffPatches reads the branch's diff of paths against the base (SCENARIOS SC-18, SC-21..SC-23).
func (s *Service) diffPatches(ctx context.Context, r runtime.Runner, p config.Project, tree string, paths []string) (
	[]forge.FilePatch, error) {
	argv := append([]string{gitProgram, "diff", "--no-renames", "-U0", remote + "/" + p.Base + "...HEAD", "--"}, paths...)
	res, err := r.Run(ctx, runtime.Cmd{Argv: argv, Dir: tree, Timeout: scopeDiffTimeout})
	if err != nil {
		return nil, fmt.Errorf("verify: project %q: read the diff of the paths outside allowed_paths: %w; "+
			"fetch the base branch and try again", p.Name, err)
	}
	if strings.TrimSpace(string(res.Stdout)) == "" {
		return nil, nil
	}
	patches, err := forge.SplitDiff(string(res.Stdout))
	if err != nil {
		return nil, fmt.Errorf("verify: project %q: %w", p.Name, err)
	}
	return patches, nil
}

// renumberFacts adds to facts the series and the numbers task holds where p reserves numbers, and marks in patches
// the outside series files git detects as renamed, with its default similarity (SCENARIOS CH-95).
func (s *Service) renumberFacts(ctx context.Context, r runtime.Runner, p config.Project, task model.Task, tree string,
	facts scope.Facts, out []string, patches []forge.FilePatch) (scope.Facts, error) {
	if !p.ReserveNumbers || s.d.Reservations == nil {
		return facts, nil
	}
	series, err := clash.ParseSeries(p.ClashSeries)
	if err != nil {
		return scope.Facts{}, fmt.Errorf("verify: project %q clash_series: %w", p.Name, err)
	}
	if !scope.InSeries(series, out) {
		return facts, nil
	}
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "diff", "-M", "--name-status", "-z", "--diff-filter=R",
		remote + "/" + p.Base + "...HEAD"}, Dir: tree, Timeout: scopeDiffTimeout})
	if err != nil {
		return scope.Facts{}, fmt.Errorf("verify: project %q: list the renamed paths against %s/%s: %w; "+
			"fetch the base branch and try again", p.Name, remote, p.Base, err)
	}
	fields := strings.Split(strings.TrimSuffix(string(res.Stdout), "\x00"), "\x00")
	for i := 0; i+2 < len(fields); i += 3 {
		for j := range patches {
			if patches[j].Path == fields[i+2] {
				patches[j].From = fields[i+1]
			}
		}
	}
	facts.Series = series
	facts.Reserved = func() (map[string][]int, error) { return s.d.Reservations.Reservations(ctx, task.ID) }
	return facts, nil
}

// step runs one step, under the host lease when it is heavy, and settles its pass. The step runs until it ends,
// its limit or fanind's stop, also when ctx ends meanwhile: the work of a caller that hung up is kept (AW-69).
func (s *Service) step(ctx context.Context, c *tier, step config.VerifyStep) (faninmcp.VerifyResult, error) {
	limit := c.p.VerifyTimeout.Std()
	run, cancel := s.detached(ctx)
	defer cancel()
	if step.Heavy {
		release, err := s.d.Leases.Take(ctx, s.d.Clock, c.p.Host, c.owner, limit)
		var busy *BusyError
		if errors.As(err, &busy) {
			return faninmcp.VerifyResult{Outcome: faninmcp.OutcomeBusy, Step: step.Name, Detail: fmt.Sprintf(
				"another heavy verify step holds host %s; waited %s, place %d of %d in the queue, kept for %s: call %s again",
				c.p.Host, limit, busy.Place, busy.Waiting, KeepPlace, faninmcp.ToolVerify)}, nil
		}
		if err != nil {
			return faninmcp.VerifyResult{}, err
		}
		defer release()
		if s.d.Passed != nil {
			// The wait may have been long: the tree may have moved, or another call passed this step meanwhile.
			s.reread(run, c)
			if s.reused(c, step) {
				return faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}, nil
			}
		}
	}
	res, err := c.r.Run(run, runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, step.Run}, Dir: c.tree,
		Env: c.env, Timeout: limit})
	out := faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}
	var exit *runtime.ExitError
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
