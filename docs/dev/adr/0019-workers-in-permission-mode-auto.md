# ADR-0019: Workers run with `--permission-mode auto`; the trust boundary is the deny list and the hooks

Status: accepted

## Context

A worker is an unattended Claude Code session. In its default mode every file edit and shell command raises a
permission dialog, and each one stops the worker until someone answers. Fanin cannot hand an owner a dialog per
command. It must also keep a worker from approving its own work, force-pushing, pushing to the base branch or
touching release files.

## Options

- **A. Default permission mode, answered by the owner.** Strongest, but a worker stops on almost every step.
- **B. Skip all permission checks.** No stops, and no boundary at all.
- **C. `--permission-mode auto` plus a deny list and a permission hook, per run.** Claude approves routine calls;
  the denials and the hook are the boundary. It trusts the mode's own judgement for what the lists do not name.

## Decision

Option C. The herdr and hc adapters start a Claude worker with `--permission-mode auto --strict-mcp-config
--mcp-config <file>` (`internal/runtime/herdr/herdr.go` `startArgv`, `internal/runtime/hc/start.go`,
`RunSpec.PermissionArg`). `sched.Files.Prepare` (`internal/sched/files.go`) writes the run's settings with:

- `deniedClaude`: no `fanin answer`, `fanin task`, `gh pr merge`, status writes, the owner answer tool, force pushes,
  pushes to `main` or `master`, and edits of changelogs and lock files; the same commands as `deniedOpencode`;
- `permissions.allow` from the project, and a `PermissionRequest` hook (`PermissionWait`, one day) that approves a
  covered call and turns any other into an owner question (none for `AskUserQuestion`, PM-9);
- a guard hook on Bash that checks a push before it runs and fails closed when fanind is unreachable.

The run's token is read from the MCP config file, so no command line carries it. Opencode workers get the same
denials in their own config.

An endpoint kind (a non-Claude model behind an Anthropic-compatible server) cannot run `auto`: the mode needs a Claude
model and server-side verdicts, and without them it fails or falls back to dialogs nobody answers. Such a kind runs
`--permission-mode dontAsk` (`kinds.<name>.permission_mode`, PM-16), with the same deny list and allowlist. Claude
calls no `PermissionRequest` hook in that mode (measured with Claude Code 2.1.352), so such a run's settings add a
`PreToolUse` hook, `fanin worker-hook unasked`: fanind denies there at once, and counts, what no allow rule covers,
and approves the fixed forms; a deny rule still wins (PM-15, PM-20). The mode is passed per run
(`runtime.RunSpec.PermissionMode`), `auto` when the spec names none.

## Consequences

- A worker runs without per-command dialogs, and the things it must never do are denied by rule, not by prompt.
- The boundary is only as good as the deny list and the hooks; an action nobody listed is trusted to the mode. Add
  the rule, with its scenario, when a new one is found.
- `--strict-mcp-config` limits the worker to fanin's MCP server.
- A worker of an endpoint kind, in `dontAsk` as decided above, also starts with
  `--setting-sources user`, so claude does not load the repository's own settings files (MC-21). Plan, pick and triage
  runs of an endpoint kind start the same way, headless with
  `--permission-mode default` and in the project's checkout. fanin carries the repository's
  deny and ask rules over to all of them, and refuses the start when it cannot read them (MC-23); an ask rule
  denies there, since nobody is asked. The repository's allow rules do not apply, and neither do its hooks: a guard kept only in a repository hook
  does not bind these runs. The same holds for `env` variables that do not set claude itself, such as a proxy. Every
  other setting of the repository that can restrict a run, `sandbox` first, or that fanin does not know refuses the
  start; carrying it over would tie fanin to the meaning of each. `config_dir` replaces `~/.claude`, so the owner's own
  deny and ask rules, hooks and sandbox there do not bind these runs either; put them into `config_dir`. fanin's deny list binds all workers, its hooks too; a headless run has only its tool list
  and the carried rules.
- Headless verify runs use `acceptEdits` instead (`internal/verify/agent.go`); they have no owner to ask.

Tested by the scenario prefixes GD (GD-3, GD-6), PM (PM-1 to PM-8, PM-15 to PM-20), AW (AW-21 to AW-23) and HC.
