## Task scope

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
  directory (`.github/workflows/`, `.gitea/workflows/`, `.forgejo/workflows/`), none held by another
  started task (SC-41) unless it is a companion of the task's own change (SC-37, SC-38), at most 10 self-widened files per
  fix round (SC-39), at most 20 entries, and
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
  worker. The answer covers only the head the question was about, kept as the question's `head`. Another head pushed
  meanwhile gets its own hygiene and scope check, which posts `fanin/scope` on it, and the owner is asked again when
  its files are outside; a slot wait (CH-10) can never merge it.
- Source: owner task fanin-1646 (the moved head). Test: `internal/sched/scope_widen_test.go`,
  `internal/sched/head_gating_test.go` (`TestLeftScopeOfAMovedHead`). Mark: CHANGES (C-LOOP).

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
  `x*.go`), then exact files of one directory with one extension become `dir/*.ext`, then, while still over the cap, the entries under the deepest directory holding two or more
  become `dir/**` (narrowest first; never a `{a,b}` brace glob, the matcher has none). A glob never covers a `quality.guard_paths` file, a workflow directory or `scripts/check-*`. Only a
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

**SC-14**
- A scope refusal because the files lie in another open task's `allowed_paths` and are no companions (SC-37, SC-38; a worker's scope question, or a
  `blocked` report whose `widen_paths` a push was refused on) where every file lies in the `allowed_paths` of other
  open tasks of the project replaces the task in one transaction: a replacement with the same prompt plus a line
  naming the owning tasks, the original's `after` (never the owning tasks, SC-26), `allowed_paths` the task's list
  merged with the files the run changed (SC-27); the original
  canceled with that replacement (`superseded_by`, OA-49) and reason `scope owned by <tasks>`; its scope question
  answered by `fanin`; one decision by `fanind`. The cancel ends the original's worker.
- Source: owner task 2026-12-07 (fanin-644). Test: `internal/sched/scope_replace_test.go`. Mark: CHANGES (C-LOOP).

**SC-15**
- The owner keeps the scope question, and nothing is written, when a file has no owning task, a file is a guarded
  path (`quality.guard_paths`, a forge workflow directory, an `Edit` rule of the worker deny list), or the task has a
  PR, a pushed branch (task `branch`/`pr`, a run result `pushed`, `done_pr` or with a PR), priority `high` or a
  label `release`, `secrets`, `deletion` or `deploy`. SC-4..SC-8 stay as they are.
- Source: owner task 2026-12-07 (fanin-644). Test: `internal/sched/scope_replace_test.go`. Mark: CHANGES (C-LOOP).

**SC-16**
- A store error during the replacement rolls back the replacement, the cancel and the answer together; it is an
  error, never a verdict.
- Source: owner task 2026-12-07 (fanin-644). Test: `internal/sched/scope_replace_test.go`. Mark: CHANGES (C-LOOP).

**SC-17**
- A `blocked` report of a run with an open scope question waits for the answer (the question stays open, the task is
  not parked): `Widen allowed_paths`, by the owner or by `fanin task scope --add`, nudges the worker on with
  `nudge-scope-widened`; `Leave as is` goes to the stuck question. A `blocked` report whose `widen_paths` the scope
  already covers nudges the worker on instead of raising the stuck question. `GET /api/v1/tasks/{id}` and the
  question lists carry `state` (`open` or `answered`) on every question.
- Source: owner task fanin-726. Test: `internal/sched/scope_widen_test.go`, `internal/api/owner_routes_test.go`. Mark: CHANGES (C-LOOP).

**SC-18**
- A file outside `allowed_paths` whose diff holds only import lines and qualifier renames (`stats.X` to `model.X`),
  every changed import pointing to a package inside `allowed_paths`, counts as in scope: `fanin/scope` and the push
  guard (GD-10) let it through, and the scope detail lists it as `import follow-up: <files>`. An import rewrite
  with any other changed line, an import of a package outside the scope, or a diff that cannot be read stays red
  (an unreadable diff is an error, never a verdict).
- Source: owner task fanin-846. Test: `internal/scope/imports_test.go`, `internal/verify/verify_test.go`.
  Mark: CHANGES (C-LOOP).

**SC-19**
- A `blocked` run with a scope question and further open questions (a worker tool question, a permission prompt)
  answered in any order: once the last answer sets the task running, a `Widen allowed_paths` answer sends the run
  back to work with a `run_state` event and `nudge-scope-widened`, and its next `done_pr` is a `result_reported`
  that gates the PR. A `done_pr` the worker reports between the scope answer and the last answer is kept as
  `late_result` with its PR and becomes the run's result then, with no nudge. `Leave as is` never sends the run back.
- Source: owner task fanin-924. Test: `internal/sched/scope_resume_test.go`,
  `internal/store/late_report_test.go`. Mark: CHANGES (C-LOOP).

