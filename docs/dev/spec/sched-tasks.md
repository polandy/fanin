# Scheduler: task kinds

Analysis, plan and opencode-delivered tasks, blocked reasons and the learn trigger. Index and shared context: [sched](sched.md).

## Analysis tasks (FP-3, GH-11, GH-12)

An analysis task (`fanin task add --analyze`) ends by the result its run reports:

- `issue`: the run ends succeeded, the task `done` with `analysis needs-owner <issue url>` (`#<n>` without a
  URL), and the pane is closed. A pane that cannot be closed is logged with `close it by hand`.
- `nothing`: the same, with `idle: <text>`.
- `blocked`: the policy of its reason (see Blocked reasons below).
- `done_pr`: the task moves to `gating` with `gating #<n>` and the PR's gate is read (`gate.Watcher`). Its
  `gate_retry`, `gate_wait`, `gate_settle` and `gate_poll` timers read it again. A green PR records a
  `gate_verdict` of `ready #<n>: GREEN <title>; <note>`, where the note says whether it changes more than docs
  (`gate.DocsOnly`, unreadable files count as code). The task stays gating for the owner's go, which merges it
  (see Merge). A red PR goes to the owner as blocked; an unreadable gate as `ERROR #<n>: <cause>`.
- Any other kind (`done`, `pushed`) goes to the owner as blocked: an analysis ends with one of the four above.

### Planned and stuck waits (BR-9, BR-10)

Each wait kind (`model.WaitKind`) has one class in `model.waitKindClass`: `planned` (active PR with a driver, slots busy,
fix lane, open predecessor) or `stuck` (parked ceiling, paused project, hold, owner question, duplicate, an active PR
nothing drives, a predecessor that is canceled, failed, parked or itself stuck). The board sets `wait_kind` and
`wait_on` on each blocked task; a table test fails on a kind without a class.

### Blocked reasons (BR-1 to BR-8)

`fanind` applies the policy of the reported class, in Go (`sched.blocked`); the worker only names it:

- Predecessor not on main (BR-8): a blocked result whose text holds `predecessor not on main`, while the task's text
  or the report names a still open task of the project (`model.NamedPredecessors`), asks no question: the run ends
  canceled and the task is queued again with an `after` edge on it (`task_resumed`: `parked after <id>: <text>`).
- `needs_decision`, `needs_secret` (and a stored result without a reason): the task moves to `needs_owner` with
  `blocked <agent>: <text>` and the owner gets the stuck question, or a note without an owner channel
  (`Deps.Notify`; `notified` or `notify_failed` is recorded). The pane stays open. These are the only classes
  that ask the owner to decide.
- `env_broken`: the task is paused with `paused <agent>: env_broken: <text>`, the run ends canceled and its pane
  is closed. Like every stopped task it gets the OA-13 stuck question (resume, cancel), no decision question.
- `env_broken` in a daemon restart (BR-7): when fanind recorded a `drain_started` at or after the run's start, the
  first such block of a task is not paused: the run ends canceled and the task is queued again with a
  `task_resumed` event (`resumed: env_broken during a daemon restart: ...`). The second pauses as above.
- `verify_red_outside_diff` naming a path git does not track in the run's worktree (`TrackedFiles.Tracked`,
  `git ls-files`; a file fanin or the machine put there, VF-57): no suspect test and no fix task. The path is named as
  fanin's own file in the log and the nudge; a PR task is nudged once (`nudge-verify-red`), a repeat pauses it with
  `paused <agent>: red path is untracked, fanin's own file, not a project test: <path>: <text>`.
- Own red (BR-18; `internal/sched/own_red.go`): a `verify_red_outside_diff` report, or a `needs_decision` report that
  names a `test`, is first checked for a red the task's own PR caused. All four must hold: the task is a PR task with
  a PR and the report has no `widen_paths`; a check of the PR head is `failure`; every such check that exists on the
  merge base (`git merge-base HEAD origin/<base>` in the run's worktree) is `success` there, and at least one exists
  there (checks are matched by workflow and name; a required status nobody posted is not a job); the test's file (the
  path before the first `:`) is inside `allowed_paths` (a task without them holds every file). The reads run off the
  loop. It fails closed: an unreadable PR, worktree, merge base or check list, a pending check on either commit, or a
  forge that cannot read the checks of a commit leaves the report to the rules below; a read error is logged.
  An own red records no suspect test, queues no fix task and asks nothing: the run goes back to `working` with its
  stall and timeout timers and gets `nudge-own-red` (fix it in this task, then `done_pr`), beside a `worker_nudged`
  event `own red in scope: <checks>; head <sha>, merge base <sha>`; both carry the nudge kind `verify_red`. After
  `OwnRedNudges` (1) such nudge the next own red moves the task to `needs_owner` with stop cause `own_red` and the
  `resume` attribute, which the autopilot class `own_red` can answer.
