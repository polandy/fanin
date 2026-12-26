// Package herdr is the WorkerRuntime adapter that runs workers in herdr panes (concept D2, docs/dev/spec/runtime-herdr.md).
package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/screen"
)

// The start and prompt limits (see SCENARIOS SP-2, SP-6).
const (
	DefaultStartTries        = 8
	DefaultStartTimeout      = 120 * time.Second
	DefaultStartInterval     = 120 * time.Second
	DefaultShellPause        = 5 * time.Second
	DefaultWorkChecks        = 10
	DefaultWorkCheckInterval = 3 * time.Second
	// TrustDialogLines and InputLines are how many pane lines the dialog and input box checks read.
	TrustDialogLines = 30
	InputLines       = 6
	// AnswerTail caps how much of an odd herdr answer an error quotes.
	AnswerTail = 200
)

// AgentNamePattern is what herdr accepts as an agent name (SCENARIOS SP-14).
var AgentNamePattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// validationError is herdr's code for an argument it refuses; such a start is never retried (SCENARIOS SP-15).
var validationError = regexp.MustCompile(`invalid_[a-z_]+`)

// emptyInput matches each agent kind's input box when the prompt paste got lost.
var emptyInput = map[string]*regexp.Regexp{
	runtime.KindClaude:   screen.EmptyClaudeInput,
	runtime.KindOpencode: regexp.MustCompile(`┃ +Ask anything`),
}

// The herdr program, its words and flags.
const (
	Program     = "herdr"
	FlagMachine = "--machine"
	AgentKind   = runtime.KindClaude
	// PathCommand prepends a directory to the pane shell's PATH; %s is the directory.
	PathCommand = "set -gx PATH %s $PATH"
	// EnvCommand exports one variable in the pane's shell: its name, then its quoted value.
	EnvCommand    = "set -gx %s '%s'"
	KeyEnter      = "enter"
	permissionArg = "auto"
)

// The agent statuses the adapter switches on; Gone marks an agent herdr no longer lists.
const (
	StatusWorking = string(model.RunWorking)
	StatusBlocked = "blocked"
	StatusIdle    = "idle"
	StatusDone    = string(model.TaskDone)
	StatusGone    = "gone"
	// StatusUnknown names a status an error could not read.
	StatusUnknown = "unknown"
)

// Config holds the adapter's limits; DefaultConfig gives the scenario values.
type Config struct {
	StartTries        int
	StartTimeout      time.Duration
	StartInterval     time.Duration
	ShellPause        time.Duration
	WorkChecks        int
	WorkCheckInterval time.Duration
	PollInterval      time.Duration
	ReadRetries       int
	ReadRetryInterval time.Duration
	// StallSlice times StallSlices of an unchanged pane is a quiet stall; MaxBGWaits slices cap a live footer's hold.
	StallSlice    time.Duration
	StallSlices   int
	BGShellWindow time.Duration
	MaxBGWaits    int
	// UnsentEnters Enters follow each fanin text left in the input box; SubmitGrace waits for work after one.
	UnsentEnters int
	SubmitGrace  time.Duration
	// Acks reads the run's beats; nil checks no acknowledgement. AckWait is the window per paste and re-send (AW-62).
	Acks    runtime.Acks
	AckWait time.Duration
}

// DefaultConfig returns the limits of SCENARIOS SP-2, SP-6, AW-3 to AW-8 and AW-62.
func DefaultConfig() Config {
	return Config{
		StartTries:        DefaultStartTries,
		StartTimeout:      DefaultStartTimeout,
		StartInterval:     DefaultStartInterval,
		ShellPause:        DefaultShellPause,
		WorkChecks:        DefaultWorkChecks,
		WorkCheckInterval: DefaultWorkCheckInterval,
		PollInterval:      DefaultPollInterval,
		ReadRetries:       DefaultReadRetries,
		ReadRetryInterval: DefaultReadRetryInterval,
		StallSlice:        DefaultStallSlice,
		StallSlices:       DefaultStallSlices,
		BGShellWindow:     DefaultBGShellWindow,
		MaxBGWaits:        DefaultMaxBGWaits,
		UnsentEnters:      DefaultUnsentEnters,
		SubmitGrace:       DefaultSubmitGrace,
		AckWait:           runtime.DefaultAckWait,
	}
}

