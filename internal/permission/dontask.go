package permission

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/allowrule"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// dontAskReason is what a worker denied at once in permission mode dontAsk is told; %s is the form to use instead.
const dontAskReason = "fanin: denied: no rule allows this call and this run's permission mode " +
	string(model.PermissionDontAsk) + " asks nobody; instead, %s."

// unknownModeReason is what a worker is told when its run's permission mode cannot be read; %s is the form to use.
const unknownModeReason = "fanin: denied: no rule allows this call and fanind cannot read the permission mode this " +
	"run started in, so it asks nobody; instead, %s."

// ruleTools are the tools claude runs in dontAsk only under an allow rule; every MCP tool (mcpPrefix) is one too.
var ruleTools = []string{toolBash, "Edit", "MultiEdit", "Write", "NotebookEdit", "WebFetch", "WebSearch"}

// mcpPrefix starts the name of every MCP tool, mcpSep parts server and tool, mcpAnyTool ends a rule for all of them.
const (
	mcpPrefix  = "mcp__"
	mcpSep     = "__"
	mcpAnyTool = mcpSep + "*"
)

// editTools share their rules in claude: a rule of one covers the others.
var editTools = []string{"Edit", "MultiEdit", "Write", "NotebookEdit"}

// readOnlyCommands are Bash commands claude runs without a rule.
var readOnlyCommands = []string{"cat", "head", "tail", "grep", "rg", "ls", "pwd", "echo", "wc", "which", "file", "stat",
	"diff", "sort", "uniq", "cut", "tr", "date", "whoami", "basename", "dirname", "realpath", "true", "false", "find",
	"du", "cd"}

// gitCommand starts a git command; readOnlyGit are its subcommands claude may run without a rule, a form in doubt
// (such as git branch) included, since claude still denies an uncovered call itself.
const gitCommand = "git"

var readOnlyGit = []string{"status", "log", "diff", "show", "rev-parse", "blame", "ls-files", "ls-tree", "branch",
	"tag", "describe", "shortlog", "rev-list", "cat-file", "grep", "reflog", "merge-base", "name-rev", "for-each-ref",
	"show-ref", "remote", "config", "stash", "worktree", "help", "version"}

// readOnlyBash reports a single Bash command whose first word, or git subcommand, claude runs without a rule.
func readOnlyBash(cmd string) bool {
	words := strings.Fields(cmd)
	if len(words) == 0 {
		return false
	}
	if words[0] == gitCommand {
		return len(words) > 1 && slices.Contains(readOnlyGit, words[1])
	}
	return slices.Contains(readOnlyCommands, words[0])
}

// shellOps mark a compound Bash command, which claude splits before it matches its rules.
const shellOps = ";&|<>$`\n\r(){}"

// leftToClaude reports an unasked call (PM-20) that fanind leaves to claude, which decides it itself: a call of a tool
// that needs no rule, a compound or read-only Bash command, a Bash call the allowlist covers, and a call of another
// tool that an entry of its family names, in whatever form. A scratch or move form is not left to claude.
func (s *Service) leftToClaude(project string, h faninmcp.Hook, log *slog.Logger) bool {
	if h.Event != faninmcp.HookUnasked {
		return false
	}
	if !slices.Contains(ruleTools, h.Tool) && !strings.HasPrefix(h.Tool, mcpPrefix) {
		return true
	}
	if h.Tool == toolBash {
		if allowrule.Scratch(h.Tool, h.Input) {
			return false
		}
		return strings.ContainsAny(h.Input, shellOps) || readOnlyBash(h.Input) ||
			s.allowed(project, h, log)
	}
	entries, _ := s.d.Allow(project)
	return slices.ContainsFunc(entries, func(e string) bool { return namesTool(e, h.Tool) })
}

// namesTool reports an allowlist entry whose rule claude may apply to tool: one of tool's family, with or without a
// pattern, or a rule for every tool of an MCP server.
func namesTool(entry, tool string) bool {
	name, _, _ := strings.Cut(entry, "(")
	family := []string{tool}
	if slices.Contains(editTools, tool) {
		family = editTools
	}
	return slices.Contains(family, name) || serverRule(entry, tool)
}

// serverRule reports an allowlist entry mcp__<server> or mcp__<server>__* that covers every tool of that server, as
// claude reads it.
func serverRule(entry, tool string) bool {
	server, ok := strings.CutPrefix(strings.TrimSuffix(entry, mcpAnyTool), mcpPrefix)
	return ok && server != "" && !strings.Contains(server, mcpSep) && strings.HasPrefix(tool, mcpPrefix+server+mcpSep)
}

// runMode is the permission mode run id started in, read from its run_started event, never from the current config.
func (s *Service) runMode(ctx context.Context, id model.RunID) (model.PermissionMode, error) {
	mode, err := s.d.Store.RunPermissionMode(ctx, id)
	if err != nil {
		return "", fmt.Errorf("permission: read the permission mode of run %q: %w", id, err)
	}
	return mode, nil
}

// byMode decides an uncovered call by the mode its run started in; done is false only for a permission prompt of an
// auto run, which asks the owner.
func (s *Service) byMode(ctx context.Context, run model.Run, task model.Task, h faninmcp.Hook,
	log *slog.Logger) (faninmcp.HookAnswer, bool, error) {
	mode, err := s.runMode(ctx, run.ID)
	if err != nil {
		return denyUnreadMode(ctx, h, err, log), true, nil
	}
	if mode == model.PermissionDontAsk {
		ans, err := s.denyUnasked(ctx, run, task, h, log)
		return ans, true, err
	}
	return faninmcp.HookAnswer{}, h.Event == faninmcp.HookUnasked, nil
}

// denyUnreadMode denies a call no rule covers in a run whose permission mode cannot be read (fail closed).
func denyUnreadMode(ctx context.Context, h faninmcp.Hook, err error, log *slog.Logger) faninmcp.HookAnswer {
	log.WarnContext(ctx, "permission: denied, the run's permission mode is unreadable", "tool", h.Tool, "err", err)
	return faninmcp.HookAnswer{Deny: true, Reason: fmt.Sprintf(unknownModeReason, formFor(h))}
}

// denyUnasked denies a call no rule covers in a run whose mode asks nobody and records one permission_denied event,
// which the run's denial count counts (SCENARIOS PM-15).
func (s *Service) denyUnasked(ctx context.Context, run model.Run, task model.Task, h faninmcp.Hook,
	log *slog.Logger) (faninmcp.HookAnswer, error) {
	call := describe(h.Tool, h.Input)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventPermissionDenied, Project: task.Project,
			TaskID: task.ID, RunID: run.ID, Detail: model.CapField(call)})
		return err
	})
	if err != nil {
		return faninmcp.HookAnswer{}, fmt.Errorf("permission: record the denial of %s for run %q: %w", call, run.ID, err)
	}
	log.InfoContext(ctx, "permission: denied at once, the run's mode asks nobody", "tool", h.Tool,
		"mode", string(model.PermissionDontAsk))
	return faninmcp.HookAnswer{Deny: true, Reason: fmt.Sprintf(dontAskReason, formFor(h))}, nil
}
