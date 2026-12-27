## Blocked reasons

A blocked result names one reason class; `fanind` applies its policy ([sched](../spec/sched-tasks.md#blocked-reasons-br-1-to-br-8)).

**BR-1**
- Given: a `blocked` report through `fanin_report`, `fanin report`, the report route or `result.json`.
- Then: it needs `reason`, one of `verify_red_outside_diff`, `needs_secret`, `needs_decision`, `env_broken`; an
  unknown or missing reason is refused (400, a tool error, a CLI error). `test` is required for
  `verify_red_outside_diff`, optional for `needs_decision` (BR-18) and refused on any other reason; `reason` and `test`
  are refused on other kinds.
- Source: owner addition 2026-11-30. Test: `internal/model/result_test.go`, `cmd/fanin/cmd_report_test.go`,
  `internal/api/report_routes_test.go`. Mark: CHANGES (new).

**BR-2**
- Given: a PR task reports `verify_red_outside_diff` with a test.
- Then: the test is recorded in `suspect_tests` and the worker gets `nudge-verify-red` once: it opens the PR and
  the forge CI decides; no owner question. The second naming of the same test (any task) since its last fix
  task queues one high-priority fix task that names the reporting tasks; further namings queue none while it is
  live.
- Addendum (2026-12-04): the fix task is an owner task: it spawns with its own fix text and never goes through
  the TODO.md picker (PK-6). `store.CreateTask` refuses a fix-lane task without `OwnerTask` (fail closed).
- Source: owner addition 2026-11-30, addendum owner 2026-12-04 (fix-admission design). Test:
  `internal/sched/blocked_test.go`, `internal/store/suspect_test.go`.
  Mark: CHANGES (new).

**BR-3**
- Given: a task reports `needs_decision` or `needs_secret`.
- Then: the task moves to `needs_owner` with `blocked <agent>: <text>` and the owner gets the question; no nudge.
- Source: owner addition 2026-11-30. Test: `internal/sched/blocked_test.go`. Mark: CHANGES (new).

**BR-4**
- Given: a task reports `env_broken`.
- Then: the task is paused (`paused <agent>: env_broken: <text>`), its run ends canceled and the slot is free. It
  gets only the OA-13 stuck question (resume, cancel).
- Source: owner addition 2026-11-30. Test: `internal/sched/blocked_test.go`. Mark: CHANGES (new).

**BR-5**
- Given: a task that already got `nudge-verify-red` reports `verify_red_outside_diff` again and no open fix task
  covers the test (BR-15), or BR-15 and BR-16 rule the wait out.
- Then: the task is paused with the test in the detail, no second nudge is sent and only the OA-13 stuck question is
  open.
- Source: owner addition 2026-11-30. Test: `internal/sched/blocked_test.go`. Mark: CHANGES (new).

**BR-7**
- Given: a task reports `env_broken` and fanind recorded a `drain_started` (a restart) at or after the run's start,
  and the task was not resumed this way before.
- Then: the run ends canceled and the task is queued again (`task_resumed`:
  `resumed: env_broken during a daemon restart: <agent>: <text>`), logged as a warning; no pause, no owner
  question. A second such block of the task, or one with no restart in the run, pauses it as BR-4 says.
- Source: owner addition 2026-12-07 (fanin-695). Test: `internal/sched/blocked_test.go`. Mark: CHANGES (new).

**BR-6**
- Given: tasks paused on the same test red outside their diff (BR-5), and the fix task queued for that test.
- Then: the pause records a `suspect_wait` event per task. When the fix task merges, each of them that is still
  paused is queued again once (`task_resumed`: `resumed: fix task <id> merged, <test> was red outside the diff`);
  a merge seen again, or a task the owner already resumed, resumes nothing.
- Source: owner addition 2026-12-02. Test: `internal/sched/blocked_test.go`, `internal/store/suspect_test.go`.
  Mark: CHANGES (new).

**BR-11**
- Given: a task names a test red outside its diff (the second naming, BR-2) and another open task (queued, running,
  gating or paused) of the project names the test path in its title or text.
- Then: fanind queues no fix task. The reporting task waits on the open task as in BR-6 (`suspect_wait`) and a
  `suspect_test` event says `no fix task queued: open task <id> already names <test>`. A done or canceled task
  naming the test does not suppress the fix task.
- Source: owner task fanin-778 (2026-12-08). Test: `internal/sched/blocked_test.go`. Mark: CHANGES (new).

**BR-8**
- Given: a task reports `blocked` with `predecessor not on main` in its text, and its text (or the report) names a task
  of the project that is still open and not yet in its `after`.
- Then: the run ends canceled and the task is queued again with an `after` edge on that task (`task_resumed`:
  `parked after <id>: <text>`); no owner question, so cancel is never recommended. With no open predecessor named
  (it is done, or none is named) the report asks the owner as BR-3 says.
- Source: owner task fanin-721 (2026-12-07). Test: `internal/sched/blocked_test.go`. Mark: CHANGES (new).

**BR-9**
- Given: a queued task waits for a reason (`model.WaitKind`: PR limit, parked ceiling, paused project, hold, busy slots,
  predecessor, owner question, fix lane, duplicate).
- Then: the reason has exactly one wait class: `planned` (PR limit with a driver, open after-task, fix lane, slot) or
  `stuck` (no driver, predecessor failed or canceled, open owner question, hold, pause, parked ceiling, duplicate).
  A reason without a mapping fails the table test over every reason.
- Source: arch review E09, owner task fanin-491. Test: `internal/model/wait_class_test.go`. Mark: CHANGES (new).

**BR-10**
- Given: the board lists a blocked task.
- Then: it carries `wait_kind` (`planned` or `stuck`) and `wait_on`, the PR or task it waits behind (`PR #7 of a1`,
  `a6`, `failed a13`); a task that is not blocked carries neither. `fanin overview` prints the blocked tasks in a
  `waiting as planned (n)` and a `stuck (n)` group.
- Source: arch review E09, owner task fanin-491. Test: `internal/api/board_wait_test.go`,
  `cmd/fanin/cmd_overview_test.go`. Mark: CHANGES (new).

**BR-12**
- Given: the owner asks why a task does not move (`fanin why <task>`, `GET /api/v1/tasks/{id}/why`, `fanin_why`).
- Then: `api.WhyOf` names the first reason that applies, in this order, each a constant code: `terminal` (done or
  canceled); `owner_question` (an open question, named); `owner_action` (paused, needs_owner, failed or backlog with
  no open question; the sentence of a backlog task in a planned milestone also names the milestone's start); `hold`
  (named, with kind and reason: a ci or stop hold holds a queued task, any hold a gating one); `project_paused`
  (queued); `after_tasks` (the open after-tasks, resolved through `superseded_by`, or a duplicate); `pr_limit`
  (behind PR #n of task Y, or the parked ceiling); `no_slot` (busy slots or the fix lane);
  `worker_running` (a starting, working or stalled run); `lease` (kind and since); `gate` (waiting for CI, review,
  the owner's go or a re-gate, on the head); `timer` (the next fire time, or no host takes the task, LD-17); `ready` (queued, nothing holds it: the next
  tick starts it); `no_driver`. A queued task's wait comes from `model.WaitingOf` (BR-9); every wait kind maps to a
  code. A verify of the reported run in flight answers `lease` (WD-35), a next step that waits for the deploy
  answers `hold` (WD-34); the sentence names which. The answer is one sentence with the time the reason holds since.
- Source: arch review E26, owner task fanin-483. Test: `internal/api/why_test.go`,
  `internal/api/why_route_test.go`. Mark: CHANGES (new).

**BR-13**
- Given: `fanin why` finds no reason for a task that is not terminal.
- Then: it answers `no_driver` ("no driver ... this is a bug") and logs an error with `task_id`, `project` and the
  state; it never guesses another reason.
- Source: arch review E26, owner task fanin-483. Test: `internal/api/why_route_test.go`. Mark: CHANGES (new).

**BR-14**
- Given: a task reports `env_broken` and an earlier pause of the task named the same cause (compared without case and
  spacing differences).
- Then: the task is paused with `paused <agent>: env_broken again on the same cause, a plain resume repeats it; fix
  the worker environment first (...), then resume: <text>`, so the OA-13 stuck question explains the loop instead of
  offering a bare resume. A different cause pauses as BR-4 says.
- Source: owner task fanin-814. Test: `internal/sched/blocked_test.go`. Mark: CHANGES (new).

**BR-15**
- Given: a task reports `verify_red_outside_diff` with no nudge left (BR-5; an analysis task has none) and the test
  has an open fix task: the one this report queues, the open task that names the test (BR-11), or the newest unfinished
  `fix_task` recorded for the test.
- Then: the run ends canceled and the task is queued again with an `after` wait on the fix task, with one
  `task_resumed`: `fix wait: <test> is red outside the diff; waits for fix task <id> to merge, then merge
  origin/<base>, run verify and push`. No owner question opens. Once the fix task is done the task starts a new run whose
  handover carries that text. A fix task that ends canceled or failed is handled as any `after` wait on such a task.
- The task waits at most once for one fix task, read from its `task_resumed` events. The same test red again after a fix
  the task waited for merged asks the owner as BR-5 says, also when a new fix task is open.
- A store error while parking is returned; the task keeps its state and no wait is written.
- Source: owner task fanin-1235. Test: `internal/sched/fix_wait_test.go`. Mark: CHANGES (new).

**BR-16**
- Given: the open fix task of BR-15 or GH-101 is the reporting task itself or waits on it, directly or through a chain:
  an `after` wait (through `superseded_by`), a duplicate, a ci hold the task lifts that keeps the fix task queued, or a
  pause on a suspect test the task fixes.
- Then: the task is not parked; it stops with the question of BR-5 or GH-33.
- Source: owner task fanin-1235. Test: `internal/sched/fix_wait_test.go`. Mark: CHANGES (new).

**BR-17**
- Given: a task about to wait on a fix task (BR-15, GH-101) that is outside the fix lane and has not started, while the
  waiting task's open PR fills `max_active_prs` or holds a serial project.
- Then: the fix task and every unfinished task it waits after join the fix lane, predecessors first, in the transaction
  that writes the wait. They start whatever the PR limits say, and the merge of the fix resumes the waiting task. A
  duplicate stays behind the lane task it duplicates. A failed lane write writes no wait either.
- Source: owner task fanin-1235. Test: `internal/sched/fix_wait_test.go`. Mark: CHANGES (new).

**BR-18**
- Given: a PR task with a PR reports `verify_red_outside_diff`, or `needs_decision` with a `test`, without
  `widen_paths`; a check is `failure` on the PR head; every such check that exists on the merge base of the run's
  worktree and `origin/<base>` is `success` there, at least one exists there; the test's file is inside
  `allowed_paths`.
- Then: the run goes back to `working` with one `nudge-own-red` naming the file; no suspect test, no fix task, no
  question. The next such report of the task asks the owner with stop cause `own_red` and the `resume` attribute, with
  no second nudge.
- Otherwise the report is handled as BR-2 to BR-5 and BR-3 say: a check red or pending on the merge base, a pending
  check on the head, a file outside `allowed_paths`, no PR, or an unreadable PR, merge base or check list (logged). A
  required status nobody posted is not pending.
- Source: owner task fanin-1304. Test: `internal/sched/own_red_test.go`, `cmd/fanind/merge_base_integration_test.go`,
  `cmd/fanind/forge_base_checks_test.go`, `internal/prompt/own_red_test.go`. Mark: CHANGES (new).

**BR-19**
- Given: a test red outside the diff whose last fix task is archived (only in `task_tombstones`), reported live or
  taken again at the start.
- Then: the archived fix task counts as finished: the report is handled as after any finished one (BR-2). A fix task in
  neither table counts the same and is logged once as a warning. An archived predecessor of a fix task, an archived
  waiter and an archived fix task the task once waited for count as ended too. Any other store error stays an error.
- Source: owner task fanin-1801. Test: `internal/sched/suspect_archived_test.go`. Mark: CHANGES (new).

**BR-20**
- Given: fanind starts and one task cannot be resumed because the store does not find a row it needs.
- Then: only that task stops: it is paused with `not resumed after the restart: <error>` and the owner is asked; a
  merged one goes to `needs_owner`. The other tasks and projects start. A store that cannot be read still stops the
  scheduler.
- Source: owner task fanin-1801. Test: `internal/sched/suspect_archived_test.go`. Mark: CHANGES (new).

**BR-21**
- Given: a `serial_parallel` project, a holder whose next step is the owner's by `model.AwaitsOwner` (CH-110), and a
  queued task refused behind it (the reservation of CH-112).
- Then: the queued task has the wait class `stuck`, never `planned`, in the queue view, `fanin status`, `fanin why`
  and on the board, and `fanin overview` prints it under `stuck` with the holder's PR. The board lists a gating holder
  under `ready` (a current verdict ready for the go) or `waiting` exactly when the rule names it, once: a red
  `guarded_path` verdict with `give the go for head <head>: the PR changes a guarded path`, a green verdict that is
  not ready with an open go question for its head with `answer question <id>`, and a ready PR whose go ended or was
  dropped by a resume under `ready` again; `fanin overview` prints `give the go for head <head>` on a ready line.
  Pending CI, a red verdict a fix clears, a green verdict that merges by itself (also behind a hold), a go question
  for another head and a given or carried go that stands are on neither list, and a task behind such a holder stays
  `planned`. A PR ready for the go behind a hold stays `ready`; a ready verdict newer than its newest go, given or
  carried, is ready again when that go names no head (UI-7), and a carried go for the head after a given go without
  one stands.
- Failure paths: an unreadable event or question read of a gating task fails the board and the snapshot with an error
  that names the task; a verdict that does not parse lists the task under `waiting` as unparsed (UI-11), never on no
  list.
- Source: owner task fanin-1775. Test: `internal/model/wait_class_test.go`, `internal/api/board_owner_wait_test.go`,
  `cmd/fanin/cmd_overview_test.go`. Mark: CHANGES (new).