// Runtime drives herdr through a runtime.Runner.
type Runtime struct {
	runner runtime.Runner
	clock  clock.Clock
	logger *slog.Logger
	cfg    Config
	mu     sync.Mutex
	// prompted is when fanin last sent each agent input, keyed by host and agent; inputs counts those inputs.
	prompted map[string]time.Time
	inputs   map[string]int
	// sent is the text fanin last pasted into each agent, keyed like prompted (AW-48); pastes counts the pastes and
	// pastedAt is when the last one went out (AW-62).
	sent     map[string]string
	pastes   map[string]int
	pastedAt map[string]time.Time
}

var _ runtime.WorkerRuntime = (*Runtime)(nil)

// New returns a herdr runtime.
func New(runner runtime.Runner, clk clock.Clock, logger *slog.Logger, cfg Config) *Runtime {
	return &Runtime{runner: runner, clock: clk, logger: logger, cfg: cfg, prompted: map[string]time.Time{}, inputs: map[string]int{},
		sent: map[string]string{}, pastes: map[string]int{}, pastedAt: map[string]time.Time{}}
}

// Start finds or creates the project's workspace, opens a tab, starts claude and sends the prompt (SCENARIOS SP-1..SP-6).
func (r *Runtime) Start(ctx context.Context, spec runtime.RunSpec) (runtime.RunHandle, error) {
	if err := validate(spec); err != nil {
		return runtime.RunHandle{}, err
	}
	h := runtime.RunHandle{TaskID: spec.TaskID, RunID: spec.RunID, Project: spec.Project, Host: spec.Host, Agent: spec.Agent}
	var err error
	if h.Workspace, err = r.workspace(ctx, spec); err != nil {
		return h, err
	}
	if h.Tab, h.Pane, err = r.tab(ctx, spec, h.Workspace); err != nil {
		return h, err
	}
	if err := r.run(ctx, spec, h); err != nil {
		return h, r.closeFailed(ctx, h, err)
	}
	return h, nil
}

// run starts the agent in the fresh pane of h and prompts it until it works.
func (r *Runtime) run(ctx context.Context, spec runtime.RunSpec, h runtime.RunHandle) error {
	// The fresh shell needs a moment before it sits at its prompt.
	if err := r.wait(ctx, r.cfg.ShellPause); err != nil {
		return err
	}
	if spec.PathDir != "" {
		if _, err := r.herdr(ctx, h.Host, "pane", "run", h.Pane, fmt.Sprintf(PathCommand, spec.PathDir)); err != nil {
			return fmt.Errorf("cannot put %s on PATH in pane %s: %w", spec.PathDir, h.Pane, err)
		}
	}
	if env := runtime.ClaudeTempEnv(spec.TempDir); len(env) > 0 {
		if _, err := r.herdr(ctx, h.Host, "pane", "run", h.Pane, exports(env)); err != nil {
			return fmt.Errorf("cannot set the temp directory %s in pane %s: %w", spec.TempDir, h.Pane, err)
		}
	}
	if err := r.startAgent(ctx, spec, h); err != nil {
		return err
	}
	if err := r.paste(ctx, h, spec.Prompt); err != nil {
		return err
	}
	return r.awaitWorking(ctx, h, spec)
}

// fishQuote escapes a value for fish's single quotes.
var fishQuote = strings.NewReplacer(`\`, `\\`, `'`, `\'`)

// exports is the shell line that exports every KEY=value of env.
func exports(env []string) string {
	cmds := make([]string, 0, len(env))
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		cmds = append(cmds, fmt.Sprintf(EnvCommand, name, fishQuote.Replace(value)))
	}
	return strings.Join(cmds, "; ")
}

// closeFailed closes the pane a failed start leaves behind, except one with a trust dialog for the owner
// (SCENARIOS SP-2, SP-16).
func (r *Runtime) closeFailed(ctx context.Context, h runtime.RunHandle, err error) error {
	if errors.Is(err, runtime.ErrTrustDialog) {
		return err
	}
	if cerr := r.closePane(context.WithoutCancel(ctx), h); cerr != nil {
		return fmt.Errorf("%w; close it by hand: %w", err, cerr)
	}
	return err
}