**SC-20**
- A running task whose live run is `reported`, with no open question and a `late_result` newer than its report:
  the reconciliation pass adopts a late `done_pr` (the run back to `working`, the PR as its result, gated) or asks
  the owner once for any other kind; logged as `reconciled`.
- Source: owner task fanin-924. Test: `internal/sched/scope_resume_test.go`. Mark: CHANGES (C-LOOP).

**SC-21**
- A test file outside `allowed_paths` is inside when the file it tests (same directory and stem: Go `x_test.go` →
  `x.go`, JS `x.test.js` → `x.js`) is inside, new test files included. A test file with another stem, or one whose
  sibling lies outside, stays red. A protected path (`quality.guard_paths`, a workflow directory,
  `scope.CIGuardPaths`, `scope.ProtectedPaths`: `.github/`, `Makefile`, `secrets/`, ...) is never implied, whatever
  rule would reach it. `fanin/scope`, `fanin_verify` and the push guard (GD-10) apply it with the same function
  (`scope.Resolve`); the status description lists the files as `implied by the task: <files>`.
- Source: owner task fanin-978. Test: `internal/scope/implied_test.go`, `internal/verify/verify_test.go`.
  Mark: CHANGES (C-LOOP).

**SC-22**
- The scenario file of each scenario ID the task text cites (`LR-10` → `docs/dev/scenarios/LR-learning-loop.md`, the file named `<PREFIX>-*.md`, when it exists and
  holds that ID) and the spec page it links first (`../spec/learn.md`) are inside. A scenario file no cited ID
  points to, another spec page, a protected path and a page that cannot be read (an error, never a verdict) are
  not.
- Source: owner task fanin-978. Test: `internal/scope/implied_test.go`. Mark: CHANGES (C-LOOP).

**SC-23**
- A fixture that lists every value of an enum is inside when the PR's diff adds a constant of that enum to the file
  declaring it; the mapping enum → fixtures is `scope.Registries` (`EventType` → `scripts/render/stream-types.json`,
  `internal/api/testdata/snapshot.golden.json`, the OpenAPI copies). A diff that adds nothing to the enum (a
  comment, another type, another file) leaves the fixtures red.
- Source: owner task fanin-978 (fanin-612). Test: `internal/scope/implied_test.go`. Mark: CHANGES (C-LOOP).

**SC-24**
- fanind records the files a posted `fanin/scope` took as implied as one decision by `fanind` on the run (question
  `count <files> as inside the allowed_paths of <task>?`, the reason naming each file and its rule), so the reviewer
  and the stats see them; no scope question is raised for them. A head with no implied file records nothing.
- Source: owner task fanin-978. Test: `internal/sched/scope_widen_test.go`. Mark: CHANGES (C-LOOP).

**SC-25**
- A worker's `fanin_ask` scope question offers every path or glob the worker names (its `widen_paths` and the paths
  in the question and option text), minus those the task's `allowed_paths` already covers. A request naming an
  allowed and a new path offers only the new one, and answering `Widen allowed_paths` adds exactly those. A request
  naming only allowed paths opens no question: the tool answers that the paths are already allowed and the worker
  goes on.
- Source: owner task fanin-973. Test: `internal/ask/ask_test.go`. Mark: CHANGES (C-LOOP).

**SC-26**
- Given: fanind replaces a task for its scope (SC-14), and the task is in the fix lane, expedited or of higher
  priority than normal.
- Then: the replacement keeps the fix lane at the original's place, its fix cause, the fix-for links and the
  priority (OA-63), and waits only on what the original waited on: it gains no `after` on the owning tasks.
- Source: owner task fanin-971 (2026-12-14: a fix-lane replacement queued as normal after 33 unrelated tasks).
  Test: `internal/sched/replace_keep_test.go`. Mark: CHANGES (C-LOOP).

**SC-27**
- Given: a scope refusal for another open task's scope (SC-14).
- Then: before it looks for owning tasks fanind reads the files the run changed in its worktree, off the loop
  (commits past `origin/<base>`, uncommitted and untracked files), and keeps of the requested files and globs only
  the changed files outside the task's `allowed_paths`; the owning tasks and the replacement's `allowed_paths`
  follow from those. No such file, or a change list that cannot be read, takes no replacement: the scope question
  stays with the owner, or is raised as in SC-5 for a refused push. A run that ended, or a question answered while
  the list was read, takes nothing.
- Source: owner task fanin-971. Test: `internal/sched/replace_keep_test.go`, `internal/sched/branchwork_test.go`.
  Mark: CHANGES (C-LOOP).

**SC-28**
- Given: a worker's scope question was answered with an option other than `Widen allowed_paths` (e.g. "Drop
  Firefox") by the owner or in the pane.
- Then: every later run of the task gets that answer in its prompt as a binding `question → answer` line under
  `Owner answers (binding):`; a later scope question whose paths all lie in the answered question's `widen_paths`
  is not asked again but answered with the recorded answer (no new question row). An unreadable answer record
  refuses the spawn or the question with an error; a widening answer is not recorded as a constraint.
