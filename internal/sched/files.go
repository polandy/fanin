package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/ownermcp"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// The run directory layout and the worker's MCP server entry.
const (
	MCPConfigName = "mcp.json"
	// ClosedName marks a run directory whose worker was closed; the reaper skips it (WD-23).
	ClosedName    = "worker.closed"
	MCPServerName = faninmcp.MCPServerName
	WorkerMCPArg  = "worker-mcp"
	// SettingsName is the Claude settings file whose status line sends the worker's usage (SCENARIOS AW-14).
	SettingsName   = "settings.json"
	StatusLineType = "command"
	// OpencodeConfigName is the opencode config that denies the worker the owner's commands (SCENARIOS SP-13).
	OpencodeConfigName = "opencode.json"
	opencodeDeny       = "deny"
	WorkerUsageArg     = "worker-usage"
	// WorkerHookArg is the fanin subcommand each of the run's Claude hooks runs (SCENARIOS AW-21, AW-22).
	WorkerHookArg = "worker-hook"
	// HookType is the kind of each of the run's Claude hooks.
	HookType = "command"
	// HookTimeoutSec bounds one hook command in Claude Code, in seconds.
	HookTimeoutSec = 10
	// DefaultCommand is the fanin CLI the worker's MCP server runs, found on PATH.
	DefaultCommand = "fanin"
	dirPerm        = 0o700
	filePerm       = 0o600
)

// RunFiles writes what a run needs on disk before its start and returns its MCP config and settings files; it
// also marks a run's worker closed and lists the runs not marked (WD-23).
type RunFiles interface {
	// env is added to the Claude session's environment (SCENARIOS VF-59); nil adds nothing.
	Prepare(ctx context.Context, p config.Project, run model.Run, env map[string]string) (RunPaths, error)
	// CarryRules adds the deny and ask rules of the repository in worktree to the settings file Prepare wrote for run;
	// a file whose rules cannot be read is an error (SCENARIOS MC-23).
	CarryRules(ctx context.Context, p config.Project, run model.RunID, worktree string) error
	// RunDir is the run directory Prepare creates for run.
	RunDir(run model.RunID) string
	// RemoveRunDir deletes the run directory at path with its files; one gone already is nil (SCENARIOS SW-6).
	RemoveRunDir(path string) error
	// RemoveRemoteRunDir deletes the run directory of run on p's worker host; one gone already is nil (SCENARIOS RH-26).
	RemoveRemoteRunDir(ctx context.Context, p config.Project, run model.RunID) error
	Live() ([]model.RunID, error)
	Closed(id model.RunID) error
}

// RunPaths are the files Prepare wrote for one run.
type RunPaths struct {
	MCPConfig string
	Settings  string
	// OpencodeConfig is the opencode config with the same denials as Settings.
	OpencodeConfig string
}

// deniedClaude are the permission rules that keep a Claude worker from approving its own work, force-pushing,
// pushing to the base branch or touching release files (SCENARIOS GD-3, GD-6).
var deniedClaude = append([]string{
	"Bash(fanin answer *)", "Bash(fanin task *)", "Bash(fanin autonomy *)", "Bash(fanin away *)", "Bash(gh pr merge *)",
	"Bash(gh api *statuses*)",
	"mcp__" + ownermcp.ServerName + "__" + ownermcp.ToolAnswer,
	"Bash(git push *--force)", "Bash(git push *--force *)", "Bash(git push *-f)", "Bash(git push *-f *)",
	"Bash(git push * main)", "Bash(git push * master)", "Bash(git push *:main)", "Bash(git push *:master)",
}, editRules(ReleaseFiles)...)

// ReleaseFiles are the release files and lockfiles no worker edits, moves or removes (SCENARIOS GD-3, PM-13).
var ReleaseFiles = []string{
	"**/CHANGELOG*", "**/.release-please-manifest.json", "**/package-lock.json", "**/pnpm-lock.yaml", "**/yarn.lock",
	"**/Cargo.lock", "**/flake.lock", "**/poetry.lock", "**/uv.lock", "**/Gemfile.lock",
}

// editRules are the Edit deny rules of globs.
func editRules(globs []string) []string {
	out := make([]string, len(globs))
	for i, g := range globs {
		out[i] = "Edit(" + g + ")"
	}
	return out
}

// deniedOpencode are the same commands as opencode bash patterns, plus the owner MCP server's tools.
var deniedOpencode = []string{"fanin answer*", "fanin task*", "fanin autonomy*", "fanin away*", "gh pr merge*",
	"gh api *statuses*"}

