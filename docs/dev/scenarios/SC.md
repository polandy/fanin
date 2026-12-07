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

**SC-4**
- A red `fanin/scope` on a reported PR head whose outside files pass fanind's widening rule is widened by fanind
  itself: every path an exact file (no glob, no directory), none under `quality.guard_paths` or a forge workflow
  directory (`.github/workflows/`, `.gitea/workflows/`, `.forgejo/workflows/`), none in another open task's
  `allowed_paths`, at most 10 self-widened files per task in all, at most 20 entries, and
  `projects.<p>.scope_auto_widen` on (default true). fanind widens like `fanin task scope --add`, logs
  `scope_widened` with actor `fanind` and the files, records one decision taken by `fanind`, posts `fanin/scope`
  again on the current head and goes on with the gate: no worker run, no question.
- Source: —. Test: `internal/scope/widen_test.go`, `internal/sched/scope_widen_test.go`,
  `internal/store/scope_widen_test.go`. Mark: CHANGES (C-LOOP).

**SC-5**
- When the rule refuses, fanind changes nothing and raises one scope question: `widen_paths` holds the files, the
  text names them and the first rule that failed. `scope_auto_widen: false` refuses every widening.
- Source: —. Test: `internal/scope/widen_test.go`, `internal/sched/scope_widen_test.go`,
  `internal/config/scope_widen_test.go`. Mark: CHANGES (C-LOOP).

**SC-6**
- `Widen allowed_paths` on that question applies the paths, posts `fanin/scope` again and goes on with the gate with
  no second question. `Leave as is` changes nothing: the gate runs on the head with `fanin/scope` red and nudges the
  worker.
- Source: —. Test: `internal/sched/scope_widen_test.go`. Mark: CHANGES (C-LOOP).

**SC-7**
- The repost after a widening finds the PR from the newest run that reported one, so a widening after run 1's
  `done_pr` and run 2's `blocked` posts on run 1's PR. A task without a PR gets no post.
- Source: —. Test: `internal/sched/scope_widen_test.go`. Mark: CHANGES (C-LOOP).

**SC-8**
- A worker's scope question (`fanin_ask` with `widen_paths`) passes the same rule: fanind answers it with
  `Widen allowed_paths` itself, else it waits for the owner. A `blocked` report while the PR's files leave the scope
  goes through the rule instead of the stuck question: a widening nudges the worker on (`nudge-scope-widened`), a
  refusal raises the scope question. The worker prompt says a file outside the scope is requested with a scope
  question naming exact files, never with `blocked`.
- Source: —. Test: `internal/sched/scope_widen_test.go`, `internal/prompt/prompt_test.go`. Mark: CHANGES (C-LOOP).

**SC-9**
- A push the guard refuses for files outside `allowed_paths` reaches fanind as a `blocked` report whose
  `widen_paths` name the files (at most 20, `blocked` only). The files still outside the scope pass the same rule
  whether or not a PR exists: a pass widens (`scope_widened` by `fanind`, one decision) and nudges the worker on
  with `nudge-scope-widened`, no question; a refusal (a guard path, a workflow file, `scope_auto_widen: false`, ...)
  raises the scope question as in SC-5. The verify scope step tells the worker to report so.
- Source: —. Test: `internal/sched/scope_widen_test.go`, `internal/model/result_test.go`,
  `internal/report/report_test.go`. Mark: CHANGES (C-LOOP).

**SC-10**
- A widening that would leave `allowed_paths` over 20 entries (the owner's `Widen allowed_paths` answer,
  `fanin task scope --add`, fanind's own widening) compacts the merged list first, deterministically: exact files of
  one directory with a common basename prefix and extension become `dir/prefix*.ext` (`x.go` + `x_test.go` →
  `x*.go`), then exact files of one directory with one extension become `dir/*.ext`. A glob never reaches past one
  directory level and never covers a `quality.guard_paths` file, a workflow directory or `scripts/check-*`. Only a
  list still over the cap is refused.
- Source: —. Test: `internal/scope/compact_test.go`, `internal/owner/scope_test.go`,
  `internal/sched/scope_widen_test.go`. Mark: CHANGES (C-LOOP).

**SC-11**
- When no compaction brings `allowed_paths` plus the files under the cap, fanind raises no scope question with a
  widen option that cannot succeed: it raises the stuck question, whose text states the overflow and asks to
  replace `allowed_paths` with broader globs or split the task.
- Source: —. Test: `internal/sched/scope_widen_test.go`. Mark: CHANGES (C-LOOP).

**SC-12**
- A successful `fanin task scope --add` whose result covers every `widen_paths` entry of an open scope question
  closes it (answer `Widen allowed_paths`, answered by `fanin`) and resumes the task by itself; a question with a
  path left uncovered stays open.
- Source: —. Test: `internal/owner/scope_test.go`. Mark: CHANGES (C-LOOP).

**SC-13**
- A bracket in an `allowed_paths` segment is a glob character class, so `src/routes/[id]/**` never matches the
  folder `[id]`; the escaped `src/routes/\[id\]/**` does. `fanin task add` refuses an entry with an unescaped bracket
  that matches no file tracked in the project's clone and shows the escaped form; an escaped entry and an ordinary
  pattern pass.
- Source: —. Test: `internal/scope/scope_test.go`, `internal/intake/intake_test.go`. Mark: CHANGES (C-LOOP).