- Source: owner task fanin-1009 (2026-12-15: honeycomb-431 asked the Firefox scope question again in run 3). Test:
  `internal/sched/scope_answers_test.go`, `internal/owner/scope_test.go`. Mark: CHANGES (C-LOOP).

**SC-29**
- Given: a running task asks to widen `allowed_paths` (a worker's scope question, or a `blocked` report whose
  `widen_paths` a push was refused on), and every other open task whose `allowed_paths` hold a requested file never
  started: `queued` or `backlog`, no run, no branch, no PR, and not in the task's `after`.
- Then: those holders do not refuse the widening; when the rest of the rule passes (SC-4) fanind widens the running
  task (its question answered `Widen allowed_paths` by `fanin`, a blocked run nudged on), and each holder gains an
  `after` on the task in the same transaction, its `allowed_paths` unchanged; the decision's reason names the
  holders. No replacement is queued and the task is not canceled. A holder that is running (or paused, waiting for
  the owner, or with a PR) that holds a file (SC-41) keeps the refusal, and the replacement of SC-14 stays, unless the files are companions
  (SC-37, SC-38).
- Source: owner task fanin-1025 (2026-12-15: honeycomb-437 and honeycomb-440 were replaced for paths held only by
  queued tasks; 440's work was done). Test: `internal/sched/scope_holder_test.go`. Mark: CHANGES (C-LOOP).

**SC-30**
- Given: a running task's worker asks a scope question (`widen_paths` files, directories or globs) while
  `scope_auto_widen` is on.
- Then: when its recommended option is `Widen allowed_paths` and no path is protected, fanind answers it itself
  (answered by `fanin`): it widens like SC-4, logs `scope_widened` by `fanind` with the worker's question as the
  reason and records one decision taken by `fanind` (`fanin decision list`); no owner question. Protected: the
  project's `quality.guard_paths`, forge workflow directories and other CI directories (`.github/`, `.gitea/`,
  `.forgejo/`), verify and CI mirror scripts (`scripts/verify*`, `scripts/ci*`, `scripts/check-*`), lint, scope and
  Claude config (`.golangci*`, `Makefile`, `.claude/`, except a feature map, SC-33), and secret-like files (`secrets/`, `*.pem`, `*.key`, `.env*`);
  a glob or directory that may cover one is protected too. One protected path among many keeps the question open and
  its text names the protected paths; a recommendation to keep the scope is never answered by fanind, and a scope question fanind raised itself after a
  refusal (SC-5, SC-11) is never weighed again. A path in
  another open task's scope keeps the SC-14, SC-29, SC-37 and SC-38 rules; paths are repo-relative, so another project's files
  cannot be named.
- Source: owner task fanin-1007 (2026-12-15: cases fanin-577, honeycomb-453, fanin-485). Test:
  `internal/scope/widen_test.go`, `internal/sched/scope_widen_test.go`, `internal/store/question_test.go`.
  Mark: CHANGES (C-LOOP).

**SC-31**
- Given: a running task (of any priority) asks to widen by exact files that only never-started tasks hold, through
  broad globs such as `cmd/**/testdata/**` or `config/**`, while other queued tasks hold globs that merely share a
  literal prefix with them (`cmd/fanin/*.go`).
- Then: on a worker's scope question recommending `Widen allowed_paths` and on a `blocked` report with `widen_paths`
  alike, fanind widens the task itself (SC-29): `scope_widened` by `fanind`, one decision, the question answered by
  `fanin`, no owner question and no replacement tried. The holders whose globs cover a file gain an `after` on the
  task; a task whose glob only shares a prefix with an exact file holds none of it and gains nothing. A holder with
  a run, a pushed branch or a PR that holds a file (SC-41) keeps the owner question (but for companions, SC-37, SC-38) and the high-priority task is not canceled; a protected
  path keeps it and the text names the path. A brace pattern in `widen_paths` or in the question's text
  (`config-effective-{alpha,beta}.{json,yaml}.golden`) is stored expanded, never as a literal path; a nested or
  unbalanced one is dropped, and a question with no path left is refused.
- Source: owner task fanin-1030 (2026-12-15: fanin-1026, high priority, asked to widen by config and testdata
  files held only by queued tasks, and the owner got the question). Test: `internal/sched/scope_broad_holder_test.go`,
  `internal/ask/ask_test.go`, `internal/pathglob/pathglob_test.go`, `internal/scope/disjoint_test.go`.
  Mark: CHANGES (C-LOOP).

**SC-32**
- Given: a task of any lane, a fix-lane task included, whose push the guard refused for spec, scenario or other
  `docs/dev/**` and `docs/user/**` files only (`docs/dev/spec/sweep.md`, `docs/dev/scenarios/SW-sweep.md`), in a project
  with `scope_auto_widen` off or on.
