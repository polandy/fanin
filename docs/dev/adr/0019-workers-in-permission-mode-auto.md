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
`runtime.RunSpec.PermissionMode`). `sched.Files.Prepare` (`internal/sched/files.go`) writes the run's settings with:

- `deniedClaude`: no `fanin answer`, `fanin task`, `gh pr merge`, status writes, the owner answer tool, force pushes,
  pushes to `main` or `master`, and edits of changelogs and lock files; the same commands as `deniedOpencode`;
- `permissions.allow` from the project, and a `PermissionRequest` hook (`PermissionWait`, one day) that approves a
  covered call and turns any other into an owner question (none for `AskUserQuestion`, PM-9);
- a guard hook on Bash that checks a push before it runs and fails closed when fanind is unreachable.

The run's token is read from the MCP config file, so no command line carries it. Opencode workers get the same
denials in their own config.

## Consequences

- A worker runs without per-command dialogs, and the things it must never do are denied by rule, not by prompt.
- The boundary is only as good as the deny list and the hooks; an action nobody listed is trusted to the mode. Add
  the rule, with its scenario, when a new one is found.
- `--strict-mcp-config` limits the worker to fanin's MCP server.
- A worker of an endpoint kind runs in mode `default` instead: `auto` trusts the model's own judgement, which is
  unproven for a model behind another server. Its uncovered calls ask the owner (MC-18). It also starts with
  `--setting-sources user`, so the repository's own settings files, with their allow, ask and deny rules and hooks, do
  not apply: its only rules are the run's settings and the user-level settings of `config_dir` (MC-21). A deny rule kept
  only in the repository therefore does not bind it; fanin's deny list and hooks do.
- Headless verify runs use `acceptEdits` instead (`internal/verify/agent.go`); they have no owner to ask.

Tested by the scenario prefixes GD (GD-3, GD-6), PM (PM-1 to PM-8), AW (AW-21 to AW-23) and HC.