func validate(s runtime.RunSpec) error {
	if _, ok := emptyInput[kind(s)]; !ok {
		return fmt.Errorf("%w: RunSpec.Kind %q for agent %q; use %s or %s", runtime.ErrInvalidSpec, s.Kind, s.Agent,
			runtime.KindClaude, runtime.KindOpencode)
	}
	fields := []struct{ key, value string }{
		{"Project", s.Project}, {"Worktree", s.Worktree}, {"Agent", s.Agent}, {"Prompt", s.Prompt},
	}
	if kind(s) == runtime.KindClaude {
		fields = append(fields, struct{ key, value string }{"MCPConfig", s.MCPConfig})
	}
	for _, f := range fields {
		if f.value == "" {
			return fmt.Errorf("%w: RunSpec.%s is empty; set it for agent %q", runtime.ErrInvalidSpec, f.key, s.Agent)
		}
	}
	if !AgentNamePattern.MatchString(s.Agent) {
		return fmt.Errorf("%w: RunSpec.Agent %q is no herdr agent name (%s); derive it with sched.AgentName",
			runtime.ErrInvalidSpec, s.Agent, AgentNamePattern)
	}
	return nil
}

func (r *Runtime) workspace(ctx context.Context, spec runtime.RunSpec) (string, error) {
	out, err := r.herdr(ctx, spec.Host, "workspace", "list")
	if err != nil {
		return "", fmt.Errorf("cannot list the herdr workspaces: %w", err)
	}
	var list struct {
		Result struct {
			Workspaces []struct {
				Label       string `json:"label"`
				WorkspaceID string `json:"workspace_id"`
			} `json:"workspaces"`
		} `json:"result"`
	}
	if err := decode(out, &list); err != nil {
		return "", fmt.Errorf("herdr workspace list: %w", err)
	}
	for _, w := range list.Result.Workspaces {
		if w.Label == spec.Project && w.WorkspaceID != "" {
			return w.WorkspaceID, nil
		}
	}
	out, err = r.herdr(ctx, spec.Host, "workspace", "create", "--cwd", spec.Worktree, "--label", spec.Project, "--no-focus")
	if err != nil {
		return "", fmt.Errorf("cannot create the herdr workspace %s: %w", spec.Project, err)
	}
	var created struct {
		Result struct {
			Workspace struct {
				WorkspaceID string `json:"workspace_id"`
			} `json:"workspace"`
		} `json:"result"`
	}
	if err := decode(out, &created); err != nil || created.Result.Workspace.WorkspaceID == "" {
		return "", fmt.Errorf("%w: herdr workspace create for %s: %s", runtime.ErrOddAnswer, spec.Project, tail(out))
	}
	return created.Result.Workspace.WorkspaceID, nil
}

func (r *Runtime) tab(ctx context.Context, spec runtime.RunSpec, ws string) (tab, pane string, err error) {
	out, err := r.herdr(ctx, spec.Host, "tab", "create", "--workspace", ws, "--cwd", spec.Worktree,
		"--label", spec.Agent, "--no-focus")
	if err != nil {
		return "", "", fmt.Errorf("cannot create a tab in workspace %s: %w", ws, err)
	}
	var created struct {
		Result struct {
			Tab struct {
				TabID string `json:"tab_id"`
			} `json:"tab"`
			RootPane struct {
				PaneID string `json:"pane_id"`
			} `json:"root_pane"`
		} `json:"result"`
	}
	if err := decode(out, &created); err != nil || created.Result.Tab.TabID == "" || created.Result.RootPane.PaneID == "" {
		return "", "", fmt.Errorf("%w: herdr tab create in workspace %s: %s", runtime.ErrOddAnswer, ws, tail(out))
	}
	return created.Result.Tab.TabID, created.Result.RootPane.PaneID, nil
}

func kind(s runtime.RunSpec) string {
	if s.Kind == "" {
		return runtime.KindClaude
	}
	return s.Kind
}

