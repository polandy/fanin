package hc

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/screen"
)

// AgentNamePattern is hc's terminal name rule, the agent rule of SCENARIOS SP-14.
var AgentNamePattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// pathScript puts its first argument on PATH and execs the rest, so claude stays the terminal's own program.
const pathScript = `PATH="$0:$PATH" exec "$@"`

// claudeProgram is the agent hc runs.
const claudeProgram = runtime.KindClaude

// runAnswer is what `hc run` says about the new terminal.
type runAnswer struct {
	Address  string `json:"address"`
	State    string `json:"state"`
	ExitCode *int   `json:"exit_code"`
}

// Start runs claude in a new hc terminal with the prompt as its first argument and returns once it works (HC-1..HC-6).
func (r *Runtime) Start(ctx context.Context, spec runtime.RunSpec) (runtime.RunHandle, error) {
	if err := r.validate(spec); err != nil {
		return runtime.RunHandle{}, err
	}
	h := runtime.RunHandle{TaskID: spec.TaskID, RunID: spec.RunID, Project: spec.Project, Host: spec.Host,
		Agent: spec.Agent, Runtime: runtime.RuntimeHC}
	a, err := r.run(ctx, spec)
	if err != nil {
		return h, err
	}
	h.Pane = qualify(spec.Host, a.Address)
	if err := r.ready(ctx, spec, h, a); err != nil {
		return h, r.closeFailed(ctx, h, err)
	}
	return h, nil
}

func (r *Runtime) validate(s runtime.RunSpec) error {
	if s.Kind != "" && s.Kind != runtime.KindClaude {
		return fmt.Errorf("%w: RunSpec.Kind %q for agent %q; hc runs %s only, use worker_runtime herdr", runtime.ErrInvalidSpec,
			s.Kind, s.Agent, runtime.KindClaude)
	}
	for _, f := range []struct{ key, value string }{
		{"Project", s.Project}, {"Worktree", s.Worktree}, {"Agent", s.Agent}, {"Prompt", s.Prompt}, {"MCPConfig", s.MCPConfig},
	} {
		if f.value == "" {
			return fmt.Errorf("%w: RunSpec.%s is empty; set it for agent %q", runtime.ErrInvalidSpec, f.key, s.Agent)
		}
	}
	if !AgentNamePattern.MatchString(s.Agent) {
		return fmt.Errorf("%w: RunSpec.Agent %q is no hc terminal name (%s); derive it with sched.AgentName",
			runtime.ErrInvalidSpec, s.Agent, AgentNamePattern)
	}
	if err := s.Endpoint.Ready(!remote(s.Host)); err != nil {
		return fmt.Errorf("agent %q: %w", s.Agent, err)
	}
	return r.validateRemote(s)
}

// validateRemote refuses a remote spec whose paths lie under the control host's run directory (RH-16).
func (r *Runtime) validateRemote(s runtime.RunSpec) error {
	if !remote(s.Host) || r.cfg.LocalRunDir == "" {
		return nil
	}
	root := filepath.Clean(r.cfg.LocalRunDir)
	paths := []struct{ key, value string }{
		{"Worktree", s.Worktree}, {"MCPConfig", s.MCPConfig}, {"Settings", s.Settings}, {"SkillDir", s.SkillDir},
		{"PathDir", s.PathDir},
	}
	if e := s.Endpoint; e != nil {
		paths = append(paths, struct{ key, value string }{"Endpoint.ConfigDir", e.ConfigDir},
			struct{ key, value string }{"Endpoint.KeyFile", e.KeyFile})
	}
	for _, f := range paths {
		if f.value == "" {
			continue
		}
		if p := filepath.Clean(f.value); p == root || strings.HasPrefix(p, root+string(filepath.Separator)) {
			return fmt.Errorf("%w: RunSpec.%s %q of agent %q on host %q is under the control host's run directory %q; "+
				"pass the path on the host", runtime.ErrInvalidSpec, f.key, f.value, s.Agent, s.Host, root)
		}
	}
	return nil
}

func remote(host string) bool { return host != "" && host != LocalHost }

// runArgv is `hc run` with the run's labels and claude's command line after the `--`.
func runArgv(s runtime.RunSpec) []string {
	argv := []string{"run", "--bg", "--json", "--no-parent", "--no-notify"}
	if remote(s.Host) {
		argv = append(argv, "--on", s.Host)
	}
	argv = append(argv, "--name", s.Agent, "--cwd", s.Worktree, "--label", LabelTask+"="+string(s.TaskID),
		"--label", LabelRun+"="+string(s.RunID), "--label", LabelProject+"="+s.Project, "--")
	if env := append(runtime.ClaudeTempEnv(s.TempDir), s.Endpoint.Env()...); len(env) > 0 {
		argv = append(append(argv, "env"), env...)
	}
	if s.PathDir != "" {
		argv = append(argv, "sh", "-c", pathScript, s.PathDir)
	}
	return append(argv, s.Endpoint.Wrap(claudeArgv(s))...)
}