// Files writes each run's MCP config and Claude settings into <Dir>/<run ID>/, the run directory that also takes
// result.json.
type Files struct {
	Dir       string
	DaemonURL string
	// Command is the fanin CLI; empty means DefaultCommand.
	Command string
	// Kinds are the worker kinds by name; a kind with a 1h cache_ttl switches the 1h prompt cache on (SCENARIOS SF-46).
	Kinds map[string]config.WorkerKind
	// Remotes are the worker hosts by hosts.yaml name; a project on another host than local needs its entry (RH-11).
	Remotes map[string]RemoteHost
	// Write writes one local file; nil means atomicfile.Write, which syncs it.
	Write func(path string, data []byte, perm os.FileMode) error
}

// EnvPromptCache1H is the Claude Code switch for the 1h prompt cache.
const EnvPromptCache1H = "ENABLE_PROMPT_CACHING_1H"

// EnvMCPIdle is Claude Code's idle limit of an MCP call; 0 turns it off, as fanin_push answers once after its
// checks (RH-22).
const EnvMCPIdle = "CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT"

// RunDir is <Dir>/<run ID>/.
func (f Files) RunDir(run model.RunID) string {
	return filepath.Join(f.Dir, string(run))
}

// RemoveRunDir deletes the run directory at path; one gone already is nil.
func (f Files) RemoveRunDir(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("sched: remove the run directory %s: %w; delete it by hand", path, err)
	}
	return nil
}

type statusLine struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

// hookCommand is one command of a Claude hook.
type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// hookGroup is the hooks of one Claude hook event; without a matcher it matches every tool.
type hookGroup struct {
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []hookCommand `json:"hooks"`
}

// BashMatcher limits a hook to Claude's Bash tool.
const BashMatcher = "Bash"

// hookSignals maps each Claude hook event to the signal fanin worker-hook sends for it; guard marks the hook that
// may run the verify tier and gets the project's push_verify_timeout.
var hookSignals = []struct {
	event   string
	matcher string
	signal  faninmcp.HookEvent
	guard   bool
	// owner marks the hook that may wait for the owner and gets PermissionWait.
	owner bool
}{
	{"PreToolUse", "", faninmcp.HookTool, false, false}, {"PreToolUse", BashMatcher, faninmcp.HookGuard, true, false},
	{"PostToolUse", "", faninmcp.HookTool, false, false}, {"Stop", "", faninmcp.HookStop, false, false},
	{"SessionStart", "", faninmcp.HookStart, false, false}, {"SessionEnd", "", faninmcp.HookEnd, false, false},
	{"PermissionRequest", "", faninmcp.HookPermission, false, true},
}

// PermissionWait is the timeout of the permission hook in Claude Code, in seconds: it lasts while the owner decides.
const PermissionWait = 24 * 60 * 60

type permissions struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
	Ask   []string `json:"ask,omitempty"`
}

type claudeSettings struct {
	StatusLine  statusLine             `json:"statusLine"`
	Hooks       map[string][]hookGroup `json:"hooks"`
	Permissions permissions            `json:"permissions"`
	Env         map[string]string      `json:"env,omitempty"`
}

type opencodeConfig struct {
	Permission map[string]any `json:"permission"`
}

