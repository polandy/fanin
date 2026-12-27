## Permission allowlist

A project's `permissions.allow` goes into the run's settings; a prompt it does not cover becomes an owner question
([spec](spec/permission.md)).

**PM-1**
- Given: `permissions.allow` in `defaults` or a project, or neither.
- Then: without it the schema's small default list applies; a project's list replaces it. A blanket rule for Bash or
  an edit tool, a malformed entry, a duplicate or an unknown key is refused at load, naming the entry.
- Source: issue #170. Test: `internal/config/permissions_test.go`, `internal/allowrule/rule_test.go`. Mark: CHANGES (new).

**PM-2**
- Given: a Claude run of a project with `permissions.allow`.
- Then: the run's `settings.json` lists the entries under `permissions.allow` and installs the PermissionRequest
  hook with a timeout of a day.
- Source: issue #170. Test: `internal/sched/permissions_test.go`. Mark: CHANGES (new).

**PM-3**
- Given: a permission prompt that an allowlist entry covers.
- Then: fanind approves it without a question and records a `permission_approved` event with the exact call.
- Source: issue #170. Test: `internal/permission/service_test.go`, `internal/allowrule/rule_test.go`. Mark: CHANGES (new).

**PM-4**
- Given: a permission prompt that no entry covers.
- Then: exactly one owner question of kind `permission` shows the exact command or path; the worker waits for it. Allow
  approves, any other answer denies. The question closes when the run ends.
- Source: issue #170. Test: `internal/permission/service_test.go`, `internal/report/hook_test.go`. Mark: CHANGES (new).

**PM-5**
- Given: a command with a shell operator, substitution or newline, or a path with `..`.
- Then: no pattern entry matches it, so it becomes an owner question.
- Source: issue #170. Test: `internal/allowrule/rule_test.go`, `internal/permission/service_test.go`. Mark: CHANGES (new).

**PM-6**
- Given: Claude Code's PermissionRequest hook input and fanind's answer.
- Then: the hook command parses tool and input, and prints an allow or deny decision; with no verdict it prints nothing.
- Source: issue #170. Test: `pkg/faninmcp/hook_test.go`. Mark: CHANGES (new).