// claudeArgv is claude's command line with the prompt as its last argument.
func claudeArgv(s runtime.RunSpec) []string {
	argv := []string{claudeProgram, "--permission-mode", s.PermissionMode(), "--strict-mcp-config",
		"--mcp-config", s.MCPConfig}
	if s.Settings != "" {
		argv = append(argv, "--settings", s.Settings)
	}
	if s.SkillDir != "" {
		argv = append(argv, "--add-dir", s.SkillDir)
	}
	if m := s.ModelArg(); m != "" {
		argv = append(argv, "--model", m)
	}
	return append(argv, "--name", s.SessionName(), strings.ToValidUTF8(s.Prompt, ""))
}

// run creates the terminal, retrying what may pass (SCENARIOS SP-2, SP-3, SP-15, HC-2).
func (r *Runtime) run(ctx context.Context, spec runtime.RunSpec) (runAnswer, error) {
	argv := runArgv(spec)
	for attempt := 1; ; attempt++ {
		out, runErr := r.hc(ctx, argv...)
		if runErr == nil {
			var a runAnswer
			if runErr = decode(out, &a); runErr == nil {
				if a.Address == "" {
					return a, fmt.Errorf("%w: hc run for %s answered no address: %s", runtime.ErrOddAnswer, spec.Agent, tail(out))
				}
				return a, nil
			}
		}
		if errors.Is(runErr, runtime.ErrProgramMissing) {
			return runAnswer{}, fmt.Errorf("%w: %s is not on the PATH of the fanind service; add its directory to the unit's path: %w",
				runtime.ErrStartFailed, Program, runErr)
		}
		switch k := hcKind(runErr); k {
		case kindNameTaken:
			return r.adopt(ctx, spec, runErr)
		case kindInvalidParams, kindInvalidTemplate, kindConfig:
			return runAnswer{}, fmt.Errorf("%w: hc refused agent %q with %s: %w", runtime.ErrInvalidSpec, spec.Agent, k, runErr)
		case kindMachineUnknown:
			return runAnswer{}, fmt.Errorf("%w: hc knows no machine %q; run hc machine add %s or fix the project's host: %w",
				runtime.ErrInvalidSpec, spec.Host, spec.Host, runErr)
		}
		if attempt >= r.cfg.StartTries {
			return runAnswer{}, fmt.Errorf("%w: hc run for %s after %d tries: %w", runtime.ErrStartFailed, spec.Agent,
				r.cfg.StartTries, runErr)
		}
		r.logger.WarnContext(ctx, "hc run failed, retrying", "task_id", spec.TaskID, "run_id", spec.RunID,
			"project", spec.Project, "agent", spec.Agent, "attempt", attempt, "error", runErr)
		if err := r.wait(ctx, r.cfg.StartInterval); err != nil {
			return runAnswer{}, err
		}
	}
}

// adopt takes over a live terminal of the same name that carries this run's label; any other is ErrAgentTaken.
func (r *Runtime) adopt(ctx context.Context, spec runtime.RunSpec, runErr error) (runAnswer, error) {
	target := spec.Agent
	if remote(spec.Host) {
		target = spec.Host + "/" + spec.Agent
	}
	t, err := r.get(ctx, target)
	if err != nil {
		return runAnswer{}, fmt.Errorf("%w: status of %s unknown, no second worker started; check hc: %w",
			runtime.ErrStatusUnknown, target, err)
	}
	if t.State != StateLive || t.Labels[LabelRun] != string(spec.RunID) || t.Address == "" {
		return runAnswer{}, fmt.Errorf("%w: %s already lives in terminal %s (%s=%q): %w", runtime.ErrAgentTaken, target,
			t.Address, LabelRun, t.Labels[LabelRun], runErr)
	}
	return runAnswer{Address: t.Address, State: t.State}, nil
}

