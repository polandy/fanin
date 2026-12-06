## 21. Task scope

A task's `allowed_paths` and the `fanin/scope` commit status ([spec](spec/gate.md#task-scope-scenarios-sc-1-sc-2)).

**SC-1**
- A task takes optional `allowed_paths` (`fanin task add --allow`, repeatable): at most 20 repo-relative paths or
  globs. An empty entry, an absolute path, a drive prefix, a backslash (so a UNC path), a `..` segment, a control
  character or a malformed glob is a 400 (usage error, exit 2) and queues nothing.
- Source: —. Test: `internal/scope/scope_test.go`, `internal/intake/intake_test.go`,
  `internal/api/task_routes_test.go`, `cmd/fanin/cmd_task_test.go`. Mark: CHANGES (C-CONFIG).

**SC-2**
- On every reported PR head that passed the head check, fanind posts `fanin/scope` before the gate: failure when the
  PR's diff against its base touches a file outside `allowed_paths`, success otherwise or when the task has none.
  A failure is a CI red and nudges the worker; a file list or post that fails goes to the owner and never gates.
  The guard checks the same diff with the same matcher before the push (GD-10).
  `fanin/scope` alone is no CI: such a head is PENDING `no checks`, never green.
- Source: —. Test: `internal/scope/scope_test.go`, `internal/sched/scope_test.go`, `cmd/fanind/scope_test.go`,
  `internal/gate/github_test.go`, `internal/gate/gitea_test.go`. Mark: CHANGES (C-LOOP).

**SC-3**
- The owner widens a live task's `allowed_paths` with `fanin task scope <task> --add <glob>...` (`--reason` optional;
  API `POST /api/v1/tasks/{id}/scope`). The globs pass `scope.Validate` together with the existing list (an invalid
  glob, none, or more than 20 in all is a 400 and changes nothing; a finished task is a 409). The change is logged as
  `scope_widened`, and fanind posts `fanin/scope` again on the reported PR head, green when the diff now fits, with
  no second question. A worker's `fanin_ask` with `widen_paths` and no class is a scope question; answering its
  `Widen allowed_paths` option applies those paths the same way. The widened scope survives a restart.
- Source: —. Test: `internal/owner/scope_test.go`, `internal/sched/scope_test.go`, `internal/ask/ask_test.go`,
  `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`, `internal/store/question_test.go`.
  Mark: CHANGES (C-LOOP).