- `verify_red_outside_diff`: the test's key (`model.SuspectKey`, the path without `:<line>`) is recorded in
  `suspect_tests` (event `suspect_test`). When it is the `SuspectRepeats` (2) naming since the test's last fix
  task and no fix task of it is live, one fix task is queued: shape PR, priority high, title
  `fix(test): red outside the diff: <key>`, the prompt names the reporting tasks, carries the timing rule (`SuspectFixGuide`, QL-40) and says a go test timeout's hung test is the one under `running tests:`, not the goroutines parked in `t.Parallel()`. A PR task with fewer than
  Exception (BR-11): when another open task of the project (queued, running, gating or paused) names the key in
  its title or text, no fix task is queued. The reporting task waits on the key (`suspect_wait`) and a
  `suspect_test` event with the detail `no fix task queued: open task <id> already names <key>` is recorded; that
  task is the key's `fix_task`, so the waiter resumes when it merges (BR-6). A done or canceled task does not count.
  `VerifyRedNudges` (1) `nudge-verify-red` goes back to `working` with its stall and timeout timers and gets
  `nudge-verify-red` (finish, open the PR, the forge CI decides). The next such report of the task, or one from
  an analysis task, waits for the test's open fix task (below); without one it pauses the task with `paused <agent>: verify red outside the diff: <key>: <text>` and records
  that it waits on the key (`suspect_waits`, event `suspect_wait`, BR-6).
  When a task merges that is the `fix_task` of a key, each task still waiting on the key and still `paused` is
  queued again (`task_resumed` with `resumed: fix task <id> merged, <key> was red outside the diff`) and every wait
  on the key is dropped, so a second merge resumes nothing. A waiter the owner moved on is only forgotten. fanind
  does not read main's checks: the new run's own verify decides, and a still red key pauses it again (BR-5).