// ready waits for claude's first report and nudges an idle claude until it works (HC-3..HC-5, SP-6).
func (r *Runtime) ready(ctx context.Context, spec runtime.RunSpec, h runtime.RunHandle, a runAnswer) error {
	if a.State == StateFinished {
		return r.finishedEarly(ctx, h, a.ExitCode)
	}
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lines, err := r.streamer.Stream(sctx, eventsCmd(h.Pane))
	if err != nil {
		return fmt.Errorf("%w: cannot read the events of terminal %s: %w", runtime.ErrStartFailed, h.Pane, err)
	}
	window := r.clock.After(r.cfg.ReadyWindow)
	var check <-chan time.Time
	checks, state := 0, ""
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("hc: waiting for terminal %s: %w", h.Pane, ctx.Err())
		case <-window:
			return r.noReport(ctx, spec, h)
		case <-check:
			if checks++; checks >= r.cfg.WorkChecks {
				return fmt.Errorf("%w: %s in terminal %s after %d checks (status %s)", runtime.ErrNotWorking, h.Agent, h.Pane,
					checks, state)
			}
			if err := r.kick(ctx, spec, h); err != nil {
				return err
			}
			check = r.clock.After(r.cfg.WorkCheckInterval)
		case text, ok := <-lines:
			if !ok {
				return fmt.Errorf("%w: the events of terminal %s ended before claude reported", runtime.ErrStartFailed, h.Pane)
			}
			l, err := parse(text)
			switch {
			case err != nil:
				return err
			case l.kind == lineGone:
				return r.finishedEarly(ctx, h, l.exitCode)
			case l.kind == lineEnd:
				return fmt.Errorf("%w: hc lost terminal %s before claude reported", runtime.ErrStartFailed, h.Pane)
			case l.kind != lineStatus || !l.reported:
				continue
			}
			state = l.root.State
			switch state {
			case StatusWorking, StatusBlocked:
				return nil
			case StatusError:
				return r.screenFailure(ctx, h, "claude reported an error")
			}
			if check == nil {
				if err := r.kick(ctx, spec, h); err != nil {
					return err
				}
				check = r.clock.After(r.cfg.WorkCheckInterval)
			}
		}
	}
}

func eventsCmd(addr string) runtime.Cmd {
	return runtime.Cmd{Argv: []string{Program, "events", "--json", "--terminal", addr}}
}

// kick resends the prompt into an empty input box, or presses Enter on text left in it; half the prompt gets
// neither (SCENARIOS SP-6, AW-63).
func (r *Runtime) kick(ctx context.Context, spec runtime.RunSpec, h runtime.RunHandle) error {
	text, err := r.readScreen(ctx, h.Pane, InputLines)
	if err != nil {
		return err
	}
	if screen.EmptyClaudeInput.MatchString(text) {
		_, err := r.deliver(ctx, h, spec.Prompt, true)
		return err
	}
	if screen.Unsent(text, spec.Prompt) && !screen.Collapsed(text, spec.Prompt) {
		return nil
	}
	return r.Press(ctx, h, KeyEnter)
}

// finishedEarly is the start failure of a terminal that ended before claude reported (HC-4).
func (r *Runtime) finishedEarly(ctx context.Context, h runtime.RunHandle, code *int) error {
	exit := "unknown"
	if code != nil {
		exit = fmt.Sprint(*code)
	}
	return r.screenFailure(ctx, h, "terminal finished with exit code "+exit+" before claude reported")
}

// screenFailure is ErrStartFailed with what and the last screen lines.
func (r *Runtime) screenFailure(ctx context.Context, h runtime.RunHandle, what string) error {
	text, err := r.readScreen(ctx, h.Pane, TrustDialogLines)
	if err != nil {
		return fmt.Errorf("%w: %s %s: %s; screen unread: %w", runtime.ErrStartFailed, h.Agent, h.Pane, what, err)
	}
	return fmt.Errorf("%w: %s %s: %s; last screen lines:\n%s", runtime.ErrStartFailed, h.Agent, h.Pane, what, text)
}

// noReport tells claude's trust dialog, which leaves the terminal to the owner, from a start that never reported (HC-5).
func (r *Runtime) noReport(ctx context.Context, spec runtime.RunSpec, h runtime.RunHandle) error {
	text, err := r.readScreen(ctx, h.Pane, TrustDialogLines)
	if err != nil {
		return fmt.Errorf("%w: %s %s reported nothing within %s; screen unread: %w", runtime.ErrStartFailed, h.Agent, h.Pane,
			r.cfg.ReadyWindow, err)
	}
	if strings.Contains(text, screen.TrustDialog) {
		return fmt.Errorf("%w: claude does not trust %s yet: answer the dialog in terminal %s (hc attach %s), then stop it and rerun",
			runtime.ErrTrustDialog, spec.Worktree, h.Pane, h.Pane)
	}
	return fmt.Errorf("%w: %s %s reported nothing within %s; last screen lines:\n%s", runtime.ErrStartFailed, h.Agent, h.Pane,
		r.cfg.ReadyWindow, text)
}

// closeFailed stops the terminal a failed start leaves behind, except one with a trust dialog for the owner (SP-16, HC-6).
func (r *Runtime) closeFailed(ctx context.Context, h runtime.RunHandle, err error) error {
	if errors.Is(err, runtime.ErrTrustDialog) {
		return err
	}
	if serr := r.Stop(context.WithoutCancel(ctx), h); serr != nil {
		return fmt.Errorf("%w; stop it by hand: %w", err, serr)
	}
	return err
}
