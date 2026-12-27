# Permission allowlist

A worker's permission prompts are answered by a per-project allowlist; every other prompt is an owner question,
except one for claude's question tool `AskUserQuestion` and one of a run in permission mode `dontAsk` (SCENARIOS PM-1 to PM-20). Approval stays the owner's: nothing outside the list and the fixed forms below is approved on its own, and an owner question nobody answers in time ends as a deny.

## Config

`permissions.allow` is a list of Claude permission rules (`Tool` or `Tool(spec)`), with a small global default in the
embedded schema (read-only tools, `git status|diff|log|show`, `ls`, the worker MCP server). A project's list replaces
the default (lists replace, maps merge). `internal/allowrule` parses each entry; `internal/config` refuses at load a
malformed entry, a duplicate, and a blanket rule for Bash, Edit, Write, MultiEdit or NotebookEdit.

## Run settings

`sched.Files.Prepare` writes the list as `permissions.allow` and installs a `PermissionRequest` hook
(`fanin worker-hook permission`, timeout one day). Claude Code approves a covered call itself; the hook sees the
calls it does not, and those that the allowlist missed. A run in permission mode `dontAsk` gets a `PreToolUse` hook
for that instead ([below](#permission-mode-dontask)).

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
4. The wait ends at the question's stored asked-at time plus `permission.PromptTimeout` (2 minutes, on the injected
   clock; PM-10). Then fanin closes the question itself (answered by `fanin`, answer `denied by rule: <Tool> <first
   word>`, the word redacted with `forge.Redact`, never the full command) and denies the prompt. In the same
   transaction the task goes from `needs_owner` back to `running`, as after an owner answer, unless another question
   of the task is still open. An owner answer before the deadline wins; once the deadline's timer has fired the
   question is closed, so a later answer is refused. The deadline never allows. The reason names the rule, says
   nobody is asked further and names the form to use instead: for a Bash `rm`, `mv`, `rmdir` or `unlink` the move
   forms below; for a Bash command that writes a file (a `>`, `tee`,
   `touch`, `truncate`, `cp`, `install`, `dd`, `sed -i`, `perl -i`) the Write or Edit tool; otherwise "go on without
   it and note it in the PR". A Write or Edit prompt that reaches fanind is outside what Claude allows, so it gets
   the last one.
5. A restart keeps the deadline (PM-11): on start-up `permission.Service.Resume` denies every open permission question
   past its deadline (answer `denied by rule`, the command kind is not stored with the question) and arms the
   deadline of the others; the hook's retry of the same call waits on the stored question and its deadline. A call
   that fanin already denied by rule in the same run (same question text) is denied again at once, with no new
   question and no new wait.

An unreadable store or token is an error, never a verdict (fail closed): the hook exits 1 and Claude shows its dialog.

## Permission mode dontAsk

A run started in `dontAsk` (an endpoint kind's default, the only mode such a kind takes; PM-16) has nobody to ask:
Claude denies what no allow rule covers itself, and it calls no `PermissionRequest` hook. Measured with Claude Code
2.1.352 (`claude -p --permission-mode dontAsk` with logging hooks): `PermissionRequest`, `PermissionDenied` and
`PostToolUseFailure` never fire for such a denial; `PreToolUse` fires for every call, its `allow` lets a call no allow
rule covers run, and a deny rule still wins over that `allow`.

So `sched.Files.Prepare` adds, only for a run whose `PermissionMode` is `dontAsk`, one more `PreToolUse` hook without
a matcher: `fanin worker-hook unasked` (`faninmcp.HookUnasked`, timeout 10 s; PM-20). An `auto` run's settings stay as
they were, and the deny list, the allowlist and the other hooks are the same in both modes. `report.Service.Hook`
routes `unasked` to `Decide` like `permission`; for it, `Decide`:

- gives no verdict, and records nothing, for `AskUserQuestion`, for a tool that needs no rule (anything outside
  `Bash`, `Edit`, `MultiEdit`, `Write`, `NotebookEdit`, `WebFetch`, `WebSearch` and the `mcp__` tools, such as `Read`
  or `Grep`), and for every call a Claude rule may cover: Claude decides those itself. For `Bash` that is a command
  an allowlist entry matches (`allowrule`), a compound command (any of `; & | < > $` and the others of
  `shellOps`, which Claude splits before it matches) and one whose first word is a read-only command
  Claude runs without a rule (`readOnlyCommands`: `cat`, `head`, `tail`, `grep`, `rg`, `ls`, `pwd`, `echo`, `wc`,
  `find`, `du`, `cd` and a few more), or `git` with a read-only subcommand (`readOnlyGit`: `status`, `log`, `diff`,
  `show`, `rev-parse`, `blame`, `ls-files` and the like; a form in doubt such as `git branch` too, since Claude still
  denies an uncovered call itself). For any other tool it is a call for which an entry names the tool's family, in whatever form:
  `Edit`, `MultiEdit`, `Write` and `NotebookEdit` share their rules, as in Claude, and the entry's pattern is not
  judged, since fanin reads neither the `url` of a `WebFetch(domain:...)` rule nor Claude's anchoring of path rules
  (`docs/**` below the working directory, `//srv/...` absolute); an `mcp__<server>` or `mcp__<server>__*` entry
  names every tool of that server.
- approves a scratch or move form, which no allow rule of Claude's covers, and records `permission_approved`, as above.
- reads, for any other call, the mode the run started in from the `permission_mode` attr of its `run_started` event
  (`Store.RunPermissionMode`, PM-18), never from the current config, and denies the call at once in `dontAsk`, as
  below; in `auto` it gives no verdict.

So fanind denies only where no Claude rule can apply: a single, not read-only Bash command no entry matches, or a
call of another rule tool whose family no entry names. A call it leaves to Claude that Claude then denies is not
counted. A hook that fails (fanind unreachable, exit 1)
gives no verdict, and Claude denies the uncovered call itself, uncounted; so does the `fanin` of a worker host below
`faninmcp.Protocol` 9, which refuses the `unasked` signal, so `MinProtocol` stays.

The `PermissionRequest` hook stays installed in every mode. Should a harness call it in `dontAsk`, `Decide` answers
`AskUserQuestion` and every covered call exactly as above, and reads the mode for any other call. Both signals then
treat an uncovered call the same way (PM-15):

- in `dontAsk` the call is denied at once: no owner question, no `permission_asked` event, no deadline wait. One
  transaction appends one `permission_denied` event (detail `Tool: input`, as `permission_asked`); the run's denial
  count is the number of these events. The type is of the `state` class, so the write budget never drops one, however
  many come in a row. The reason names the mode and the form to use, as after the deadline (Decision 4). An event that
  cannot be written is an error, never a verdict.
- when the `run_started` event is missing or unreadable, or names a mode outside `model.PermissionModes` (it fails the
  attrs schema), the call is denied at once with a reason that says the run's mode cannot be read; nothing is counted
  and nobody is asked (fail closed).
- in `auto`, and for a `run_started` event without the attr (a run from before modes were recorded), the `permission`
  signal asks as above.

The mode is read only for an uncovered call, so a covered call is decided without that read, as before. The mode only
takes permissions away: a call that an `auto` run would get approved by fanind is approved the same way, and an `auto`
run gets no hook more.

## Scratch work

The worker prompt (`parts/worker-scratch.md`) tells a worker never to chain `rm` or `cd`, to extract archives into
`mktemp -d -p <scratchpad>` and never to `rm -rf`. `Decide` approves exactly `mktemp -d -p <scratchpad>` and `unzip [-q] -d <scratchpad dir> <file>.zip`
(`allowrule.Scratch`, a fixed regexp per form, a `..` word never matches). The scratchpad is Claude's, `claude-<uid>/<project>/<session>/scratchpad` in `/tmp` or in a run's
[temp directory](worker-contract.md#the-runs-temp-directory). They are not in `permissions.allow`: Claude
matches that list itself and its `*` spans `..`. Nothing that deletes is approved, except the move forms below.

## Move and delete forms

`Decide` also approves, and records as `permission_approved`, exactly one literal Bash command of the forms
`rm [-f] <path>...`, `rm -r[f] <path>...` and `mv [-n|-f] <path> <path>` (`allowrule.Moves`, PM-12), nothing before
or after it, words split by single spaces. Every path lies strictly inside the task's worktree or the run's
[temp directory](worker-contract.md#the-runs-temp-directory) (the run's own scratch directory; Claude's shared
`/tmp/claude-<uid>` is not one). A relative path is taken from the hook's `cwd`, which the hook sends from
`faninmcp.Protocol` 8; without it only absolute paths count. A `cwd` that is not one literal path word (the
characters a path argument may hold, no space, quote or backslash) refuses every relative path, because it reaches
the worker host's command line. The rule reads only the tool and its input, never the
prompt's description.

Refused, so the prompt goes the way of Decision 2 to 4 (PM-13): any other option (`-R`, `-fr`, `-i`, `--`, two
option words, `mv -t`) or path count; any character outside `A-Za-z0-9._/+@,=%:-` (so no `;&|`, newline, tab,
redirection, substitution, variable, glob, brace, `~`, quote or backslash), a leading `-`, `=`, `%` or `:` in a path, a doubled
space; a path that is not its own clean form (any `.` or `..` segment, also one that stays inside, `//`, a trailing
`/`, because the kernel resolves `..` after a symlink and `rm -r link/` follows it); the worktree or temp root
itself; a path at or below a `.git` segment; and in the worktree a path that a guarded glob meets (`pathglob.Intersects`).
The `.git` check compares the lower-cased path, and a glob guards a path when it meets the path as written or the
lower-cased path with the lower-cased glob, so `.GIT`, `makefile` or `changelog.md` is refused too. Each character
class of a guarded glob is read as `?`, because a negated class or a range such as `[A-z]` names letters in one case
only: `docs/[^a-z]*.md` refuses `rm docs/intro.md`, as a case-insensitive host may hold that file as `docs/Intro.md`.
A macOS worker's file system ignores case, and on Linux this only refuses more. An `mv` asks a person (the owner's
decision on PR #985) as soon as (1) its destination names an existing directory, (2) its source is a symlink of any
kind, also one to a file, or (3) its source is a directory whose tree holds a symlink of any kind: a relative link
may name something else at its new place, and a link already lying in the destination directory would be replaced.
A plain file, or a directory without symlinks, moved to a path that is no existing directory stays allowed, so an
`mv` lands exactly on its destination path. A directory that a recursive `rm` form or an `mv` source names is
judged by its files: fanind lists every entry below it on the run's host (`filepath.WalkDir`, or `find` through the
host's runner) and checks each entry, below the source and below the `mv` destination, as above; so `rm -r scripts`
is refused for `scripts/check-*`, `rm -r sub` for `**/CHANGELOG*` only while `sub` holds such a file, and a
directory holding a nested `.git` is refused. A listing that fails, holds a line that is no entry, or has more than
`allowrule.MaxTreeEntries` (10000) entries refuses. A listing with a name that holds a non-ASCII character
(`allowrule.ErrNonASCII`) refuses too, locally and remotely: a case-insensitive file system such as macOS's may treat
a long s, sharp s, ligature or invisible character as another name, so such a name is never compared with the
guarded globs; there is no folding table. The remote script prints a fresh random end mark only after
`find` succeeded, and fanind requires it as the last line, so a `find` that is killed or cut short reads as a failed
listing, never as an empty or complete one. A plain `rm` is checked by its own path. Guarded are
`pathglob.WorkflowDirs`, `CIGuardPaths`, `ProtectedPaths`, `VerifyScripts`, `scope.SecretLike` (`.env*`, `*.key`,
`*.pem` and the other secret-like paths at any depth), `**/.claude/` (every agent settings directory, not only the
root one), `sched.ReleaseFiles` (the release
files and lockfiles whose edits the worker settings deny, GD-3, from the same list, each also as `<glob>/**`, since
a settings pattern that matches a directory denies the files below it, so `rm CHANGELOG.d/x.md` is refused),
`quality.guard_paths`, the
`gate.owner_paths_file` list and the list itself, read from the base branch through the project's forge as the gate
reads it (not the worker's worktree, which the worker can edit, nor fanind's checkout, which a remote project need
not have); a list that cannot be read, is missing on the base branch or does not parse refuses every form.

Symlinks (PM-14): before deciding, fanind resolves the parent directory of every path, each path itself (so it
knows which names a directory), and the two roots, on the run's host: `filepath.EvalSymlinks` for a local run, a `cd -P`/`pwd -P` script through the host's
runner for a remote one. As soon as a symlink to a directory is involved, a person is asked: it is not judged, the
form refuses. A parent must resolve to exactly the resolved root joined with its path below the root, and a path that
names a directory to itself, so a symlink to a directory as the source or destination of `rm` or `mv`, as any parent
component below a root, or as the hook's `cwd` below a root refuses; a symlink that does not resolve refuses the same.
A tree that `rm -r` or `mv` names refuses while it holds a symlink to a directory, or one that does not resolve, at
any depth: the local listing fails on it, and the remote script prints a `link` line for it, which is no entry.
Every other symlink in a listed tree is reported too (the local walk flags it, the remote script prints a
`symlink ./<entry>` line), and an `mv` tree that holds one refuses. The resolver answers `symlink` for a path that is
a symlink to a file (`os.Lstat` locally, `[ -L ]` in the remote script); an answer that is neither empty, `symlink`
nor an absolute path is an error. The remote script prints its end mark only after both `find` runs succeeded, the
listing of entries and the one of symlinks. Links above the roots themselves (`/tmp` on macOS) do not count: a path is taken below a root as given or as
resolved. A symlink to a file may be removed, which touches only the link; `rm -r` of a tree holding one stays
allowed, but an `mv` of such a link or tree asks a person. The resolve script keeps a
trailing newline of a directory name (`pwd -P && echo x`), so a directory outside named like a root plus a newline
gives an answer of the wrong length. A host that does not answer, or an answer of the wrong length, refuses.

## Matching

Same words as Claude's rules, stricter. A Bash pattern never matches a command with `;&|<>$`, a backtick, a newline,
parentheses or braces, so a chain cannot hide behind an allowed prefix. A Bash command or path with a `..` segment never matches.
`Bash(x:*)` is a word-boundary prefix; otherwise `*` matches any run of characters.

## Not covered

The hc runtime's permission dialogs keep their own path ([runtime-hc](runtime-hc.md)); this list is for Claude settings. The ntfy push of a permission
question comes with the owner push channel.