- Fix wait (BR-15, BR-16; `internal/sched/fix_wait.go`): when a `verify_red_outside_diff` would pause the task and the
  key's newest unfinished `fix_task` (`liveSuspectFix`, read in the transaction that records the report) exists,
  `parkBehindFix` queues the task again through `parkAfter`, as the reserved number wait does (CH-71): the fix task joins its
  `after` list, the run ends and one `task_resumed` with `FixWaitDetail` (`fix wait: `) names the key and the fix task.
  Nobody is asked; the `after` wait drives the rest, and `fanin why` names the fix task. `parkBehindFix` refuses, and the
  pause with its question stands, when (the earlier waits are read from the task's `task_resumed` events alone, with
  `Store.TaskEventsOfType`; an open task's events are never pruned):
  - a `task_resumed` of the task already holds a fix wait for that fix task;
  - an earlier fix wait has the same key and one of its fix tasks merged: that fix did not clear the red, so the owner
    decides even when a newer fix task is open;
  - the fix task is the task itself or waits on it (`waitersOf`): through `after` and `superseded_by`, as a duplicate,
    queued behind a ci hold the task lifts, or paused on a suspect test the task fixes.

  The waiting task keeps its open PR, which would hold a fix task outside the fix lane back at `max_active_prs` or in a
  serial project. So `joinFixLane` puts the awaited tasks and every unfinished task they wait after in the fix lane, in the
  transaction that writes the wait (BR-17); a duplicate stays behind its lane task.

  The key in the detail is cut to 120 characters, so the capped event detail keeps the fix task IDs it is read back from.

### Parked on a ci hold (SCENARIOS GH-49, GH-50)

`redPR` asks `parkOnHold` before any nudge. When the RED has cause `ci` alone, the project has an active ci hold whose
fix task is another task, and every failed check is one the hold's reason names (`fix red CI on <base>: <checks>`),
the PR is red only on the base. When the hold's fix task has suspect tests and the PR's failed-step digest names a
test outside them, the red is the PR's own and the normal fix round runs; an unreadable log names no test. Otherwise
`holdPark` records, per check, a suspect test `check:<name>` fixed by the hold's fix task and a suspect wait, and
pauses the task with `parked on ci hold <id> until fix <task> merges or the base is green: red only on <checks>`.
Its timers disarm; the run stays `reported` and the worker stays open, so the park spends no budget.
No stuck question is asked about such a task (GH-72): the hold names its lift. Nor is the parked (stuck fix lane)
question asked about such a fix-lane task while the hold's fix task is queued, running or gating (GH-82); without a
live fix task it is asked as before. `fanin hold fix <id> <task>` moves the
waits to the new fix task and rewrites the parked message to name it (GH-73).

When the hold is lifted (`hold_lifted`, by the fix merge or a green base) or its fix task merges, `resumeFixWaiters`
drops every wait on the fix's keys and moves each still paused waiter on once: a waiter whose latest run reported
`done_pr` and whose worker is still watched goes back to `running` with `gate_retried` on that run, so `finishPR`
reads the head, tidies it (a catch-up of the base) and gates it again; any other is queued with `task_resumed`
(`the ci hold is gone and its worker too: queued again`) and continues on a new run.

Without `Deps.Gates` the verdict is `ready #<n>: gate unread, no forge reader; check the PR before the go`.

The verdict lines in this spec are `GateVerdict.Line()`: the event detail is the structured record of
[gate](gate.md#verdict-record-scenarios-ui-11) (UI-11), with the gate's forge kind, repo, head and reviewer.

## Plan tasks (PL-2 to PL-4)

A plan task (`fanin task add --plan`) runs no worker. `begin` runs `Deps.Planner` in the background on the task's
slot. A valid plan is stored and asked as an owner question of kind `plan`, and the task waits in `needs_owner`. Once
answered it is queued again: `approve` queues the revision's tasks and ends it done, `drop` ends it done, and any
other text runs the planner for the next revision. A bad plan (a scope path missing on the base branch is sent back to the planner once, PL-8), a refused plan task, or a nil `Deps.Planner` or
`Deps.Owner` ends it failed with `plan failed: …` and a note. A plan run that ends in error once a stop is seen is no plan failure: the drain waits for the run within `drain_timeout`, and the task stays queued with a `plan_requeued` event, so the next start runs the same revision again (PL-6); a refused event write fails the task as above. Details in the [plan spec](plan.md).

## Opencode delivery (OC-1, OC-2, OC-6, OC-18, OC-19, CF-4)

An opencode worker commits in the sandbox and reports `committed` with its `oc/<slug>` branch; it opens no PR.
On `committed`:

- from any worker kind but opencode: the report service already refused it (OC-18), so this is the backstop. A
  worker that opens its own PR is first nudged like `pushed` (`nudge-pushed`, OC-22: an interim committed while it
  waits on background work), the run stays open; the next one: the
  owner gets `ERROR <branch>: COMMITTED from a <kind> worker …` (OC-2). A `done_pr` the same live run reports
  afterwards, while the task's last move to the owner was an ERROR, moves the `needs_owner` task back to `running`, closes its stuck question and gates the PR (OC-19);
- without `Deps.OCDeliver`, or without the project's reviewer (`Deps.Reviewer` for `review_kind: claude`,
  `Deps.OCReview` for `review_kind: opencode`): the owner gets an `ERROR`, the branch is left for a hand push;
- else, in the background, `OCDelivery.Deliver`, then under `review_kind: opencode` `OCReviewer.Review`. Either
  error goes to the owner as `ERROR <branch>: <cause>` and the gate never runs (OC-6). On success the run's result
  becomes `done_pr` with the PR, and the PR path above takes it, head check first. Under `review_kind: claude` the
  head then has no `fanin/review`, so the Review run below reviews it once CI is green, with its retries and its
  cap (OC-11); `oc_merge` applies to the verdict after it. A task that moved on meanwhile is left alone. A stop
  during the delivery or review asks no owner; the task stays running with its `committed` result.

fanind wires `OCPush` on the project's forge as `Deps.OCDeliver` and `review.Opencode` as `Deps.OCReview`
(OC-12).

`OCPush` is the real delivery, all git through `runtime.Runner` in the project's checkout:

1. Refuse a branch that does not match `oc/[A-Za-z0-9._-]+` (`ErrOCBranch`) and a project whose forge is not
   GitHub (`ErrOCForge`).
2. `git remote get-url aiagent`; a missing sandbox remote is `ErrOCRemote` with the `git remote add` fix.
3. `git fetch -q aiagent +refs/heads/<b>:refs/remotes/aiagent/<b>`; a failure is `ErrOCFetch`.
4. `git push -q origin refs/remotes/aiagent/<b>:refs/heads/<b>`: fast-forward only. A refused push, a rewritten
   branch included, is `ErrOCPush` (`it is never forced`, CF-4).
5. Reuse the open PR whose head is the branch; else open one with the branch tip's subject as title and
   `OCPRBody`, which names the reviewer of the project's `review_kind` (the Claude review with its skill and
   model, or opencode in the sandbox).

## Learn trigger (LR-1 to LR-6)

After a red `gate_verdict` is recorded, the scheduler evaluates the learn trigger of the project and the verdict's red
cause and may queue one learn task, or queue a backlog one whose `learn.allowed_paths` are now set; the merge of a
learn PR records its head and time on the learn row in the `merged` transaction. A store error there is logged and
queues nothing. Spec: [learn](learn.md).

## Open

- opencode workers report no usage, so only `fix_rounds_per_run` limits their runs.
