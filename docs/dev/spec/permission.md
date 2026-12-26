# Permission allowlist

A worker's permission prompts are answered by a per-project allowlist; every other prompt is an owner question,
except one for claude's question tool `AskUserQuestion` (SCENARIOS PM-1 to PM-9). Approval stays the owner's: nothing outside the list is approved on its own.

## Config

`permissions.allow` is a list of Claude permission rules (`Tool` or `Tool(spec)`), with a small global default in the
embedded schema (read-only tools, `git status|diff|log|show`, `ls`, the worker MCP server). A project's list replaces
the default (lists replace, maps merge). `internal/allowrule` parses each entry; `internal/config` refuses at load a
malformed entry, a duplicate, and a blanket rule for Bash, Edit, Write, MultiEdit or NotebookEdit.

## Run settings

`sched.Files.Prepare` writes the list as `permissions.allow` and installs a `PermissionRequest` hook
(`fanin worker-hook permission`, timeout one day). Claude Code approves a covered call itself; the hook sees the
calls it does not, and those that the allowlist missed.

## Decision

`report.Service.Hook` routes the `permission` signal to `permission.Service.Decide`:

A prompt for the tool `AskUserQuestion` comes first, after the run and token check and whatever the allowlist says:
the hook answers nothing, never a deny, with no owner question and no `permission_asked` event, because the dialog is
relayed as the worker's own question (PM-9). Every other prompt:

1. A call that an entry covers (`allowrule.Rule.Match`) is approved and logged as `permission_approved` (`Tool: input`).
2. Any other call first records `permission_asked` (`Tool: input`; one per dialog, so the rate per task is countable), then asks one owner question of kind `permission` (options Allow, Deny; Deny recommended) with the exact
   command or path, and waits. The same call asked twice waits on the open question.
3. `Allow` approves; any other answer denies with a reason. If fanin or the pane closes the question (the run ended),
   the hook answers nothing and the worker's own dialog decides.

An unreadable store or token is an error, never a verdict (fail closed): the hook exits 1 and Claude shows its dialog.

## Scratch work

The worker prompt (`parts/worker-scratch.md`) tells a worker never to chain `rm` or `cd`, to extract archives into
`mktemp -d -p <scratchpad>` and never to `rm -rf`. `Decide` approves exactly `mktemp -d -p <scratchpad>` and `unzip [-q] -d <scratchpad dir> <file>.zip`
(`allowrule.Scratch`, a fixed regexp per form, a `..` word never matches). The scratchpad is Claude's, `claude-<uid>/<project>/<session>/scratchpad` in `/tmp` or in a run's
[temp directory](worker-contract.md#the-runs-temp-directory). They are not in `permissions.allow`: Claude
matches that list itself and its `*` spans `..`. Nothing that deletes is approved.

## Matching

Same words as Claude's rules, stricter. A Bash pattern never matches a command with `;&|<>$`, a backtick, a newline,
parentheses or braces, so a chain cannot hide behind an allowed prefix. A Bash command or path with a `..` segment never matches.
`Bash(x:*)` is a word-boundary prefix; otherwise `*` matches any run of characters.

## Not covered

The hc runtime's permission dialogs keep their own path ([runtime-hc](runtime-hc.md)); this list is for Claude settings. The ntfy push of a permission
question comes with the owner push channel.