**PM-7**
- Given: a Claude worker's prompt and settings.
- Then: the prompt carries the scratch rule (no `rm`/`cd` chains, extract into `mktemp -d`, never `rm -rf`); fanind approves only `mktemp -d -p <scratchpad>` and `unzip [-q] -d <scratchpad dir> <file>.zip` (`allowrule.Scratch`), never through `settings.json` (Claude's own matcher lets a `*` span `..`). `rm -rf`, a chain, a `..` path, other arguments or a path outside the scratchpad ask the owner. The scratchpad lies in `/tmp` or in a run's temp directory (SP-39).
- Source: issue #777. Test: `internal/prompt/worker_test.go`, `internal/allowrule/scratch_test.go`, `internal/permission/service_test.go`, `internal/sched/permissions_test.go`. Mark: CHANGES (new).

**PM-8**
- Given: a permission prompt that no entry covers.
- Then: fanind records a `permission_asked` event (the call as detail) for the task before it asks the owner, so the dialogs per task are countable.
- Source: issue #777. Test: `internal/permission/service_test.go`. Mark: CHANGES (new).

**PM-9**
- Given: a permission prompt for the tool `AskUserQuestion`.
- Then: after the run and token check, fanind returns no verdict at once, whatever the allowlist says: no owner question, no `permission_asked` event, never a deny. The dialog itself is relayed as the worker's question.
- Source: owner. Test: `internal/permission/service_test.go`. Mark: CHANGES (new).

**PM-10**
- Given: a permission prompt that no rule decides and no owner answers within `permission.PromptTimeout` (2 minutes).
- Then: fanind closes the question as fanin's answer (`denied by rule`, the tool and command word, redacted) and denies the prompt with a reason that names the rule, says nobody is asked further and names the form to use (Write or Edit, a single `rm` or `mv`, or go on without it and note it in the PR). The task goes from `needs_owner` back to `running`, unless another question of it is open. An owner answer before the deadline wins; one at the deadline is refused. The deadline never allows.
- Source: owner. Test: `internal/permission/deadline_test.go`. Mark: CHANGES (new).

**PM-11**
- Given: fanind restarts while a permission question is open.
- Then: the deadline stays the stored asked-at time plus the timeout: a question past it is denied on start-up, one before it once it passes, and the hook's retry waits on the same question; either way the task runs on. A retry of a call already denied by rule in the run is denied at once, with no new question.
- Source: owner. Test: `internal/permission/deadline_test.go`. Mark: CHANGES (new).

**PM-12**
- Given: a Bash prompt `rm [-f] <path>...`, `rm -r[f] <path>...` or `mv [-n|-f] <path> <path>`, nothing before or after it, with every path strictly inside the task's worktree or the run's temp directory.
- Then: fanind allows it at once and records `permission_approved`. For `rm -r` of a directory and `mv` of a directory, fanind first lists every entry below it on the worker's host and allows the form only when each entry, below the source and below the `mv` destination, passes the PM-13 checks; a failed listing, one without the end mark the host prints after a `find` that succeeded, or one over 10000 entries is refused. An `mv` whose destination names an existing directory, or whose source is a symlink or a tree holding one, is no such form (PM-14). Relative paths are taken from the hook's `cwd`, which the hook sends from protocol 8; a `cwd` that is not one literal path word (a space, quote or backslash) refuses them before anything reaches the worker host.
- Source: owner. Test: `internal/allowrule/move_test.go`, `internal/permission/deadline_test.go`, `pkg/faninmcp/hook_test.go`. Mark: CHANGES (new).

**PM-13**
- Given: such a command with a shell operator, newline, redirection, substitution, variable, glob, brace, `~`, quote, backslash, a tab or doubled space, a `.`, `..`, `//` or trailing `/` segment, the worktree or temp root itself, a path at or below `.git`, a path a guard or owner glob meets (also a release file or lockfile that GD-3 keeps from edits, from the same list, a secret-like path such as `.env`, `*.key` or `*.pem`, and anything in a `.claude/` directory at any depth, as source or destination), each also in another letter case, a path a guarded glob meets with each character class read as any character (`docs/[^a-z]*.md` refuses `docs/intro.md`), a directory of `rm -r` or an `mv` source that holds such a path or a nested `.git`, a directory whose listing fails, exceeds 10000 entries or holds a name with a non-ASCII character (long s, sharp s, ligature, zero-width character), or any other option or argument count; or any form while the owner-path list cannot be read from the base branch.
- Then: the form does not allow it, so it goes the way of PM-10. A fuzz test holds that no allowed command contains a shell metacharacter.
- Source: owner. Test: `internal/allowrule/move_test.go`, `cmd/fanind/permission_test.go`. Mark: CHANGES (new).

**PM-14**
- Given: such a command whose path's parent directory resolves, on the worker's host, outside the two directories, cannot be resolved, or whose host does not answer; or where a symlink to a directory, or one that does not resolve, is the source or destination, any parent component or the hook's `cwd` below a root, or anywhere in a tree that `rm -r` or `mv` names; or an `mv` whose destination names an existing directory, whose source is a symlink of any kind, or whose source is a directory whose tree holds a symlink of any kind (owner's decision on PR #985); the local and the remote resolver alike.
- Then: the form does not allow it, so a person is asked. A plain file or a directory without symlinks moved to a path that is no existing directory stays allowed; a symlink to a file may be removed, also inside an `rm -r` tree; links above the roots themselves do not count.
- Source: owner. Test: `internal/allowrule/move_test.go`, `internal/allowrule/move_integration_test.go`, `internal/permission/deadline_test.go`. Mark: CHANGES (new).

**PM-15**
- Given: a call of a run started in permission mode `dontAsk` (an endpoint kind's, PM-16) that reaches fanind as a `permission` signal or, the way Claude Code 2.1.352 reports it, as an `unasked` signal (PM-20).
- Then: a call the allowlist or a fixed form covers is decided as before (PM-20 for `unasked`). Any other call is denied at once: no owner question, no `permission_asked` event, no wait; one `permission_denied` event (tool and call in the detail) is appended, the run's denial count is the number of these events, and the reason names the mode and the form to use (as in PM-10). A burst past the observation write budget still counts every denial. `AskUserQuestion` still gets no verdict (PM-9). A denial that cannot be written is an error, never a verdict. An `auto` run asks the owner as before.
- Source: —. Test: `internal/permission/dontask_test.go`, `internal/store/runpermission_test.go`. Mark: CHANGES (new).

**PM-16**
- Given: a worker kind with or without `permission_mode`, one of `model.PermissionModes` (`auto`, `dontAsk`).
- Then: without it a Claude kind runs `auto` and an endpoint kind `dontAsk`. `auto` beside `endpoint`, an unknown mode (also in another letter case) and a mode on the `opencode` kind refuse the whole config; the schema and the Go check agree, and the error does not repeat the value.
- Source: —. Test: `internal/config/workerkinds_permission_test.go`. Mark: CHANGES (new key).

**PM-17**
- Given: a run spec with or without a permission mode.
- Then: the herdr and hc adapters start claude with that `--permission-mode`; a spec without one starts `auto`, as before.
- Source: —. Test: `internal/runtime/herdr/start_test.go`, `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**PM-18**
- Given: a run of a Claude kind, an endpoint kind or opencode, started by dispatch, as a stacked run, by a handover or after a quota fallback.
- Then: the run's spec carries its kind's permission mode (after a quota fallback, the fallback kind's), and its `run_started` event records it in the attr `permission_mode`, written in the transaction that writes the run; a handover's follow-up run records the mode of its own spec at the handover and starts with that mode even when a config reload changed the kind's mode before its launch; when it recorded `auto` and its kind no longer runs `auto` by then, it fails without starting (`errModeChanged`). A kind without an endpoint runs `auto`, as before; an opencode run takes none. The permission hook reads the mode from that event: one without the attr is a run from before and decides as `auto`; a missing event or an unknown mode denies an uncovered call at once with a message that the mode cannot be read; an unknown mode is never written.
- Source: —. Test: `internal/sched/dispatch_spawn_permission_test.go`, `internal/store/runpermission_test.go`, `internal/permission/dontask_test.go`. Mark: CHANGES (new).

**PM-19**
- Given: a run whose settings file cannot be written, and the settings of a `dontAsk` run.
- Then: the run fails and does not start. The settings of a `dontAsk` run carry the same allow and deny lists as a Claude run's; the mode adds no rule.
- Source: —. Test: `internal/sched/dispatch_spawn_permission_test.go`. Mark: CHANGES (new).

**PM-20**
- Given: a run in permission mode `dontAsk`, where Claude Code (measured with 2.1.352) calls no `PermissionRequest` hook but `PreToolUse` for every call, and a deny rule wins over a `PreToolUse` allow.
- Then: only its settings add a `PreToolUse` hook without a matcher, `fanin worker-hook unasked` (timeout 10 s); an `auto` run's settings get no hook more, also after a handover or a quota fallback. The hook carries the tool, its command or path and the `cwd`, and prints a `PreToolUse` allow or deny with the reason (`faninmcp.Protocol` 9). fanind gives no verdict and records nothing for `AskUserQuestion`, for a tool that needs no rule (outside `Bash`, `Edit`, `MultiEdit`, `Write`, `NotebookEdit`, `WebFetch`, `WebSearch` and `mcp__` tools), for a Bash command an allowlist entry matches, a compound one or one starting with a read-only command (`cat`, `grep`, `pwd`, `find`, `du`, `cd`, ...) or a read-only `git` subcommand (`git rev-parse`, `git log`, ...), and for a call of another tool whose family an entry names in any form (a `WebFetch(domain:...)` rule, a `NotebookEdit` path rule, a working-directory or `//`-absolute `Edit` rule, an `Edit` rule for `Write`, an `mcp__<server>` entry for its tools); it approves a scratch or move form and records `permission_approved`; any other call is denied at once and counted as in PM-15. In an `auto` run it gives no verdict; an unreadable mode denies.
- Source: review of PR #1090. Test: `pkg/faninmcp/hook_test.go`, `internal/report/hook_test.go`, `internal/permission/dontask_test.go`, `internal/sched/dispatch_spawn_permission_test.go`. Mark: CHANGES (new).