- Then: fanind widens the task itself (SC-4): `scope_widened` by `fanind`, one decision taken by `fanind`, no owner
  question. A request with a workflow, CI, guard or secret file, a glob, or a file another started task holds
  that is no companion (SC-37, SC-38) still raises the scope question. An open scope question never also raises the
  `parked` question for the same fix-lane task: one question per cause.
- Source: owner task fanin-1041 (2026-12-16: fix-lane task 945 asked about two doc files and was parked with a second
  "unpark?" question). Test: `internal/scope/widen_test.go`, `internal/sched/scope_widen_test.go`,
  `internal/sched/pileup_test.go`. Mark: CHANGES (C-LOOP).

**SC-33**
- Given: a task whose push the guard refused for a project's feature maps (`.claude/skills/verify-<project>/features/*.md`,
  e.g. `verify-honeycomb/features/cull-grid.md`), which its review rules require to be kept up to date, or whose
  worker asks to widen by them in a scope question recommending `Widen allowed_paths`.
- Then: both paths classify a path the same way (`scope.Protected`): an exact feature map file counts as a doc file
  and fanind widens it itself (SC-4, SC-30; `scope_widened` by `fanind`, one decision, no owner question), also with
  `scope_auto_widen` off (SC-32). Every other file under `.claude/` (hooks, `settings.json`, skill scripts), a guard
  path, a workflow or CI directory, a verify script, lint config and secret-like files stay protected on both paths:
  the refused push and the scope question raise the owner question naming the path. A feature map glob or directory
  stays protected.
- Source: owner task fanin-1060 (2026-12-17: honeycomb-503's push was widened by fanind, honeycomb-504's identical
  question for the same three maps was refused as protected). Test: `internal/scope/widen_test.go`,
  `internal/sched/scope_widen_test.go`. Mark: CHANGES (C-LOOP).