// startArgv is `agent start` with claude's flags, or opencode's sandbox label, after the `--`.
func (r *Runtime) startArgv(spec runtime.RunSpec, pane string) []string {
	argv := []string{"agent", "start", spec.Agent, "--pane", pane,
		"--timeout", strconv.FormatInt(r.cfg.StartTimeout.Milliseconds(), 10), "--kind", kind(spec), "--"}
	if kind(spec) == runtime.KindOpencode {
		return append(argv, spec.Project)
	}
	argv = append(argv, "--permission-mode", permissionArg, "--strict-mcp-config", "--mcp-config", spec.MCPConfig)
	if spec.Settings != "" {
		argv = append(argv, "--settings", spec.Settings)
	}
	if spec.SkillDir != "" {
		argv = append(argv, "--add-dir", spec.SkillDir)
	}
	if spec.Model != "" {
		argv = append(argv, "--model", spec.Model)
	}
	return append(argv, "--name", spec.SessionName())
}

func (r *Runtime) startAgent(ctx context.Context, spec runtime.RunSpec, h runtime.RunHandle) error {
	argv := r.startArgv(spec, h.Pane)
	for attempt := 1; ; attempt++ {
		_, startErr := r.herdr(ctx, h.Host, argv...)
		if startErr == nil {
			return nil
		}
		if code := validationError.FindString(startErr.Error()); code != "" {
			return fmt.Errorf("%w: herdr refused agent %q with %s: %w", runtime.ErrInvalidSpec, h.Agent, code, startErr)
		}
		// herdr's answer can fail after the agent was created: a listed agent is started, never started twice.
		st, err := r.agentState(ctx, h.Host, h.Agent)
		if err != nil {
			return err
		}
		if st.Status != StatusGone {
			if st.Pane == h.Pane {
				return nil
			}
			return fmt.Errorf("%w: %s already lives in pane %s, not %s: %w",
				runtime.ErrAgentTaken, h.Agent, st.Pane, h.Pane, startErr)
		}
		text, err := r.readPane(ctx, h.Host, h.Pane, TrustDialogLines)
		if err != nil {
			return err
		}
		if strings.Contains(text, screen.TrustDialog) {
			return fmt.Errorf("%w: claude does not trust %s yet: answer the dialog in pane %s (tab %s), then close it and rerun",
				runtime.ErrTrustDialog, spec.Worktree, h.Pane, h.Tab)
		}
		if attempt >= r.cfg.StartTries {
			return fmt.Errorf("%w in pane %s after %d tries: %w",
				runtime.ErrStartFailed, h.Pane, r.cfg.StartTries, startErr)
		}
		r.logger.WarnContext(ctx, "herdr agent start failed, retrying", "task_id", spec.TaskID, "run_id", spec.RunID,
			"project", spec.Project, "agent", h.Agent, "pane", h.Pane, "attempt", attempt, "error", startErr)
		if err := r.wait(ctx, r.cfg.StartInterval); err != nil {
			return err
		}
	}
}

func (r *Runtime) wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return fmt.Errorf("herdr: waiting %s: %w", d, ctx.Err())
	case <-r.clock.After(d):
		return nil
	}
}

// herdr runs one herdr command on host and returns its stdout.
func (r *Runtime) herdr(ctx context.Context, host string, args ...string) ([]byte, error) {
	argv := []string{Program}
	if host != "" {
		argv = append(argv, FlagMachine, host)
	}
	res, err := r.runner.Run(ctx, runtime.Cmd{Argv: append(argv, args...), Timeout: r.limit(args)})
	if err != nil {
		return nil, fmt.Errorf("herdr %s: %w", strings.Join(args[:min(2, len(args))], " "), err)
	}
	return res.Stdout, nil
}

func decode(out []byte, v any) error {
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("%w: %s: %w", runtime.ErrOddAnswer, tail(out), err)
	}
	return nil
}

func tail(out []byte) string {
	s := strings.TrimSpace(string(out))
	if len(s) > AnswerTail {
		s = runtime.CutHead(s, AnswerTail)
	}
	return s
}
