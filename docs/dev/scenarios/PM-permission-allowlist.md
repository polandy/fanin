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