**SC-34**
- Given: a project with `scope_shared_paths: [scripts/scenario-open.txt, quality/baseline.json]` and a task whose
  `allowed_paths` hold neither, whose PR removes an open line and lowers `scenario_open`
  ([spec](../spec/gate.md#shared-paths-scenarios-sc-34-to-sc-36)).
- Then: `fanin/scope`, `fanin_verify` and the push guard pass, listing the files as implied (`shared path,
  tightened`); fanind raises no scope question and widens nothing for them. Two tasks whose `allowed_paths` share
  only shared paths start side by side in a serial_parallel disjoint project. A shared path entry that is a glob, a
  directory, or lies under a workflow, CI guard or secrets path is a config error.
- Source: owner task fanin-1101 (2026-12-21: the RH chain fanin-1095, fanin-1097, fanin-1098 were replacements
  waiting on every owner of the two ratchet files). Test: `internal/loosen/loosen_test.go`,
  `internal/scope/shared_test.go`, `internal/verify/verify_test.go`, `internal/sched/scope_shared_test.go`,
  `internal/config/shared_test.go`. Mark: CHANGES (C-LOOP).

**SC-35**
- Given: such a task whose PR loosens a shared path it does not own: an open line added or reworded, a count up, a
  floor down or removed, a new key, or no readable patch.
- Then: the file stays outside the scope: `fanin/scope` is red and the push guard refuses the push. fanind never
  widens a scope onto a shared path (`a path is a shared path (scope_shared_paths) that the diff loosens`), also not
  for a worker's scope question, so the owner gets the scope question. This holds under `scope_mode: advise` too.
- Source: owner task fanin-1101. Test: `internal/loosen/loosen_test.go`, `internal/scope/shared_test.go`,
  `internal/verify/verify_test.go`, `internal/sched/scope_shared_test.go`, `internal/scope/area_test.go`,
  `internal/sched/scope_hint_floor_test.go`. Mark: CHANGES (C-LOOP).

**SC-36**
- Given: two branches that each add a test for a different open scenario, remove its open line and lower
  `scenario_open`; one merges first.
- Then: the other merges the base (the union merge of the open list may bring the first branch's line back, the
  baseline may keep a stale count) and recomputes with `scenariocheck -prune`: every open line whose ID has a test
  and every repeated line is dropped, `scenario_open` is set to the count, and the branch's diff against the new base
  is still a tightening. The worker prompt of a project with shared paths names them and this recompute rule, never
  a scope widening.
- Source: owner task fanin-1101. Test: `internal/scenariocheck/prune_test.go`,
  `internal/scenariocheck/prune_integration_test.go`, `cmd/scenariocheck/main_test.go`,
  `internal/prompt/prompt_test.go`. Mark: CHANGES (C-LOOP).

**SC-37**
- Given: a project with `scope_companions: [{when: internal/config/**, allow: config/schema/**}]` and a task owning
  `internal/config/` that asks, by a scope question, a refused push or a red `fanin/scope`, for an exact schema file a
  started task holds ([spec](../spec/gate.md#companions-another-started-task-holds-scenarios-sc-37-sc-38)).
- Then: fanind widens the task itself (SC-4) with one decision that names the rule; the holder keeps its
  `allowed_paths` and gains no `after`, and no replacement (SC-14) is tried, also under `serial_parallel: disjoint` and
  `optimistic`. A
  file the task came to own while fanind read the base passes without a second widening or decision, also when that
  read failed: the question is answered, a blocked worker nudged on. A `when` that matches nothing the
  task owns, or one held file without a rule, is refused as before; a protected, guard or workflow file in the request
  keeps all of it a question. A store error rolls the widening back. A rule whose
  `allow` can reach a guarded path or one on the owner-path list is a config error naming the key, the glob and the
  fix; a reload applies new rules at once.
- Source: owner task fanin-1104 (2026-12-22: 96 tasks in 14 days asked about predictable companions). Test:
  `internal/scope/companion_test.go`, `internal/owner/companion_test.go`, `internal/sched/scope_companion_test.go`,
  `internal/config/companion_test.go`, `internal/pathglob/meet_test.go`. Mark: CHANGES (C-LOOP, C-CONFIG).

**SC-38**
- Given: a task that asks for an exact file a started task holds, and no `scope_companions` rule for it.
- Then: it passes like SC-37 when an open blocker of the newest review of the task's own PR names it
  (`review_blocker`), it is the test file of an owned file (`test_sibling`), it is missing on the base in a directory
  where the task owns an existing file (`new_file`), or it lies under `docs/user/`, `docs/dev/spec/` or
  `docs/dev/scenarios/` and the task owns a code file (`own_docs`). A file only the worker's request names, one a
  blocker of an older review names, a path the base already has and a doc of a task without code are refused as
  before. A protected, guard or workflow file, and one on the owner-path list, goes to the owner. A review result, base
  tree or owner-path list that cannot be read refuses the pass, tries no replacement and leaves the question open.
- Source: owner task fanin-1104. Test: `internal/scope/companion_test.go`, `internal/owner/companion_test.go`,
  `internal/sched/scope_companion_test.go`. Mark: CHANGES (C-LOOP).

**SC-39**
- Given: a task fanind widened by 10 files on its own.
- Then: the 11th file of the same fix round is refused (`more than 10 files of this task on its own in this round`). The
  first red gate verdict or not-ready review on a new head starts the count at 0; a repeated verdict on that head, a
  ready review and a daemon restart do not. The cap of 20 entries still refuses across rounds
  ([spec](../spec/gate.md#the-cap-counts-per-fix-round-scenarios-sc-39)).
- Source: owner task fanin-1104 (2026-12-22: a task with several review rounds stopped at 10 files the review had
  named). Test: `internal/owner/companion_test.go`, `internal/store/scope_widen_test.go`,
  `internal/scope/companion_test.go`. Mark: CHANGES (C-LOOP).

**SC-40**
- Given: a gating task whose live run is `reported`, with no open question and a `late_result` newer than its report.
- Then: the reconciliation pass adopts a late `done_pr` for the task's own PR once (as SC-20 does for a running task),
  so the PR merges once its gate is green. A late `done_pr` that names another PR asks the owner once, naming both PRs,
  and merges nothing. A late result of any other kind asks nobody and changes nothing. A store error while adopting is
  returned and leaves the run's result as it was.
- Source: owner task fanin-1234. Test: `internal/sched/scope_resume_test.go`. Mark: CHANGES (C-LOOP).

**SC-41**
- Given: a task asks, by a scope question, a refused push or a red `fanin/scope`, for exact files that another started
  task covers only by a glob or directory (`config/**`), and that task's branch has not changed them
  ([spec](../spec/gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45)).
- Then: fanind widens the task (SC-4) and answers the question as `fanin`, with one decision that names the files; the
  holder keeps its `allowed_paths` and gains no `after`. A request that holds a glob or directory, a covering task that
  is paused without ever having started, and a serial project with `serial_parallel: disjoint` or `optimistic`
  (CH-62, CH-93) refuse as before.
- Source: owner task fanin-1680 (2026-12-24: 70 of 110 scope questions in three days met a started task's glob). Test:
  `internal/scope/companion_test.go`, `internal/owner/auto_widen_test.go`, `internal/sched/scope_broad_holder_test.go`.
  Mark: CHANGES (C-LOOP).

**SC-42**
- Given: the request of SC-41, and the diff of the holder's branch against the base holds one of the files.
- Then: fanind refuses (`a path is in the allowed_paths of another open task`) and widens nothing; the question stays
  with the owner, unless the replacement of SC-14 applies.
- Source: owner task fanin-1680. Test: `internal/scope/companion_test.go`, `internal/owner/auto_widen_test.go`,
  `internal/sched/scope_broad_holder_test.go`. Mark: CHANGES (C-LOOP).

**SC-43**
- Given: the request of SC-41, and an entry of the holder's `allowed_paths` names one of the files exactly.
- Then: fanind refuses as in SC-42, whether or not the holder changed the file.
- Source: owner task fanin-1680. Test: `internal/scope/companion_test.go`, `internal/sched/scope_broad_holder_test.go`.
  Mark: CHANGES (C-LOOP).

**SC-44**
- Given: the request of SC-41, and the diff of the holder's branch cannot be read (git fails, no worktree, no reader).
- Then: fanind refuses with the unreadable rule, widens nothing, tries no replacement and leaves the question open. A
  companion (SC-37, SC-38) needs no diff and still passes. A store that cannot be read is an error, not a refusal.
- Source: owner task fanin-1680. Test: `internal/scope/companion_test.go`, `internal/owner/auto_widen_test.go`,
  `internal/sched/scope_broad_holder_test.go`. Mark: CHANGES (C-LOOP).

**SC-45**
- Given: the request of SC-41 for a protected path, or for a path on the project's owner-path list.
- Then: fanind refuses (`a path is protected ...`, `... on the owner-path list ...`), although only a glob covers the
  path, and the question stays with the owner.
- Source: owner task fanin-1680. Test: `internal/scope/companion_test.go`,
  `internal/sched/scope_broad_holder_test.go`. Mark: CHANGES (C-LOOP).

**SC-46**
- Given: a worker's scope question fanind weighs and refuses, by any rule.
- Then: one `auto_refused` event for the task and run has the attr `rule` with the refusal text and `question` with the
  question's ID, and the later `question_answered` event of that question has the same `rule`. A question fanind never
  refused has none; an unreadable old event does not block the answer
  ([spec](../spec/gate.md#a-refused-scope-question-is-recorded-scenarios-sc-46)).
- Source: owner task fanin-1680. Test: `internal/sched/scope_broad_holder_test.go`, `internal/store/question_test.go`,
  `internal/model/attrs_test.go`. Mark: CHANGES (C-LOOP).

**SC-47**
- Given: the request of SC-41, and the holder's worktree is not at rest on the holder's branch: a rebase or merge
  stopped on a conflict, a detached `HEAD`, another branch checked out, or no branch at all.
- Then: the diff counts as unreadable and fanind refuses as in SC-44, also when `HEAD` shows no change to the file. At
  rest, the diff is that of the holder's branch by name, not of `HEAD`
  ([spec](../spec/gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45)).
- Source: guard check of PR 943, owner task fanin-1680. Test: `internal/sched/scope_broad_holder_test.go`,
  `cmd/fanind/branch_files_integration_test.go`. Mark: CHANGES (C-LOOP).

**SC-48**
- Given: the request of SC-41, and the holder's branch on origin holds commits its worktree lacks, fetched there or not.
- Then: a file changed on the local branch or on the branch head of origin is changed, and fanind refuses as in SC-42. A
  pure merge of the base on origin changes nothing, and a branch that was never pushed is read locally alone. When
  origin cannot be read, fanind refuses as in SC-44. No ref of the holder's worktree moves
  ([spec](../spec/gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45)).
- Source: second guard check of PR 943, owner task fanin-1680. Test: `internal/sched/scope_broad_holder_test.go`,
  `cmd/fanind/branch_files_integration_test.go`. Mark: CHANGES (C-LOOP).

**SC-49**
- Given: the request of SC-41, and the holder's worktree is on a worker host, whose clone has no origin.
- Then: the diff joins the local branch, read on the host, and the branch head of origin, read in the project's mirror on
  the control host, and SC-41, SC-42 and SC-48 hold as for a worktree here. No ref moves on the host or in the mirror.
  When the project has no mirror or origin cannot be read, fanind refuses as in SC-44
  ([spec](../spec/gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45)).
- Source: review of PR 943, owner task fanin-1680. Test: `internal/sched/scope_broad_holder_test.go`,
  `cmd/fanind/remotehosts_test.go`, `cmd/fanind/branch_files_integration_test.go`. Mark: CHANGES (C-LOOP).

**SC-50**
- Given: the request of SC-41, and the run of the holder recorded a branch or PR head (GH-31) that is not the branch of the
  holder's worktree.
- Then: the diff counts as unreadable and fanind refuses as in SC-44; the recorded branch is not diffed
  ([spec](../spec/gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45)).
- Source: independent guard check of PR 943, owner task fanin-1680. Test: `internal/sched/scope_holder_test.go`.
  Mark: CHANGES (C-LOOP).

**SC-51**
- Given: the request of SC-41, and the holder reported one `done_pr` whose PR is not proven to be on the branch of its
  worktree: the PR heads another branch (GH-64) or a fork, or its head cannot be read.
- Then: the diff counts as unreadable and fanind refuses as in SC-44, whatever became of the task meanwhile. A report that
  arrives while the diff is read counts too. When the forge names the holder's branch as the head, SC-41 and SC-42 hold
  ([spec](../spec/gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45)).
- Source: independent guard check of PR 943, owner task fanin-1680. Test: `internal/sched/scope_holder_test.go`.
  Mark: CHANGES (C-LOOP).

**SC-52**
- Given: a request names a file with an escaped glob character, such as `app/x\].ts` for `app/x].ts`.
- Then: the entry is no exact file, so the diff rule of SC-41 does not apply: a glob of a started task holds it and
  fanind refuses with the other-task rule, and a refused push is refused as no exact file
  ([spec](../spec/gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45)).
- Source: independent guard check of PR 943, owner task fanin-1680. Test: `internal/scope/widen_test.go`,
  `internal/sched/scope_broad_holder_test.go`. Mark: CHANGES (C-LOOP).

**SC-53**
- Given: the request of SC-41, and the holder's one accepted `done_pr` names another branch than its worktree's, or the PR's
  head commit is not the head of that branch on origin.
- Then: the diff counts as unreadable and fanind refuses as in SC-44 ([spec](../spec/gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45)).
- Source: second independent guard check of PR 943, owner task fanin-1680. Test: `internal/sched/scope_holder_test.go`.
  Mark: CHANGES (C-LOOP).

**SC-54**
- Given: the request of SC-41, and the holder is in any other state than one live or succeeded run that reported nothing or
  had exactly one result accepted, a `done_pr`: a result without a PR, a second or late result, a report that was not stored
  (a second late one of its kind, a refused one, a repeated `done_pr` on another branch, one of an ended run), a run that
  timed out, was handed over, failed or was canceled, or an earlier run.
- Then: the holder holds every file its globs name, whatever its diff says, and fanind refuses as in SC-42. A report that was
  not stored leaves one `progress` event with the attr `report_dropped` per run,
  except a plain repeat and a malformed report that names neither a PR nor a branch
  ([spec](../spec/gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45)).
- Source: guard check 6 of PR 943, owner task fanin-1680. Test: `internal/sched/scope_holder_test.go`,
  `internal/report/dropped_test.go`, `internal/model/attrs_test.go`. Mark: CHANGES (C-LOOP).

**SC-55**
- Given: a GitHub pull request whose branch was rebased or force-pushed onto a base that gained files.
- Then: its changed files (`fanin/scope`, gate, review, verify) are those since the merge base of the current base
  branch and the current head, never the base's own; at 300 or more files the paged pull request list is read
  instead, and an unreadable or failed answer is an error, never an empty list
  ([spec](../spec/forge.md#changed-files-of-a-github-pull-request-scenarios-sc-55)).
- Source: owner task fanin-1305. Test: `internal/forge/github/files_test.go`,
  `internal/forge/github/files_internal_test.go`. Mark: NEW.

**SC-56**
- Given: a worker waits in `fanin_ask` on a scope question and fanind answers it `Widen allowed_paths` itself.
- Then: the call returns that option as fanind's pick with the widened paths, not marked as an owner answer. A
  widening that fails keeps the question open and the call waiting; a question closed because its run ended, it was
  superseded, its task was replaced or canceled still reads as closed
  ([spec](../spec/worker-contract.md#ask)).
- Source: owner task fanin-1115 (a worker dropped the change its widening was for). Test:
  `internal/ask/selfwiden_test.go`, `pkg/faninmcp/ask_test.go`. Mark: NEW.

**SC-57**
- Given: a project with `scope_mode: advise` (default `enforce`, only from the owner's config) and a branch that changes a
  file outside the task's `allowed_paths` that is none of SC-65's held files.
- Then: `fanin_verify`, the push guard and `fanin_push` pass as if the file were allowed and name it once in their answer; a
  failing step still fails. A diff that cannot be read is an error. Under `enforce` the push is refused as in GD-10
  ([spec](../spec/gate.md#scope-as-a-hint-scenarios-sc-57-to-sc-64)).
- Source: owner task fanin-1744. Test: `internal/verify/scope_hint_test.go`, `internal/guard/guard_test.go`,
  `cmd/fanind/push_test.go`, `internal/sched/deliver_test.go`, `pkg/faninmcp/note_test.go`,
  `internal/config/scope_mode_test.go`. Mark: NEW.

**SC-58**
- Given: SC-57's project and a reported PR with files outside `allowed_paths`, none of them held (SC-65).
- Then: `fanin/scope` is success and its description counts the files; the gate goes on, nothing is widened and no question
  is asked. An unreadable file list posts nothing and goes to the owner as an error. Under `enforce` the files are widened
  or asked about as in SC-4 and SC-5.
- Source: owner task fanin-1744. Test: `internal/sched/scope_hint_test.go`, `internal/scope/area_test.go`,
  `cmd/fanind/scope_hint_wiring_test.go`. Mark: NEW.

**SC-59**
- Given: SC-57's project, and a worker that asks a scope question or reports `blocked` for files outside `allowed_paths`,
  none of them held (SC-65).
- Then: `fanin_ask` answers at once that the list is a hint and opens no question; one with an owner-only class is asked
  without the paths. The `blocked` run goes back to work with `nudge-scope-hint`; after 3 of them the report is handled as any
  other `blocked` one, and one with reason `needs_secret` is so at once. A scope question that still gets in is closed as superseded. The worker prompt says that the list is a
  hint.
- Source: owner task fanin-1744. Test: `internal/sched/scope_hint_test.go`, `internal/ask/hint_test.go`,
  `cmd/fanind/scope_hint_wiring_test.go`. Mark: NEW.

**SC-60**
- Given: an open scope question, and `fanin config reload` (or a restart) that sets `scope_mode: advise`.
- Then: fanind closes the question as superseded; a worker waiting in `fanin_ask` is told to go on, a `blocked` run is sent
  back to work, and the PR of a reported run gets a green `fanin/scope` and its gate. A widening or replacement still being
  read off the loop at the reload changes nothing. The question of a learn or webhook task stays open, and so
  does one on a held file (SC-65).
- Source: owner task fanin-1744. Test: `internal/sched/scope_hint_test.go`, `internal/ask/hint_test.go`,
  `internal/config/scope_mode_test.go`. Mark: NEW.

**SC-61**
- Given: SC-57's project and a learn task, a verify-maintain task or a task a webhook queued (label `webhook`, or an ID of the form
  `<project>-issue-<n>` or `<project>-alert-<hex>`).
- Then: its `allowed_paths` stay a fence as under `enforce`: verify and push refuse a file outside and `fanin/scope` is red;
  fanind never widens or replaces it, so every request is the owner's scope question.
- Source: owner task fanin-1744. Test: `internal/sched/scope_hint_test.go`, `internal/verify/scope_hint_test.go`,
  `internal/intake/webhook_test.go`, `internal/model/fence_test.go`, `cmd/fanind/scope_outside_test.go`. Mark: NEW.

**SC-62**
- Given: SC-57's project and a review of a PR with files outside `allowed_paths`; a file moved into the area counts by its
  old name.
- Then: the prompt lists their names as quoted data, read by fanind from the forge, with the task text and no reason from the
  worker; a file is a blocker only when it clearly has nothing to do with the task, else at most a note. A renumbered series
  file that `fanin/scope` takes as in scope (CH-106) is not listed. An unreadable file list or head is an error and no
  review runs. Under `enforce` the prompt is unchanged.
- Source: owner task fanin-1744. Test: `internal/review/outside_test.go`, `internal/review/outside_prompt_test.go`,
  `internal/scope/area_test.go`, `cmd/fanind/scope_outside_test.go`, `cmd/fanind/scope_hint_wiring_test.go`. Mark: NEW.

**SC-63**
- Given: SC-57's project and a PR that adds a file in a screenshot or log folder (`.shots/`, `shots/`, `.screenshots/`,
  `.logs/`) or an editor, merge or OS leftover (`.idea/`, `.DS_Store`, `*.swp`, `*.orig`, ...).
- Then: PR hygiene names the files and sends the worker back like a broken PR rule (PH-10, PH-12). A file the base branch
  tracks is no leftover, nor is an `*.orig` or the like in a `testdata` folder. An unreadable file list or base file is an error.
- Source: owner task fanin-1744. Test: `internal/hygiene/leftover_test.go`, `internal/sched/scope_hint_test.go`,
  `cmd/fanind/scope_hint_wiring_test.go`. Mark: NEW.

**SC-64**
- Given: SC-57's project and a PR that changes an owner path (QL-16) or loosens a `quality.guard_paths` file (QL-6).
- Then: `fanin/scope` is green and the gate still holds the PR for the owner's go, as under `enforce`.
- Source: owner task fanin-1744. Test: `internal/sched/scope_hint_test.go`. Mark: NEW.

**SC-65**
- Given: SC-57's project and a change outside `allowed_paths` of a fixed protected path (workflow and forge directories,
  `Makefile`, `.golangci*`, check, ci and verify scripts, `.claude/`, secret-like files), also by moving the file away, whether or
  not the project lists the path itself.
- Then: it stays held as under `enforce`: `fanin_verify` and the push guard refuse the push, `fanin/scope` is red, and fanind
  widens nothing and asks the owner, naming only the held files. `fanin_ask` asks with those files alone. A question on one stays
  open when the mode changes to `advise` ([spec](../spec/gate.md#scope-as-a-hint-scenarios-sc-57-to-sc-64)). A widening
  is no go: the gate still holds the PR as in QL-60 and QL-61.
- Source: guard check of PR #1009. Test: `internal/scope/area_test.go`, `internal/verify/scope_hint_test.go`,
  `internal/ask/hint_test.go`, `internal/sched/scope_hint_floor_test.go`. Mark: NEW.

**SC-66**
- Given: a file on the gate's fixed protected paths (QL-60, QL-61).
- Then: no automatic widening takes it, on a refused push and on a worker's scope question alike, in every project. The
  gate and the widening rule read one list, so an entry added there counts for both.
- Source: owner task fanin-1745. Test: `internal/scope/widen_test.go`. Mark: CHANGES (new).