// Prepare writes the run's MCP config, readable only by its owner since it holds the run token, and the settings,
// whose status line and hooks read the token from that file so that no command line carries it; env goes into the
// settings' env. A remote run's files go to the host (RH-11, RH-12); the local run directory keeps a copy of the MCP
// config, so Live and Closed work on this host.
func (f Files) Prepare(ctx context.Context, p config.Project, run model.Run, env map[string]string) (RunPaths, error) {
	t, err := f.target(ctx, p, run)
	if err != nil {
		return RunPaths{}, err
	}
	dir, cmd, url, deny, remote := t.dir, t.cmd, t.url, t.deny, t.remote
	if cmd == "" {
		cmd = DefaultCommand
	}
	put := func(name, what string, v any) error {
		return f.put(ctx, p, remote, dir, name, what, run.ID, v)
	}
	mcpEnv := map[string]string{faninmcp.EnvURL: url, faninmcp.EnvRunID: string(run.ID),
		faninmcp.EnvRunToken: string(run.Token)}
	if p.Budgets.RolloverPct > 0 {
		mcpEnv[faninmcp.EnvRolloverPct] = strconv.Itoa(p.Budgets.RolloverPct)
	}
	join := filepath.Join
	if isRemote(p) {
		join = path.Join
	}
	paths := RunPaths{MCPConfig: join(dir, MCPConfigName), Settings: join(dir, SettingsName)}
	mcp := faninmcp.MCPConfig{Servers: map[string]faninmcp.MCPServer{MCPServerName: {Command: cmd, Args: []string{WorkerMCPArg},
		Env: mcpEnv}}}
	if err := put(MCPConfigName, "MCP config", mcp); err != nil {
		return RunPaths{}, err
	}
	line := fmt.Sprintf("%s %s %s", shellQuote(cmd), WorkerUsageArg, shellQuote(paths.MCPConfig))
	settings := claudeSettings{StatusLine: statusLine{Type: StatusLineType, Command: line},
		// claude ignores the whole permissions block, denials included, when allow is null
		Hooks:       map[string][]hookGroup{},
		Permissions: permissions{Allow: append([]string{}, p.Permissions.Allow...), Deny: deny}}
	sessionEnv := map[string]string{EnvMCPIdle: "0"}
	if f.Kinds[p.WorkerKind].CacheTTLDuration() == model.CacheTTLLong {
		sessionEnv[EnvPromptCache1H] = "1"
	}
	maps.Copy(sessionEnv, env)
	settings.Env = sessionEnv
	for _, h := range hookSignals {
		hook := fmt.Sprintf("%s %s %s %s", shellQuote(cmd), WorkerHookArg, h.signal, shellQuote(paths.MCPConfig))
		timeout := HookTimeoutSec
		if h.guard {
			timeout = max(timeout, int(time.Duration(p.PushVerifyTimeout).Seconds()))
		}
		if h.owner {
			timeout = PermissionWait
		}
		settings.Hooks[h.event] = append(settings.Hooks[h.event], hookGroup{Matcher: h.matcher,
			Hooks: []hookCommand{{Type: HookType, Command: hook, Timeout: timeout}}})
	}
	if run.PermissionMode == model.PermissionDontAsk {
		hook := fmt.Sprintf("%s %s %s %s", shellQuote(cmd), WorkerHookArg, faninmcp.HookUnasked, shellQuote(paths.MCPConfig))
		settings.Hooks[faninmcp.HookNamePreTool] = append(settings.Hooks[faninmcp.HookNamePreTool],
			hookGroup{Hooks: []hookCommand{{Type: HookType, Command: hook, Timeout: HookTimeoutSec}}})
	}
	if err := put(SettingsName, "settings", settings); err != nil {
		return RunPaths{}, err
	}
	if isRemote(p) {
		return paths, nil
	}
	bash := map[string]string{}
	for _, pattern := range deniedOpencode {
		bash[pattern] = opencodeDeny
	}
	oc := opencodeConfig{Permission: map[string]any{"bash": bash, ownermcp.ServerName + "_*": opencodeDeny}}
	paths.OpencodeConfig = filepath.Join(dir, OpencodeConfigName)
	if err := f.writeJSON(paths.OpencodeConfig, "opencode config", run.ID, oc); err != nil {
		return RunPaths{}, err
	}
	return paths, nil
}

func (f Files) writeJSON(path, what string, run model.RunID, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("sched: encode the %s of %s: %w", what, run, err)
	}
	return f.writeData(path, what, run, data)
}

func (f Files) writeData(path, what string, run model.RunID, data []byte) error {
	if err := f.write(path, data); err != nil {
		return fmt.Errorf("sched: write the %s of %s: %w", what, run, err)
	}
	return nil
}

func (f Files) write(path string, data []byte) error {
	if f.Write != nil {
		return f.Write(path, data, filePerm)
	}
	return atomicfile.Write(path, data, filePerm)
}

// shellQuote wraps s in single quotes for sh, the shell Claude Code runs the status line in.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Live lists the runs whose directory holds an MCP config and no closed marker: workers that may still run (WD-23).
func (f Files) Live() ([]model.RunID, error) {
	entries, err := os.ReadDir(f.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("sched: list the run directories in %s: %w; make it readable", f.Dir, err)
	}
	var live []model.RunID
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(f.Dir, e.Name())
		has, err := exists(filepath.Join(dir, MCPConfigName))
		if err != nil || !has {
			if err != nil {
				return nil, err
			}
			continue
		}
		closed, err := exists(filepath.Join(dir, ClosedName))
		if err != nil {
			return nil, err
		}
		if !closed {
			live = append(live, model.RunID(e.Name()))
		}
	}
	return live, nil
}

// Closed writes the closed marker into the run directory of id.
func (f Files) Closed(id model.RunID) error {
	path := filepath.Join(f.Dir, string(id), ClosedName)
	if err := f.write(path, nil); err != nil {
		return fmt.Errorf("sched: mark the worker of %s closed at %s: %w; make %s writable", id, path, err, f.Dir)
	}
	return nil
}

// exists reports whether path exists; any other stat error is an error.
func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sched: stat %s: %w", path, err)
	}
	return true, nil
}
