## Chain

These scenarios cover `chain.sh`, which runs a file of tasks in order.

**CH-1**
- One task per line (`model|task`), run as `loop.sh --task` in order with the line's model.
- `#` and blank lines are skipped but still counted.
- The file is re-read before every task.
- Source: `chain.sh`. Test: `cmd/fanin/cmd_task_test.go`, `internal/intake/intake_test.go`. Mark: CHANGES.
  A chain becomes queued tasks with `after:` dependencies in the store; edits to the file are re-imported.

**CH-2**
- Given: a non-done task.
- Then: the chain stops and prints a resume command (`--start n --resume-first`). Nothing after it runs.
- Source: `chain.sh`. Test: `internal/store/status_test.go`. Mark: CHANGES.
  Dependent tasks stay queued; the rest of the queue runs.

**CH-3**
- The `.chain.stop` file ends the chain before the next task and is consumed.
- Usage errors and a missing file die before any loop runs.
- Source: `chain.sh`. Test: `cmd/fanin/cmd_owner_test.go`, `internal/api/owner_routes_test.go`, `internal/owner/commands_test.go`, `internal/store/pause_test.go`. Mark: CHANGES (`fanin pause`).

**CH-4**
- `--lane b`: every loop call carries the lane, and the log lines are tagged.
- Source: `chain.sh`. Test: —. Mark: CHANGES (C-SLOTS).

**CH-5**
- The hc-chain templates (`docs/dev/lanes-hc-chain/`) add:
  - Cross-lane `dep`s.
  - Parking of blocked tasks.
  - One fresh opus finisher for a paused PR.
  - CI-red-outside-diff, which sets a CI hold and sends one Signal note.
  - `lane.sh` waits on holds and stop files and restarts on a changed tasks file.
  - A lint of the tasks file.
- Source: `docs/dev/lanes-hc-chain/`. Test: —.
  Mark: CHANGES.
  These are the reference for fanin's dependency, park and retry rules (`max_runs_per_task`), and its
  CI-hold-on-foreign-red rule.

**CH-6**
- Given: a task has a priority, `high`, `normal` (the default) or `low` (CH-42): `fanin task add --priority high`, the
  `priority` field of `POST /api/v1/tasks`. The tasks a plan queues take the plan task's priority.
- Then: the scheduler starts the ready tasks of a project high first, then owner tasks, then the oldest. A task
  with `--after` stays queued until its waits are done, whatever its priority. An unknown priority is refused
  and queues nothing. `task list`, the overview, the board and the snapshot show the priority.
- Source: owner addition 2026-11-30. Test: `internal/sched/priority_test.go`, `internal/intake/intake_test.go`,
  `internal/store/priority_test.go`, `cmd/fanin/cmd_task_test.go`. Mark: CHANGES.

**CH-7**
- Given: a ready task that continues an open PR (`pr` set, SP-17), and older ready tasks without one.
- Then: the scheduler starts the open-PR task first, so the PR merges before new work lands on the base branch
  and conflicts with it. Holds still block it (a ci hold lets only its fix task through) and a `high` task still
  starts before it. A task added with `pr` and no priority is `high`; an explicit `--priority normal` stays normal.
- Source: owner addition 2026-12-01 (two takeover PRs waited 19 hours behind new tasks and ended in merge
  conflicts). Test: `internal/sched/priority_test.go`, `internal/intake/intake_test.go`. Mark: CHANGES.

**CH-8**
- Given: a project with `max_active_prs` (default 1) and `max_parked_prs` (default 2), and tasks that hold an open
  fanin PR that is not merged. The class of each PR is derived from its task, nothing is stored:
  - active: the task is running, gating (merge not stopped by a hold) or queued for its own resume;
  - parked: paused, `needs_owner`, failed, or gating with its merge stopped by a hold;
  - free: done, canceled or in `post_merge`.
- Then: the scheduler starts an ordinary task only while the project has fewer than `max_active_prs` active PRs and
  fewer than `max_parked_prs` parked ones. Let through are the task itself (its resume, a fix nudge, a conflict
  run), a task that continues a PR (same `pr` or `branch`), a plan task and the fix lane. A `high` task passes the
  parked ceiling (not the active limit), so a priority fix is never stopped by parked PRs; the board and overview
  reason of a task refused at the ceiling names each parked PR that holds it. A task added with
  `--after` has no exemption: it counts like any other once its predecessors are done.
  - The fix lane is the fix task of a ci hold, the suspect fix that `queueSuspectFix` creates and a task added with
    `task add --fix-for <task|pr|hold>`. It passes both limits and `max_parallel` through the one extra slot, and
    the project runs at most `fix_lane_slots` fix-lane tasks at a time (CH-19). A `--fix-for` task pauses its target: when the fix merges
    the target is queued again exactly once (BR-6).
  - Each parked PR has a reason and an unpark trigger: a red outside the diff until its fix merges, a hold until it
    is lifted, anything else (conflict after the nudges, budget, environment, decision) until the owner acts.
  - Only a PR whose unpark trigger is the owner counts toward `max_parked_prs`; one waiting on a hold or a fix is
    named in the reason but never raises the ceiling (CH-38).
  - At `max_parked_prs` with a ready task refused for it, no ordinary task starts and the refused task waits with
    the ceiling as its reason. The owner gets one question only while a parked PR waits for the owner (not a hold
    or a red outside the diff) and has no open question of its own; it names those PRs and closes once none is left
    or a PR is unparked. A
    fix-lane task that parks (paused, `needs_owner` or failed) opens a question that names the chain it blocks;
    the task is read again before the ask, so a task resumed meanwhile (gating, queued) gets none, and a pause
    already asked about is not asked twice.
  - The answer acts: any option but `Keep waiting` queues a parked fix-lane task for a fresh run (like
    `fanin resume`); `Keep waiting` leaves it as it is, and the same question is not asked again until the task
    changes.
  - The board, the snapshot and the overview list a waiting task under Next with `waits (active PR #<n> of
    <task>)`; `fanin status` counts it as `waits <n> (active PR #<n> of <task>)` instead of `ready`.
  - An unreadable task, run, hold or suspect row spawns nothing.
- Source: owner decision 2026-12-02 (stage 1 of the no-deadlock design, replaces the one-open-PR cap of 2026-12-01,
  ADR-0004). Test: `internal/owner/parked_test.go`, `internal/sched/pileup_test.go`, `internal/model/pileup_test.go`,
  `internal/api/board_pileup_test.go`, `cmd/fanin/cmd_status_test.go`, `internal/intake/intake_test.go`. Mark: CHANGES.

**CH-9**
- Given: a project with `max_parallel: 1` and `max_active_prs: 2`, a task in `gating` and a queued ordinary task.
- Then: the gating task takes no slot (nor does one in `post_merge` or with a merge in flight; it keeps its slot
  number), so the queued task starts on the next number. A running task still holds its slot.
- Source: owner decision 2026-12-03 (gating held the single slot longer than the implementation: fanin 56.5 h
  against 35.3 h). Test: `internal/sched/slots_gating_test.go`. Mark: CHANGES (C-SLOTS, ADR-0004).

**CH-10**
- Given: a gating task with a red verdict that needs a fix nudge, and no free slot.
- Then: the task stays in `gating` and its gate is read again; no queued new task takes the slot that frees first, the
  returning task does, and it goes `running`. A fix-lane task returns through the extra slot. The wait appends one
  `slot_wait_started` event with the reason `ready task skipped: no slot` and logs `ready task skipped` once
  (`reason_class` `self`, event `a slot frees`) for WD-13/WD-14, not once per re-poll (SF-29).
- Source: owner decision 2026-12-03. Test: `internal/sched/admission_test.go`, `internal/sched/slots_gating_test.go`. Mark: CHANGES (ADR-0004).

**CH-11**
- Given: gating tasks and running tasks of a project, then a fanind restart.
- Then: the slot count after the restart is the one before it, and the PR lane still blocks at `max_active_prs`
  while gating PRs are open.
- Source: owner decision 2026-12-03. Test: `internal/sched/slots_gating_test.go`. Mark: CHANGES (ADR-0004).

**CH-12**
- Given: a project whose `max_active_prs` is not greater than `max_parallel`.
- Then: `fanin config validate` prints `warning: project <name>: max_active_prs (<n>) is not greater than
  max_parallel (<m>); a gating task still holds a PR place, so the queue gains nothing while CI and review run; raise max_active_prs` and
  still exits 0; the snapshot's `project_info` and the board show `slots_used` and the PR lane use
  (`active_prs`, `parked_prs`) apart.
- Source: owner decision 2026-12-03. Test: `internal/config/warnings_test.go`, `cmd/fanin/cmd_config_test.go`,
  `internal/api/snapshot_slots_test.go`. Mark: CHANGES (ADR-0004).

**CH-13**
- Given: a project with a backlog task and a queued task.
- Then: the scheduler dispatches only the queued task; the backlog task is never picked, however long it waits.
  Only a project with `backlog_pull: fixes` moves a parked fix to `queued` by itself (CH-120).
- Source: owner decision 2026-12-05 (#254). Test: `internal/sched/backlog_test.go`. Mark: CHANGES.

**CH-14**
- Given: a backlog task.
- When: the owner runs `fanin task promote <id>` (`POST /api/v1/tasks/{id}/promote`).
- Then: the task is queued and the next tick can pick it; promoting a task that is not in the backlog is 409.
- Source: owner decision 2026-12-05 (#254). Test: `internal/sched/backlog_test.go`, `internal/owner/backlog_test.go`,
  `cmd/fanin/backlog_test.go`. Mark: CHANGES.

**CH-15**
- Given: a backlog task.
- When: the owner runs `fanin task drop <id>` (`POST /api/v1/tasks/{id}/drop`), or `fanin task add --backlog` files one.
- Then: drop cancels the task; `--backlog` with a branch, a PR or fix-for is a usage error; a backlog task cannot be expedited.
- Source: owner decision 2026-12-05 (#254). Test: `internal/owner/backlog_test.go`, `cmd/fanin/backlog_test.go`.
  Mark: CHANGES.

**CH-16**
- Given: backlog tasks in a project.
- Then: the snapshot lists them with state and stage `backlog` and no attention or waiting reason; `board.backlog`
  holds them per project; `fanin status` and `fanin overview` show them apart; the pipeline and phone views fold
  them into one row per project, never in Now or the owner counter.
- Source: owner decision 2026-12-05 (#254). Test: `internal/api/backlog_test.go`, `cmd/fanin/backlog_test.go`,
  `scripts/render/pipeline.test.js`. Mark: CHANGES.

**CH-17**
- Given: a queued task waits on a task that is superseded, possibly over several hops (`old -> mid -> new`).
- Then: `store.Ready`, the stuck check and the board resolve the wait to the chain end, at most 16 hops: the
  dependent is ready once the end is done, waits while it is open, and gets exactly one stuck question when the end
  is failed or canceled with no successor. A cycle or a longer chain is an error, never a guess: Ready fails, while
  the board, the snapshot, the task list and the task detail still answer 200 and show only that task's raw waits
  marked with `after_error`, logged (`fanin task list` prints `after unresolved: <error>`).
- Source: owner decision 2026-12-05 (fanin-453; the marker by owner correction the same day). Test:
  `internal/store/supersede_test.go`, `internal/owner/supersede_test.go`, `internal/sched/supersede_test.go`,
  `internal/api/supersede_route_test.go`. Mark: CHANGES.

**CH-18**
- Given: a chain file line ending in `|replaces=<id>`.
- Then: the queued task supersedes `<id>` as in OA-49; an empty `replaces=` is refused naming the file and line.
- Source: owner decision 2026-12-05 (fanin-453). Test: `internal/intake/replaces_test.go`. Mark: CHANGES.

**CH-19**
- Given: a project with `fix_lane_slots` (integer >= 1, default 2) and fix-lane tasks.
- Then: at most `fix_lane_slots` lane tasks run at once, past `max_parallel`; a further one stays queued and starts
  when one finishes. With `fix_lane_slots: 1` the lane holds one task at a time. The lane still passes
  `max_active_prs` and `max_parked_prs`.
- Source: owner decision 2026-12-05 (fix lane waits of 165-362 min). Test: `internal/sched/lane_slots_test.go`,
  `internal/sched/pileup_test.go`. Mark: CHANGES.

**CH-20**
- Given: a running fix-lane task and a queued one with every lane slot taken.
- When: a lane task parks (paused, `needs_owner` or failed).
- Then: it frees its slot and the queued lane task starts.
- Source: owner decision 2026-12-05. Test: `internal/sched/lane_slots_test.go`. Mark: CHANGES.

**CH-21**
- Given: every lane slot taken.
- When: the owner expedites a queued or paused task (OA-32).
- Then: the expedite is accepted, never a 409; the task joins the lane for good and waits behind the lane tasks
  before it, in the order of the expedites (`tasks.fix_lane_seq`; expediting again keeps the place). It starts as
  soon as a slot frees.
- Source: owner decision 2026-12-05. Test: `internal/sched/lane_slots_test.go`, `internal/owner/expedite_test.go`,
  `internal/api/owner_routes_test.go`. Mark: CHANGES.

**CH-22**
- Given: expedited tasks waiting for a lane slot, then a fanind restart.
- Then: they start in the same order after the restart: the order is stored, not held in memory.
- Source: owner decision 2026-12-05. Test: `internal/sched/lane_slots_test.go`. Mark: CHANGES.

**CH-23**
- Given: an expedite while the lane is full and the store fails to write.
- Then: `Expedite` returns the store's error; the task is not in the lane and no `task_expedited` event is logged.
- Source: owner decision 2026-12-05. Test: `internal/owner/expedite_test.go`. Mark: CHANGES.

**CH-24**
- Given: a project config.
- Then: `fix_lane_slots` defaults to 2 and is read from the project; a value below 1 is a config error naming
  `/fix_lane_slots`.
- Source: owner decision 2026-12-05. Test: `internal/config/fix_lane_test.go`. Mark: CHANGES.

**CH-25**
- Given: a project with an active PR that changes files, and ready tasks of one priority class.
- Then: a task whose `allowed_paths` match a changed file of an active PR of the project (the `scope` glob rules) is
  ranked behind the others of its class; it still starts when nothing else of the class is ready. A fix lane task, a
  task that continues a PR (`pr` set) or holds the PR, and a task without `allowed_paths` are never ranked behind.
  The changed files come from the loop's cache, read per active PR off the loop (CH-41); a missing, stale or
  unreadable entry ranks as before.
- Source: owner addition 2026-12-06 (about 18 merge-conflict rounds per two days in the busiest project). Test:
  `internal/sched/overlap_test.go`. Mark: CHANGES.

**CH-26**
- Given: every lane slot held by gating lane tasks whose PRs a ci hold stops from merging, and the hold's fix task
  queued.
- Then: a lane task whose PR class (`model.ClassOf`) is parked because a hold blocks its merge holds no lane slot;
  the hold's fix task starts on the next pass.
- Source: owner decision 2026-12-06 (a ci hold's fix task queued for over an hour). Test:
  `internal/sched/lane_hold_test.go`. Mark: CHANGES.

**CH-27**
- Given: two running lane tasks, no hold, and a third ready lane task.
- Then: the third starts nothing and its waiting reason (`fix lane full`, kind `fix_lane`) names both lane tasks that
  hold the slots; `fanin status`, `fanin overview` and the snapshot print it as they print any waiting reason.
- Source: owner decision 2026-12-06. Test: `internal/sched/lane_hold_test.go`. Mark: CHANGES.

**CH-28**
- Given: `max_parallel` and every `fix_lane_slots` slot running, and a ready fix task of an active ci hold.
- Then: `fixLaneBusy` never refuses it and it takes one physical slot past `max_parallel + fix_lane_slots`
  (`holdFixExtraSlots`); once it runs, no other lane task gets that slot.
- Source: owner decision 2026-12-06. Test: `internal/sched/lane_hold_test.go`. Mark: CHANGES.

**CH-29**
- Given: the store cannot read the holds while a lane task is ready.
- Then: no task starts and the error is returned; an unreadable hold answer never reads as "lane free".
- Source: owner decision 2026-12-06. Test: `internal/sched/lane_hold_test.go`. Mark: CHANGES.

**CH-30**
- Given: two open PRs of one project that each add the same path.
- Then: that is a clash. Only files a PR adds count; a file both PRs modify is no clash (CH-33, git reports content
  conflicts).
- Source: owner addition 2026-12-06. Test: `internal/clash/clash_test.go`. Mark: CHANGES (new).

**CH-31**
- Given: a project with `clash_series`, regexes with one capture group for the number (default `adr/(\d{4})-` and
  `migrations/(\d{4})_`), and two open PRs that add files with the same number in one series.
- Then: that is a clash; different numbers are none. A pattern without exactly one capture group or that does not
  compile is a config error naming the key and the pattern.
- Source: owner addition 2026-12-06 (two ADRs with number 0007). Test: `internal/clash/clash_test.go`.
  Mark: CHANGES (new).

**CH-32**
- Given: a clash between two PRs.
- Then: the PR that is green and ready (reported, gating or merging, no hold) keeps the slot, then the one of
  higher priority, then the older (lower number); the other yields and gets the renumber note, whichever PR was
  gated first. A worker never reports a clash as blocked: it keeps its number and
  reports `done_pr`. The yielding worker's note names the other task and PR, the path or number, and for a number the next
  free number: one above every number of the series on the base and in every open PR's added files.
- Source: owner addition 2026-12-06. Test: `internal/clash/clash_test.go`, `internal/sched/clash_test.go`.
  Mark: CHANGES (new).

**CH-33**
- Given: two open PRs where a path or number is added by one and only modified by the other.
- Then: there is no clash, no note and no event.
- Source: owner addition 2026-12-06. Test: `internal/clash/clash_test.go`, `internal/sched/clash_test.go`.
  Mark: CHANGES (new).

**CH-34**
- Given: a clash fanind already told the owner about.
- Then: each gate and merge attempt finds it again but records one `clash_detected` event per pair of PRs and slot
  (key `<keep PR>/<yield PR>/<slot>`) and sends the yielding worker one note; the event is no owner attention
  item.
- Source: owner addition 2026-12-06. Test: `internal/clash/clash_test.go`, `internal/sched/clash_test.go`.
  Mark: CHANGES (new).

**CH-35**
- Given: the yielding task's latest run is working or stalled.
- Then: the note goes into its session through the runtime as a nudge (`worker_nudged`, kind `clash`).
- Source: owner addition 2026-12-06. Test: `internal/sched/clash_test.go`. Mark: CHANGES (new).

**CH-36**
- Given: the yielding task's latest run has reported (its work is over) and the task is open.
- Then: the run is handed over (reason `clash`): a fresh run starts with the note in its prompt, and its report is
  gated as any report.
- Source: owner addition 2026-12-06. Test: `internal/sched/clash_test.go`. Mark: CHANGES (new).

**CH-37**
- Given: a PR whose merge would add a clash with another open PR that keeps the slot.
- Then: the merge does not run; fanind posts `fanin/clash` failure on the head (`clash with #<n>: <slot>`), tells
  the worker as in CH-35 or CH-36 (the standing go stays), and the standing go merges the next green head. The status is success when
  there is no clash.
- Source: owner addition 2026-12-06. Test: `internal/sched/clash_test.go`. Mark: CHANGES (new).

**CH-38**
- Given: a project at or above `max_parked_prs` parked PRs, some of them waiting on a hold or a fix (a ci hold as in
  GH-49, a merge hold, a red outside the diff).
- Then: `model.Admit` counts only the PRs whose unpark trigger is the owner against `max_parked_prs`; the others
  never raise the ceiling, so a new ordinary task starts while they wait. A task refused at the ceiling has the
  reason `waits (parked ceiling reached: <owner PRs>; not counted, waiting on a hold or fix: <PRs>)`. The ceiling
  question and the liveness check consider only the owner-parked PRs. A PR parked only on base checks shows the
  reason `red only on the base: check:<name>` with the trigger `hold_lifted`.
- Source: owner task fanin-608 (2026-12-06). Test: `internal/model/pileup_test.go`, `internal/model/liveness_test.go`,
  `internal/sched/hold_park_test.go`. Mark: CHANGES.

**CH-39**
- Given: an open fix-lane task of the project (a ci-hold or suspect fix of fanind, or an owner task) and a second
  task that enters the lane (`task expedite`, `task add --fix-for`) or that fanind would create (suspect fix, ci-hold
  fix) for the same cause: the same digest cause key, a shared test name or a shared repository file path, read
  literally from the task's text (a check name alone is no match).
- Then: the second task does not enter the lane. It stays queued with `duplicate_of` the open task, a
  `fix_duplicate` event names both, its waiting reason (kind `duplicate`) says so, and a live worker of the open
  task gets its text as a note. fanind creates no second task of its own for the cause; the open task is the fix
  task. `task expedite --force` and `task add --fix-for ... --force` enter the lane anyway. When the open task
  merges its duplicates are cancelled and superseded by it; when it fails or is cancelled, the oldest duplicate
  enters the lane and the rest wait behind it. An unreadable lane task or cause is an error: the task is not marked
  a duplicate and the command reports it.
- Source: owner addition 2026-12-06. Test: `internal/sched/lane_dedupe_test.go`, `internal/store/fixcause_test.go`,
  `internal/model/fixcause_test.go`, `internal/api/owner_routes_test.go`, `internal/intake/intake_test.go`.
  Mark: CHANGES (new).

**CH-40**
- Given: a question that names its recommendation in its text: the parked-PR question (ceiling or fix lane), the
  stalled-loop question, the deadlock question.
- Then: its `recommended` option is the one the text recommends (the act option, never "Keep waiting"); text and
  index come from one constant, so they cannot disagree.
- Source: owner task fanin-643 (2026-12-06). Test: `internal/sched/recommend_test.go`,
  `internal/sched/pileup_test.go`. Mark: CHANGES (new).

**CH-41**
- Given: a project with an active PR and ready tasks, while the forge answers slowly, not at all or with an error.
- Then: the loop never reads a PR's head or changed files itself. The overlap rank (CH-25) reads only the loop's
  cache; an active PR without a fresh entry (none yet, older than `OverlapFresh` (5 min), or a failed read) ranks
  without its files, and its read is requested, not awaited: a background read posts the files back, at most once
  per `OverlapRefresh` (1 min) per PR. A failed read leaves the entry without files and is logged once. The loop
  keeps taking posts (reloads, results) while a read hangs; once the files arrived, the next fill defers an
  overlapping task. A PR that is no longer active drops its entry.
- Source: owner task fanin-692 (2026-12-07; a hung `gh pr view` blocked the loop for minutes and `fanin config
  reload` with it). Test: `internal/sched/overlap_test.go`. Mark: CHANGES (new).

**CH-42**
- Given: tasks of one project with priority `high`, `normal` or `low` and a `tasks.rank`, a sparse integer within the
  project. A new task gets the project's highest rank plus `model.RankGap` (1024); migration 0063 gives the existing
  tasks ranks in their old order (oldest first, spaced by the gap).
- Then: the ready tasks of a project start by priority (high, normal, low), then tasks that continue an open PR,
  then the existing milestone, owner-task, overlap and fix-lane keys, then rank, then task ID, so duplicate ranks
  resolve by ID. Priority and rank only order the queue: `max_parallel`, the PR limits and holds still apply, and a
  task with `--after` stays queued until its waits are done whatever its rank. The board and the snapshot list per
  project the first 5 queued tasks in this order (`board[].queue`; one comparator, `model.CompareHead`, `CompareLane`,
  `CompareRank`, serves both, the board orders by the milestone, owner-task and fix-lane keys too, but cannot see the overlap with an active PR that the scheduler ranks after the owner-task key) with priority, 1-based position, rank and, for a
  task that cannot start, its reason ("waits on X").
- Source: owner task fanin-402 (2026-12-07). Test: `internal/sched/rank_test.go`, `internal/store/rank_test.go`,
  `internal/api/move_route_test.go`. Mark: CHANGES (new).

**CH-43**
- Given: timing keys that contradict each other: `stall_after` not below `worker_timeout`, `worker_timeout` above
  `worker_max_wall`, a non-zero `loop_stall_after` below `stall_after`, `verify_timeout` above
  `push_verify_timeout`, `drain_timeout` below a project's `review_timeout` or not below the unit's
  `TimeoutStopSec`.
- Then: `Config.TimingViolations` reports each as one violation that names the project, both keys with their values
  and the fix; the defaults violate nothing, and a key at zero (off) breaks no relation. The list is in the
  [config spec](../spec/config.md#timing-relations).
- Source: owner task fanin-504 (arch review E28). Test: `internal/config/timing_test.go`. Mark: CHANGES (new).

**CH-44**
- Given: a config with a timing violation (CH-43).
- Then: `fanin config validate` prints each violation and exits non-zero; the warnings of CH-12 stay warnings.
- Source: owner task fanin-504. Test: `cmd/fanin/cmd_config_test.go`. Mark: CHANGES (new).

**CH-45**
- Given: a series in `clash_gapless` (default `migrations/(\d{4})_`, which the store checks for gaps), two open PRs
  that add the same number in it, and the later PR's task, working or reported.
- Then: the later task does not renumber past an unmerged PR. fanind records one `clash_detected` event and one
  `merge_held` event (`clash wait: renumbering <slot> waits for PR #<n> of task <id> to merge or close`), tells the
  worker nothing, asks no owner question, and posts `fanin/clash` failure as in CH-37. When every earlier open PR of
  the series has merged, closed or failed, fanind appends `clash_detected` (`clash wait over: ...`) and tells the task
  `merge main and renumber to <main's next number>` as in CH-35 or CH-36 (no note when its number is free). Waiting
  tasks go in PR-open order: a PR waits for every earlier open PR that adds to the series, a waiting one included. A
  series outside `clash_gapless` keeps CH-32: the later PR renumbers at once to the next free number.
- Source: owner task fanin-826 (fanin-536 / PR #527 renumbered past PR #519 to a number the store refuses).
  Test: `internal/sched/clash_test.go`. Mark: CHANGES (new).

**CH-46**
- Given: a task whose clash (CH-35) paused it on a spent run budget, and the owner resumed it.
- Then: the next run's prompt lists the recorded clash note (the PR it clashes with and the free number) as an open
  item. A `done_pr` or `pushed` of a task with a recorded clash is read against the open PRs first: while the PR
  still adds the clashing file, fanind sends `nudge-clash` again at once, starts no gate and waits for no CI. After
  `ClashNudges` (3) nudges the run is handed over as in CH-36. A renumbered file, a clash that is gone (the earlier
  PR merged or closed) or an unreadable listing lets the report go on to the gate (the backstop of CH-45 still holds).
- Source: owner task fanin-822 (fanin-433 / PR #519 paused twice by the same clash). Test:
  `internal/sched/clash_hold_test.go`. Mark: CHANGES (new).

**CH-47**
- Given: a project with queued tasks: ready ones of different priority, rank, fix-lane order and overlap with an active
  PR, a task that waits on an `after`, and a project that is paused or has all slots busy.
- Then: `GET /api/v1/queue` lists per project the ready tasks in the order `nextTask` tries them (one function,
  `sortPickOrder`, serves both) with a 1-based `position` and `overlap`, then the tasks that wait on an `after` with
  position 0. Each task that cannot start carries `wait`: the kind (`predecessor` with `blocked_by`, `slots_busy`,
  `project_paused`, `owner_question`, `active_pr`, `hold`, ...), the class and the lines. The scheduler publishes
  the view after each dispatch pass, so it never reads the store or forge itself. A project the scheduler has not
  published yet lists no entries; without a scheduler the route answers 500.
- Source: owner task fanin-803 (queue view 1/7, 2026-12-09). Test: `internal/sched/queue_view_test.go`,
  `internal/api/queue_route_test.go`. Mark: CHANGES (new).

**CH-48**
- Given: a project with `reserve_numbers: true` and its numbered series (`clash_series`, default `adr/(\d{4})-` and
  `migrations/(\d{4})_`), and a running task that calls `fanin_reserve`.
- Then: fanind fetches `origin/<base>`, lists it, and records for the task the lowest number of the series above
  the base's highest that no task holds: max(base, reserved) + 1, or a number a canceled task gave back. The answer
  is zero-padded to the widest number of the series on the base (4 when it has none). A second call answers the
  held number (CH-102). `reserve_numbers` is live and off by default.
- Source: owner task fanin-896. Test: `internal/store/reservation_test.go`, `internal/reserve/reserve_test.go`,
  `internal/config/reserve_numbers_test.go`, `cmd/fanind/clash_test.go`. Mark: CHANGES (new).

**CH-49**
- Given: two tasks of one project that reserve a number of the same series at the same moment.
- Then: each gets a different number; the store's write transaction serialises them and the primary key
  (project, series, number) refuses a second holder.
- Source: owner task fanin-896. Test: `internal/store/reservation_test.go`. Mark: CHANGES (new).

**CH-50**
- Given: a task holding reserved numbers.
- Then: when the task moves to `canceled` or `done` (merged or closed without merge) its numbers are released in the
  same transaction; a merged number is on the base by then. A `failed` task keeps its numbers, it may be queued
  again. The next reservation takes a released number before a higher one.
- Source: owner task fanin-896. Test: `internal/store/reservation_test.go`, `internal/reserve/reserve_test.go`.
  Mark: CHANGES (new).

**CH-51**
- Given: a PR number of a project.
- Then: `store.PRReservations` finds the open task whose PR it is (the task's `pr` or a run result's PR) and the
  numbers it holds; a PR of no open task has none.
- Source: owner task fanin-896. Test: `internal/store/reservation_test.go`. Mark: CHANGES (new).

**CH-52**
- Given: a worker of a project with `reserve_numbers: true`.
- Then: its prompt lists the series and tells it to take every number of them from `fanin_reserve`, never from its
  checkout. `fanin_reserve` takes the series pattern or a path of a file of the series and answers the number;
  `POST /api/v1/runs/{id}/reserve` checks the run token. A project without `reserve_numbers` or an unknown series is
  400, an unreadable base 503 (never a number), an unreadable store 500; a refusal reserves nothing.
- Source: owner task fanin-896. Test: `pkg/faninmcp/reserve_test.go`, `internal/api/reserve_routes_test.go`,
  `internal/reserve/reserve_test.go`, `internal/prompt/prompt_test.go`, `internal/sched/reserve_test.go`.
  Mark: CHANGES (new).

**CH-53**
- Given: a PR of a task in a project with `reserve_numbers: true` that adds a file of a series.
- Then: when the file's number is not one the task reserved, the gate is RED `reserve` on the head, naming the
  file, the number, the task's numbers and the fix (`fanin_reserve`, then rename); the scheduler sends the fix
  nudge. Reserved numbers keep the verdict. An unreadable file list or store is an error, never a verdict. A PR of no
  open task and a project without `reserve_numbers` read nothing; the clash detection (CH-30 to CH-47) stays the
  fallback for them.
- Source: owner task fanin-896. Test: `internal/gate/reserve_test.go`, `cmd/fanind/required_test.go`,
  `internal/sched/attrs_test.go`. Mark: CHANGES (new).

**CH-54**
- Given: a project with `return_slots` (integer >= 0, default 0), every `max_parallel` slot held and a gating task
  whose red verdict needs a fix nudge.
- Then: the gate return goes `running` at once on one of the `return_slots` past `max_parallel`, with no
  `slot_wait_started`; a queued new task still waits, because new work never takes a return slot. Once
  `max_parallel + return_slots` slots are held, a further return waits as in CH-10; a fix-lane return gets
  `return_slots` on top of the lane's slots. `return_slots: 0` keeps CH-10 as it is, a negative value is a config
  error naming `/return_slots`. The snapshot's `project_info` carries `return_slots`, and `slots_note` says a gate
  return uses one while the slots in use stay within `max_parallel + return_slots`. The owner sizes it from the
  measured `return_slot_wait_p50`/`p85` (SF-29).
- Source: owner task fanin-658. Test: `internal/sched/return_slots_test.go`, `internal/config/return_slots_test.go`,
  `internal/api/attention_test.go`. Mark: CHANGES (new).

**CH-55**
- Given: every `fix_lane_slots` slot held by a running lane task, and a task added with `--fix-for` one of them (a
  fix of a running lane task, one level deep: `model.MaxFixDepth`).
- Then: the fix starts although no lane slot is free; the lane limit itself holds as before for a lane task without
  `--fix-for` (CH-19). It still waits for a physical slot and for a stop hold (WD-27).
- Source: owner task fanin-659 (ADR-0021). Test: `internal/sched/fix_admission_test.go`, `internal/model/liveness_fix_test.go`.
  Mark: CHANGES (new).

**CH-56**
- Given: the same lane, and a task added with `--fix-for` the fix of CH-55 (a fix of a fix of a running lane task).
- Then: it never starts, even with a free lane slot. fanind records `fix_blocked` with the reason `depth` once and
  asks the owner once, naming the task and the command that clears it (cancel it, or fix the target in an owner
  session); the ask is not repeated until the task leaves and re-enters the state.
- Source: owner task fanin-659 (ADR-0021). Test: `internal/sched/fix_admission_test.go`. Mark: CHANGES (new).

**CH-57**
- Given: a task parked on a clash wait (CH-45) whose partner PR merged, so the partner now owns the waiting PR's
  number on `<base>`.
- Then: fanind reads `<base>` after a fetch, never a stale `origin/<base>`, so the wait ends with `clash wait over:
  merge main and renumber to <next free number>` and the worker gets a fix round (merge base, renumber, push); it never
  ends with "its number is free" and never leaves the task green in gating with a DIRTY PR. When the partner closed
  unmerged, the number is free: the wait ends with "its number is free", no note, and the PR proceeds. A failed fetch
  is an error and resumes nothing.
- Source: owner task fanin-955 (fanin-896 / PR #626 held on #614, both 0079). Test: `cmd/fanind/clash_test.go`,
  `internal/sched/clash_test.go`. Mark: CHANGES (new).

**CH-58**
- Given: a project with `serial: true`, and task A of it with an open PR or a live run: it asks the owner (before
  or after its PR), is paused, failed with its PR open, gates, or waits for its merge; B is a ready task of the same
  project, even `high`, with `max_parallel`, `max_active_prs` and `max_parked_prs` all leaving room.
- Then: B stays queued, no `run_started` event for it; its waiting reason names A (`waits on A: serial project, one
  task at a time through its merge`), an owner reason while A waits on the owner. A's own continuation, a plan task
  and the fix lane still start.
- Source: owner task fanin-1011 (honeycomb-430 started in slot 2 on 2026-12-15 while honeycomb-433 asked with PR #860
  open). Test: `internal/sched/serial_test.go`, `internal/model/serial_test.go`, `internal/api/serial_test.go`,
  `internal/config/serial_test.go`. Mark: CHANGES (new).

**CH-59**
- Given: the serial project of CH-58 with B queued behind A.
- Then: A's merge or cancel starts B on the next step. Without `serial` an asking task frees its slot as before
  (AW-30) and B starts at once.
- Source: owner task fanin-1011. Test: `internal/sched/serial_test.go`, `internal/model/serial_test.go`,
  `internal/api/serial_test.go`. Mark: CHANGES (new).

**CH-60**
- Given: a project with `serial: true` and `serial_parallel: disjoint`, `max_parallel` 2 or more, and holders: tasks
  with a live run or an open PR (CH-58). B is a ready task of the project.
- Then: B starts beside them when its `allowed_paths` share no path with the `allowed_paths` of any holder (CH-61)
  and fewer than `max_parallel` tasks hold the project; `max_active_prs` and `max_parked_prs` do not apply, as under
  plain `serial`. An overlapping B stays queued, no `run_started` event, while the holder runs or its PR is open; the
  queue view (CH-47) shows `paths overlap A` (text `waits on A: paths overlap A, which holds the serial project`) and
  B starts on the next step after A's merge or cancel. A B without `allowed_paths`, and a holder without them, never
  count as disjoint (`waits on A: serial project, a task without allowed_paths runs alone` for such a B); at
  `max_parallel` holders a disjoint B shows `waits on A: serial project, at most <n> disjoint tasks at a time through
  their merge`. The fix lane, a plan task and a holder's continuation start as in CH-58. With `serial_parallel: off`
  (the default) CH-58 holds unchanged.
- Source: owner decision 2026-12-15 (fanin-1026). Test: `internal/model/serial_disjoint_test.go`,
  `internal/sched/serial_disjoint_test.go`, `internal/config/serial_test.go`, `internal/api/serial_test.go`.
  Mark: CHANGES (new).

**CH-61**
- Given: two `allowed_paths` lists compared for CH-60.
- Then: they overlap when some path could match an entry of both (`scope.PathsOverlap`, built on `scope.Overlaps`):
  the same file, a glob or directory and a file it matches (`src/**` and `src/a.vue`, `docs/` and `docs/user/a.md`),
  or two globs whose literal prefixes nest (`src/*.go` and `src/x/**`, judged conservatively). Two different files
  (`scripts/a.sh`, `scripts/b.sh`) and globs of sibling directories (`web/*.ts`, `api/*.go`) do not. An empty list
  overlaps every list.
- Source: owner decision 2026-12-15 (fanin-1026). Test: `internal/scope/disjoint_test.go`. Mark: CHANGES (new).

**CH-62**
- Given: the project of CH-60, or one with `serial_parallel: optimistic` (CH-93), and a running holder A whose scope is
  to widen into a path in the `allowed_paths` of another open task: a `blocked` report whose `widen_paths` a push was
  refused on, a red `fanin/scope`, or the worker's scope question that recommends widening.
- Then: a companion of the task's own change widens as in SC-37 and SC-38. For any other such path fanind does not
  widen and replaces nothing: no replacement task (SC-14), A neither canceled nor superseded.
  A refused push or red scope raises the scope question with the rule `a path is in the allowed_paths of another
  open task of this serial project (serial_parallel: disjoint or optimistic)`; a worker's scope
  question stays open for the owner.
  A widening into paths no other open task holds widens as in SC-4 and SC-30. The owner's own `fanin task scope`
  widens as before.
- Source: owner decision 2026-12-15 (fanin-1026, see fanin-1025). Test: `internal/sched/serial_disjoint_test.go`.
  Mark: CHANGES (new).

**CH-64**
- Given: an after entry on `fanin task add`, `fanin task edit` or the API (`POST /api/v1/tasks`, `PATCH /api/v1/tasks/{id}`).
- Then: the entry is `<id>`, `<id>@merged` (both the plain after) or `<id>@verified`; the level is stored with the
  edge (`tasks.after_ids` as `<id>@verified`) and survives a store round trip, an edit and a release. Any other level is
  a 400, never read as plain.
- Source: owner request 2026-12-19 (fanin-870, idea from herdr-spec-kit `@merged`/`@verified`). Test:
  `internal/model/after_level_test.go`, `internal/store/ready_verified_test.go`, `internal/intake/after_verified_test.go`,
  `internal/api/task_routes_test.go`. Mark: CHANGES (new).

**CH-65**
- Given: task B waits `A@verified`; A is merged and done and its newest `hook_finished` is newer than its newest `merged`.
- Then: B is ready and starts.
- Source: owner request 2026-12-19 (fanin-870). Test: `internal/store/ready_verified_test.go`. Mark: CHANGES (new).

**CH-66**
- Given: task B waits `A@verified`; A is done and its hook failed (`hook_failed` is the newest hook end), only
  started, never ran (no `post_merge_hook`) or left no event.
- Then: B stays queued: an unknown or failed hook is never a pass. A `hook_failed` after a `hook_finished` of the same merge
  also holds B. The wait is stuck, not planned, so the owner sees it.
- Source: owner request 2026-12-19 (fanin-870). Test: `internal/store/ready_verified_test.go`. Mark: CHANGES (new).

**CH-67**
- Given: B waits `A@verified` and A is done but not verified (CH-66).
- Then: the waiting line, the snapshot and `fanin why B` name A and the reason: `is merged, but its post-merge hook
  failed, so it is not verified` or `... has not passed ...`; `why` gives `after_tasks`. Once the hook passed, the wait is gone.
- Source: owner request 2026-12-19 (fanin-870). Test: `internal/model/after_level_test.go`, `internal/api/why_route_test.go`. Mark: CHANGES (new).

**CH-68**
- Given: B waits plain `A` (or `A@merged`).
- Then: nothing changes: B is ready as soon as A is done, whatever the hook of A said.
- Source: owner request 2026-12-19 (fanin-870). Test: `internal/store/ready_verified_test.go`, `internal/api/why_route_test.go`. Mark: PARITY.

**CH-63**
- Given: a task the owner expedited with start now (OA-95).
- Then: the next dispatch pass starts it before any other ready task, a higher-priority one included, on the lowest
  free slot even when `max_parallel` and `fix_lane_slots` are taken, past a serial project's open task and a pause;
  without start now the same expedite waits for the full lane. A stop hold still stops it; a task waiting on `after`
  is not ready and waits. Starting clears the mark.
- Source: owner request 2026-12-17 (fanin-1056). Test: `internal/sched/admission_test.go`, `internal/sched/expedite_now_test.go`. Mark: CHANGES (new).

**CH-64**
- Given: a project with `serial: true`, `serial_parallel: lanes`, `lanes` ui (`paths: [internal/api/web/**]`) and
  backend (no `paths`, the default lane), `max_parallel` 2, and holders as in CH-58 (a live run or an open PR, parked
  or not, except a holder that waits on the owner, CH-77), each in its task's lane.
- Then: a ready task starts when no holder is in its lane, whatever the other lane holds (CH-69): a
  backend task starts beside a ui holder and a ui task beside a backend holder, while a second ui task stays queued,
  no `run_started` event, with the queue view's `lane ui busy` and the text `waits on <holder>: lane ui busy`, and
  starts on the next step after the holder's merge or cancel. A waiting task of one lane never holds back the other
  lane's highest-priority ready task. `allowed_paths` play no part: a shared path (`docs/**`) never makes a task
  wait. A task or holder without a lane, or with one the config no longer has, is in the default lane. A fix-lane
  task neither waits on a lane nor holds one (CH-19); a plan task starts as in CH-58, a resumed
  holder as in CH-77.
- Source: owner request 2026-12-19 (fanin-1068). Test: `internal/model/serial_lanes_test.go`,
  `internal/sched/serial_lanes_test.go`, `internal/api/serial_test.go`. Mark: CHANGES (new).

**CH-65**
- Given: a task queued in the project of CH-64, with or without `--lane` (`lane` in the request).
- Then: a named lane must be a lane of the project, else the request is refused (`ErrInvalid`, 400, exit 2) naming
  the lanes, and nothing is queued; `--lane` on a project without lanes is refused the same way, naming the missing
  setting. Without one, the task's lane is the first lane, in config order, whose `paths` cover all its code paths:
  its `allowed_paths` minus `docs/**`, `cmd/**/testdata/**` and `quality/**` (a path is covered when every file it
  may name matches a lane glob; `internal/**` is not covered by `internal/api/web/**`); else the default lane. A task
  with no code paths or no `allowed_paths` is in the default lane. A project without lanes stores none.
- Source: owner request 2026-12-19 (fanin-1068). Test: `internal/config/lanes_test.go`,
  `internal/pathglob/pathglob_test.go`, `internal/intake/lane_test.go`, `cmd/fanin/cmd_task_test.go`.
  Mark: CHANGES (new).

**CH-66**
- Given: a queued task of the project of CH-64.
- Then: `fanin task lane <task> <name>` (`POST /api/v1/tasks/{id}/lane`) sets its lane and logs `task_edited` with
  `edited: lane <old> -> <new>` (`none` for a task without one). A lane the project does not have is refused (400,
  exit 2) naming the lanes; a task that is not queued is refused (409, exit 1); an unknown task is 404. Nothing
  changes on a refusal.
- Source: owner request 2026-12-19 (fanin-1068). Test: `internal/owner/lane_test.go`,
  `internal/api/lane_route_test.go`, `cmd/fanin/cmd_task_lane_test.go`, `internal/store/lane_test.go`.
  Mark: CHANGES (new).

**CH-67**
- Given: a project file with `lanes` or `serial_parallel: lanes`.
- Then: `fanin config validate`, start and reload refuse it (`ErrInvalid`, rule `lanes`, naming the key and the
  fix) when `lanes` is set without `serial_parallel: lanes`, `serial_parallel: lanes` without `serial: true`, it has
  fewer than two lanes, a lane name twice, not exactly one lane without `paths`, an invalid lane path, `max_parallel`
  other than the lane count, or `max_active_prs` below it. `lanes` as a list of plain names stays the retired key of
  LN-2. `lanes` is live on reload.
- Source: owner request 2026-12-19 (fanin-1068). Test: `internal/config/lanes_test.go`. Mark: CHANGES (new).

**CH-68**
- Given: the project of CH-64 with tasks in both lanes.
- Then: the snapshot carries each task's `lane` and `project_info.lanes` and `default_lane`; the queue view shows a
  `lane <name>` chip on each row of a lane and the busy lane as the row's reason (the waiting line as its title);
  `fanin task list` adds `lane <name>`; `fanin status` prints one line per lane under
  the project: the tasks that hold it or `free`, the count of its queued tasks and the first one's waiting line
  (`lane ui: a1 running; 2 queued, a2 waits on a1: lane ui busy`).
- Source: owner request 2026-12-19 (fanin-1068). Test: `internal/api/serial_test.go`,
  `internal/api/lane_route_test.go`, `cmd/fanin/cmd_task_lane_test.go`, `scripts/render/queueview.test.js`.
  Mark: CHANGES (new).

**CH-69**
- Given: the project of CH-64 whose backend lane has `max_parallel` or more holders that gate (open PRs waiting on
  CI, review or merge), say five, and a queued ui task.
- Then: the ui task starts on the next step: the in-flight cap counts per lane, so a holder only holds back tasks of
  its own lane and every lane with a ready task gets its slot through its merge. A queued backend task still waits
  with `waits on <a backend holder>: lane backend busy`; neither `fanin why` nor `fanin status` show the
  project-wide `serial project, at most <n> disjoint tasks at a time through their merge` for a lanes project, they
  name the busy lane and its holder. The same project without lanes (plain `serial` or `serial_parallel: disjoint`)
  keeps the ui task queued as before.
- Source: owner request 2026-12-19 (fanin-1074). Test: `internal/model/serial_lanes_test.go`,
  `internal/sched/serial_lanes_test.go`. Mark: CHANGES (new).

**CH-70**
- Given: a PR whose only red status is `fanin/clash` (`clash with #770: number 0105 of series migrations/(\d{4})_`),
  CI and review green.
- Then: the gate answers RED with cause `clash`, not `ci` (on GitHub, Gitea and the mirror gate; a running CI check
  does not hold it back, and beside a failed check it rides along in `Also`). The worker gets `nudge-clash` naming
  the other PR, the number and that its PR yields and renumbers onto the next free number after the other PR's; no
  failed CI log is read and no fix round is counted. The push with the renumbered migration is gated as usual and
  goes green. After `ClashNudges` (3) clash nudges a clash red goes to the owner (`ClashUnresolved`), never with
  "the same red cause after a fix round and a diagnosis run".
- Source: owner task fanin-1075 (a red `fanin/clash` ended in needs_owner after a fix round looked for a failed CI
  run). Test: `internal/gate/clash_test.go`, `internal/sched/clash_red_test.go`. Mark: CHANGES (new).

**CH-71**
- Given: a project with `reserve_numbers: true`, three open tasks holding 0105, 0106 and 0107 of a gapless series
  (`clash_gapless`, default `migrations/(\d{4})_`), and the holder of 0107 (or 0106) whose verify is red because the
  store refuses the gap: it reports `blocked` with reason `verify_red_outside_diff` or `needs_decision`.
- Then: the red is a wait, not a failure. fanind queues the task again with an `after` wait on every other task that
  holds a lower number of the series, ends the run and records one `task_resumed` event (`reserve wait: <series>
  0107 waits for 0105 of task a1, 0106 of task a2 to merge; once they merged, merge origin/<base>, run verify and
  push`). No question, no suspect test, no fix task. The lowest holder has no lower holder and is handled as before.
- Source: owner task fanin-1077 (workers above 0105 and 0106 paused with a resume/cancel question). Test:
  `internal/sched/reserve_wait_test.go`. Mark: CHANGES (new).

**CH-72**
- Given: the holder of 0107 of CH-71 that opened its PR, and the gate is RED with cause `ci` or `verify`.
- Then: the task parks as in CH-71 (gating passes through running to queued); no fix nudge and no fix round.
- Source: owner task fanin-1077. Test: `internal/sched/reserve_wait_test.go`. Mark: CHANGES (new).

**CH-73**
- Given: the parked holders of 0106 and 0107 of CH-71.
- Then: when the 0105 holder merges, the 0106 holder starts again by itself as a continuation of its last run (same
  worktree and branch; the handover reason is the reserve wait, so the worker merges main first); the 0107 holder
  stays queued behind it. When the 0106 holder merges, the 0107 holder starts. No question is asked on the way.
- Source: owner task fanin-1077. Test: `internal/sched/reserve_wait_test.go`. Mark: CHANGES (new).

**CH-74**
- Given: the parked holders of CH-71, and the owner cancels the 0105 holder (or it ends `done` without a merge).
- Then: its number is released in the cancel's transaction (CH-50) and the after wait on it is dropped without a
  question (OA-22). Before the project starts its next task, a gap scan reads the base after a fetch and, for every gapless series, gives the holders above
  the base's highest number the next numbers in order (0106 becomes 0105, 0107 becomes 0106), in one transaction
  that applies only while the holders are the ones it read. Each moved holder gets one `clash_detected` event
  (`reserve renumber: <series> 0106 to 0105`, its note: merge main, rename the file, no new `fanin_reserve`); a live
  run is told through the CH-35 and CH-36 delivery, a parked task reads the note in its next prompt. The project
  starts no task while the scan is in flight, so the released 0106 holder starts with the note; holders that changed
  since the read move nothing; an unreadable base is logged and moves nothing. A `failed` holder keeps
  its number (CH-50), so the tasks above it wait and its stuck question goes to the owner.
- Source: owner task fanin-1077. Test: `internal/sched/reserve_wait_test.go`, `internal/store/reservation_test.go`.
  Mark: CHANGES (new).

**CH-75**
- Given: a worker of a project with `reserve_numbers: true`.
- Then: its prompt says that a verify or CI red only because its reserved number sits above lower reserved numbers
  of other open tasks is a wait: commit, push, report `blocked` with reason `verify_red_outside_diff` naming the
  red test, and never ask the owner.
- Source: owner task fanin-1077. Test: `internal/prompt/prompt_test.go`. Mark: CHANGES (new).

**CH-76**
- Given: a parked holder of CH-71 (queued, its `after` waits on lower holders) in a project with `max_active_prs: 1`.
- Then: it counts as a parked PR (unpark `reserve_merged`, reason naming the lower holders), not an active one, so
  the holder it waits on still starts when its own wait ends (CH-74); the parked ceiling (`max_parked_prs`) counts
  only PRs that wait on the owner, so it never counts there either.
- Source: owner task fanin-1077. Test: `internal/sched/reserve_wait_test.go`. Mark: CHANGES (new).

**CH-77**
- Given: a `serial_parallel: lanes` project whose holder of the ui lane goes `needs_owner` or `paused` on an owner
  question (a scope or review question, say) with no green gate verdict, and queued ui tasks behind it.
- Then: the holder is parked and holds no lane: the next queued ui task starts without waiting for the answer, and
  the snapshot no longer names the lane busy; the holder's branch and PR stay as they are. When the owner answers,
  the holder is queued again: it does not start beside the lane's running task (`lane ui busy`) but is the next one
  started in the lane after it, ahead of any new ui task. Another queued holder or one that waits on the owner never
  makes it wait. At `max_parked_prs` holders that wait on the owner no new ordinary task starts (CH-113). A paused
  holder whose newest gate verdict is green keeps its lane, and so does a pause whose cause is transient or that
  waits on a fix or a hold. A `needs_owner` holder frees its lane whatever the verdict (CH-110), a given-up merge
  included, and keeps only its files (CH-112). An unreadable verdict is an error, never "not green": it is logged and
  the lane stays held. A strictly
  serial project (`serial: true` without lanes) keeps the holder and queues everything behind it.
- Source: owner task fanin-1091 (one scope question held the default lane for about 11 hours with about 70 tasks
  queued), owner task fanin-1135 (a paused holder did the same), owner task fanin-1194 (a
  given-up merge on a green head did the same). Test: `internal/sched/serial_lanes_test.go`,
  `internal/sched/own_sync_test.go`,
  `internal/model/serial_lanes_test.go`, `internal/api/serial_test.go`. Mark: CHANGES (new).

**CH-78**
- Given: a run whose branch builds on the open PR of another task at a known head.
- Then: the relation is stored on the run, survives a restart of fanind and is handed to the task's next run, with the
  accepted done head emptied. An ended relation is neither active nor handed on, and a done or canceled task has no
  active one. A relation without a head or with an unknown end is refused; an unreadable store is an error, never
  "none". In words it reads `stacked on <task>, in sync with <short head>`, or `behind <task>` once the predecessor's
  head moved on.
  A restart of fanind and the next run of the task keep an active relation and its synced head while the predecessor is
  open.
- Source: owner task fanin-1311. Test: `internal/store/stack_test.go`, `internal/model/stack_test.go`,
  `internal/sched/stack_test.go`. Mark: CHANGES (new).

**CH-79**
- Given: an open PR of a task, and a task whose branch builds on it.
- Then: the two never wait on each other in the admission of open PRs; a third task waits for both.
- Source: owner task fanin-1311. Test: `internal/model/stack_test.go`. Mark: CHANGES (new).

**CH-80**
- Given: a task with `after` tasks.
- Then: there is one task it could build on only when exactly one `after` task is still open, resolved through
  `superseded_by`; none or several give none, and so does any open edge at the verified level, also beside a plain edge
  to the same task, and any `after` task that ended canceled or failed without a successor, also beside an open one.
  An unreadable store is an error.
- Source: owner task fanin-1311. Test: `internal/store/stack_test.go`. Mark: CHANGES (new).

**CH-81**
- Given: a run spec with `From`, a commit of `origin/<FromBranch>`, and a new branch.
- Then: `FromBranch` is fetched instead of the base and the worktree's branch starts at `From`. A failed fetch adds no
  worktree, without a fallback to the base; a project on a remote host is refused before any git command; `Adopt` wins
  over `From`.
- Source: owner task fanin-1312. Test: `internal/worktree/worktree_test.go`, `internal/sched/basefeed_test.go`.
  Mark: CHANGES (new).

**CH-90**
- Given: two ready tasks and nothing free for them: a full fix lane, the one lane task of a paused project, or a hold
  on dispatch.
- When: the owner moves the second before the first (OA-55), then a slot frees or the hold is lifted, and both commit
  while a fill is choosing the next task.
- Then: the moved task starts, wherever in the fill the two commits land. A pick whose queue order changed while it ran
  is dropped and made again; an unreadable order is an error and starts nothing.
- Source: owner task fanin-1621 (OA-55's test went red once in CI). Test: `internal/sched/pick_order_test.go`. Mark:
  CHANGES (new).

**CH-91**
- Given: a project with `serial: true`, `serial_parallel: optimistic` and `max_parallel` 2 or more, a holder (a task
  with a live run or an open PR, CH-58) and a ready task B whose `allowed_paths` overlap the holder's, or that has none.
- Then: B starts beside the holder while fewer than `max_parallel` tasks hold the project; `max_active_prs` and
  `max_parked_prs` do not apply. The pick order is unchanged (CH-41). With `serial_parallel: off` (the default) CH-58
  holds unchanged.
- Source: owner decision 2026-12-24 (hotfix order). Test: `internal/model/serial_optimistic_test.go`,
  `internal/sched/serial_optimistic_test.go`, `internal/api/serial_test.go`. Mark: CHANGES (new).

**CH-92**
- Given: the project of CH-91 with `max_parallel` tasks holding it, running, gating or parked (`failed` with its PR
  open, or any other holder that does not wait for the owner, CH-111), and a ready task B.
- Then: B stays queued, no `run_started` event, with the reason `waits (serial project: <n> tasks hold it, max_parallel
  reached)` and the text `waits on A: serial project, <n> tasks hold it, max_parallel reached`. It starts on the next
  step after a holder's merge or cancel, also after a restart, and then only one task starts. The fix lane, a plan task
  and a holder's continuation start as in CH-58. An unreadable holder run fails the step and starts nothing.
- Source: owner decision 2026-12-24 (hotfix order). Test: `internal/model/serial_optimistic_test.go`,
  `internal/sched/serial_optimistic_test.go`, `internal/api/serial_test.go`. Mark: CHANGES (new).

**CH-93**
- Given: the project of CH-91 and a running holder whose scope is to widen into another holder's `allowed_paths`.
- Then: as in CH-62: the owner is asked, no replacement starts, and neither holder is canceled or superseded. A
  companion of the task's own change still widens (SC-37, SC-38).
- Source: owner decision 2026-12-24 (hotfix order). Test: `internal/sched/scope_holder_test.go`,
  `internal/sched/scope_companion_test.go`. Mark: CHANGES (new).

**CH-94**
- Given: a project config with `serial_parallel: optimistic`.
- Then: `config validate` refuses it without `serial: true` and with `max_parallel` below 2, naming the key, the value
  and the fix. A valid one loads, and `project_info.serial_parallel` reports `optimistic`.
- Source: owner decision 2026-12-24 (hotfix order). Test: `internal/config/serial_test.go`, `cmd/fanind/projectinfo_test.go`.
  Mark: CHANGES (new).

**CH-95**
- Given: task B with `after: ["A@started"]` and a queued A.
- Then: B stays queued with the text `after A (waits for its start)` (kind `predecessor`, planned), and starts in
  the step after A's `run_started` when a place is free. The start of A drops the wait and logs `task_released` on B. A
  task named twice waits at the strongest level; a circle is still shown as one.
- Source: owner task fanin-1705. Test: 
  `internal/sched/after_started_test.go`, `internal/store/task_after_test.go`, `internal/model/after_level_test.go`. Mark: CHANGES (new).

**CH-96**
- Given: B waits `A@started` and A has not started: it is in the backlog or paused before its first run, or it is canceled.
- Then: B waits while A is in the backlog or paused. A cancel of A without a replacement drops the wait as at the merged
  level (OA-22). With a replacement the wait moves to it and keeps its level; a replacement that has started meets it.
- Source: owner task fanin-1705. Test: 
  `internal/owner/cancel_started_test.go`, `internal/store/task_after_test.go`, `internal/sched/after_started_test.go`. Mark: CHANGES (new).

**CH-97**
- Given: B waited `A@started`, A started, then failed or went back to `queued`.
- Then: B is still free and has no stuck question about A. A new `A@started` wait on such an A is met at once.
- Source: owner task fanin-1705. Test: 
  `internal/store/task_after_test.go`, `internal/intake/after_started_test.go`, `internal/owner/cancel_started_test.go`. Mark: CHANGES (new).

**CH-98**
- Given: B waits `A@started` and C at the merged level.
- Then: once A has started, B waits for C's merge only.
- Source: owner task fanin-1705. Test: 
  `internal/sched/after_started_test.go`, `internal/store/task_after_test.go`. Mark: CHANGES (new).

**CH-99**
- Given: an after entry `A@begun` or `A@started` on add or edit.
- Then: `A@begun` is a 400 naming the entry and the levels `started`, `merged` and `verified`. `A@started` is stored in
  `after_ids`; an edit to it is an edit of `after` and the edit history keeps the level before.
- Source: owner task fanin-1705. Test: 
  `internal/model/after_level_test.go`, `internal/api/task_routes_test.go`, `internal/intake/after_started_test.go`. Mark: CHANGES (new).

**CH-100**
- Given: a chain file line that ends in one or more `|after=<entry>` segments.
- Then: the task waits for these entries at their levels, not for the line before. An empty or unknown entry is a usage
  error naming the line.
- Source: owner task fanin-1705. Test: 
  `internal/intake/after_started_test.go`, `cmd/fanin/cmd_task_test.go`. Mark: CHANGES (new).

**CH-101**
- Given: a predecessor that cannot be read, or a stored after entry with an unknown level.
- Then: the read is an error of the step and frees nothing; the wait stays.
- Source: owner task fanin-1705. Test: 
  `internal/store/task_after_test.go`, `internal/sched/after_started_test.go`. Mark: CHANGES (new).

**CH-102**
- Given: a running task that holds a number of a series above the base's highest.
- Then: `fanin_reserve` without `further`, in the same run or a later one, answers the lowest such number with
  `held: true` and `numbers`, all the task holds in the series, ascending. It records nothing. The store decides it
  in the reserving transaction, so two calls at the same moment get the same number.
- Source: owner task fanin-1723. Test: `internal/store/reservation_test.go`, `internal/reserve/reserve_test.go`,
  `pkg/faninmcp/reserve_test.go`. Mark: CHANGES (new).

**CH-103**
- Given: a task holding a number, and a second new file of the series.
- Then: `fanin_reserve` with `further: true` records one more number as CH-48 does and lists both in `numbers`. A
  later call without it answers the lowest held one.
- Source: owner task fanin-1723. Test: `internal/store/reservation_test.go`, `internal/reserve/reserve_test.go`,
  `internal/api/reserve_routes_test.go`, `pkg/faninmcp/reserve_test.go`. Mark: CHANGES (new).

**CH-104**
- Given: a task whose held number is meanwhile on the base (at or below its highest).
- Then: that number is not answered again; the task gets another held one above the base, else the next free one.
- Source: owner task fanin-1723. Test: `internal/store/reservation_test.go`, `internal/reserve/reserve_test.go`.
  Mark: CHANGES (new).

**CH-105**
- Given: two tasks of one project, one of them holding a number.
- Then: the other is never answered that number; it gets its own.
- Source: owner task fanin-1723. Test: `internal/store/reservation_test.go`, `internal/reserve/reserve_test.go`.
  Mark: CHANGES (new).

**CH-106**
- Given: a project with `reserve_numbers: true`, a task whose `allowed_paths` name `docs/dev/adr/0027-x.md` and which
  holds 0028 of `adr/(\d{4})-`, and a PR that renames the file (git rename) to `docs/dev/adr/0028-x.md`, or adds
  `docs/dev/adr/0028-x.md` and deletes `0027-x.md`.
- Then: `fanin/scope`, `fanin_verify` and the push guard take the new path as in scope, rule `renumbered series file`
  naming the series and the number; the widening path after a red `fanin/scope` asks for no widening of it. A
  blocked report, which has no `fanin/scope` verdict, keeps it outside like any other file.
- Source: owner decision 2026-12-25 (zero-touch lever T5). Test: `internal/scope/renumber_test.go`,
  `internal/forge/diff_test.go`, `internal/verify/verify_test.go`, `internal/sched/scope_shared_test.go`,
  `cmd/fanind/scope_post_test.go`. Mark: CHANGES (new).

**CH-107**
- Given: as CH-106, but the number is not the task's (unreserved, or held by another task), the file is only modified,
  is added under another name, or is renamed from a file outside `allowed_paths`.
- Then: the path stays outside the scope as before: `fanin/scope` is red and the widening path handles it.
- Source: owner decision 2026-12-25. Test: `internal/scope/renumber_test.go`, `internal/verify/verify_test.go`,
  `cmd/fanind/scope_post_test.go`. Mark: CHANGES (new).

**CH-108**
- Given: a renumber to a held number that breaks the strict rule. A, only the number in the file name differs from the
  task's own allowed path: another slug, another directory or extension (`0027_x.up.sql` to `0028_x.down.sql`), another
  series or none, a number in a directory name (`migrations/0027_x/up.sql`), an old file allowed by a glob only
  or named literally like a glob entry (`0027_[ab].sql`, `0027_*.sql`, `0027_{a,b}.sql`), a number that is not digits
  only, is cut by the series pattern or loses its zeros. B, the old file is gone: the diff neither deletes it nor names
  it as the rename source (it never existed in the merge base, main deleted it after the branch point, or a stale base
  ref lacks it), it is renamed to another name (`0027_x.sql` to `src/other.sql`) while `0028_x.sql` is added, it is
  still in the tree of the judged head or the reader has no head-tree lookup, one old file gives two targets (one
  already in scope counts, two series that read two numbers of one file name count together), or two removed files
  fit one target. C, no protected path: a guard, workflow or
  secret-like old or new path. D, no shared path: a target in `scope_shared_paths` that the diff loosens.
- Then: the path stays outside the scope at the gate and in `fanin_verify`; the widening path follows the posted
  verdict, so it widens as today or asks the owner (`RefusedProtected`, `RefusedShared`).
- Source: owner decision 2026-12-25 (guard review of PR #966). Test: `internal/scope/renumber_test.go`,
  `internal/verify/verify_test.go`, `internal/sched/scope_shared_test.go`, `cmd/fanind/scope_post_test.go`.
  Mark: CHANGES (new).

**CH-109**
- Given: a renumber candidate as in CH-106 and a reservation or head-tree read that fails (a head commit that
  cannot be fetched counts), or changes git cannot list.
- Then: `fanin/scope` and `fanin_verify` return an error, never a verdict; no status is posted. A diff with no
  candidate reads neither.
- Source: owner decision 2026-12-25. Test: `internal/scope/renumber_test.go`, `internal/verify/verify_test.go`,
  `cmd/fanind/scope_post_test.go`. Mark: CHANGES (new).

**CH-110**
- Given: a holder of a `serial_parallel` project (lanes, disjoint or optimistic).
- Then: it waits for the owner when it is `needs_owner` whatever its newest gate verdict; `paused` on a cause only the
  owner clears with no green verdict; `gating` with a green verdict and no go since that is ready for the go (with or
  without a question) or that an open `gated` question for its head asks about; or `gating` with a red
  `guarded_path` verdict. A gating holder whose CI, review or fix still runs, whose green merges on its own, whose go
  stands (given, or carried to its head, and neither ended nor dropped by a resume since), or that is held for its
  merge does not; a go that ended, or that a resume dropped after a given-up merge, frees it again. The board reads the same, also after a restart. An unreadable verdict or go event is an
  error that keeps the holder's place.
- Source: owner task fanin-1699. Test: `internal/model/owner_wait_test.go`, `internal/api/serial_test.go`,
  `internal/sched/owner_wait_test.go`. Mark: CHANGES (new).

**CH-111**
- Given: a holder of CH-110 and a ready task B whose `allowed_paths` touch none of its files.
- Then: the holder frees its lane, its place among the `max_parallel` holders of `disjoint` and `optimistic`, and its
  fix lane slot: B starts in its lane, beside a running holder at `max_parallel` 2, and a new fix task starts in a fix
  lane full of such holders. Before and after a restart, and on the board. A strictly serial project keeps the holder.
- Source: owner task fanin-1699. Test: `internal/model/owner_wait_test.go`, `internal/sched/owner_wait_test.go`,
  `internal/api/serial_test.go`. Mark: CHANGES (new).

**CH-112**
- Given: a holder of CH-110 in a `lanes` or `disjoint` project and a ready task C whose `allowed_paths` may touch a
  file its PR changes, or that has none.
- Then: C stays queued, no `run_started` event, with `waits on <holder>: it waits for the owner and holds <file>` (short
  `reserved by <holder>`), the first such file, and the wait class `stuck` (BR-21). Before the PR's files are read, its `allowed_paths` reserve; a holder
  with neither reserves nothing; `scope_shared_paths` reserve nothing.
  An `optimistic` project reserves nothing (CH-116).
- Source: owner task fanin-1699. Test: `internal/model/owner_wait_test.go`, `internal/sched/owner_wait_test.go`.
  Mark: CHANGES (new).

**CH-113**
- Given: `max_parked_prs` holders of CH-110 in one project and a ready ordinary task, `high` or not.
- Then: it stays queued, no `run_started` event, with `waits (<n> tasks wait for the owner, max_parked_prs is <m>:
  <tasks>)`, and exactly one `parked` question names the cap, the count and the tasks, also when each has its own
  question; a further pass or a restart adds none. The fix lane, a plan task and a holder's continuation start.
- Source: owner task fanin-1699. Test: `internal/model/owner_wait_test.go`, `internal/sched/owner_wait_test.go`.
  Mark: CHANGES (new).

**CH-114**
- Given: a PR of CH-110 that waits for the go, and a task that started in its lane meanwhile.
- Then: the go merges the PR while the other task runs; no `sched_invariant_violated` event.
- Source: owner task fanin-1699. Test: `internal/sched/owner_wait_test.go`. Mark: CHANGES (new).

**CH-115**
- Given: a parked fix-lane task (CH-8).
- Then: no parked question is asked while the task has an open question of any kind; once that one is answered and
  the task is still parked, the next pass asks as before. The parked question names what the task waits for: the ci
  hold (ID and reason), the predecessor or suspect-test fix (ID and title), its PR (number and title), else the owner.
- Source: owner task fanin-1701 (2026-12-25). Test: `internal/sched/parked_once_test.go`,
  `internal/sched/pileup_test.go`. Mark: CHANGES (new).

**CH-116**
- Given: a holder of CH-110 in a `serial_parallel: optimistic` project, a ready task B whose `allowed_paths` may touch
  a file its PR changes, and a ready task C without `allowed_paths`.
- Then: B and C start (a `run_started` event each), also before the PR's files are read and across a restart; the
  holder reserves nothing and the queue view, `fanin why` and `fanin status` name no reservation for them. The cap of
  CH-113 still holds, and the overlap rank (CH-41) only orders.
- Source: owner task fanin-1773 (2026-12-26). Test: `internal/model/owner_wait_test.go`,
  `internal/sched/owner_wait_test.go`. Mark: CHANGES (new).

**CH-117**
- Given: a project with `reserve_numbers: true`, a PR task that holds a number of a gapless series, no lower holders
  (CH-71), and a branch that lacks the number right below its own; it reports `verify_red_outside_diff`.
- Then: no suspect test and no fix task; the run goes back to `working` with one `nudge-reserve-gap` naming the number.
  A second such report with the gap pauses the task. With the number on the branch, or an unreadable base or worktree
  (logged), the report is handled as BR-2.
- Source: owner task fanin-1777. Test: `internal/sched/reserve_gap_test.go`, `internal/prompt/own_red_test.go`. Mark:
  CHANGES (new).

**CH-118**
- Given: a project with `chain.stack: true` on a local host (also with `serial: true`), a task a1 that is `gating` with
  a PR whose head the gate has read, and a queued PR task a2 with no branch, PR or run whose only unfinished `after`
  task is a1.
- Then: a2 starts at once, its worktree branches from a1's head, the relation is stored with a `stack_changed` event of
  kind `started`, and its prompt names a1, the PR, the branch, the head and the files the PR touches (the git command
  instead when they cannot be read). Without `chain.stack`, without a PR or an unread head, with a verified edge, on a
  project of a remote host or without a reader of the stack, a2 stays queued. A predecessor that left `gating` since
  the pick starts no run and the next step picks again. The key defaults to `false` and an unknown key under `chain`
  is a load error.
- Source: owner task fanin-1193. Test: `internal/config/chain_test.go`, `internal/sched/stack_test.go`,
  `internal/sched/stack_faults_test.go`, `internal/sched/realgit/stack_files_integration_test.go`. Mark: CHANGES (new).

**CH-119**
- Given: the project of CH-118.
- Then: a task with two unfinished `after` tasks stays queued; so do a second task on a1 and a task on the stacked a2,
  while a2's run exists. An unreadable store is an error of the pick, the start, the admission and the holders, never
  "not stacked".
- Source: owner task fanin-1193. Test: `internal/sched/stack_test.go`, `internal/sched/stack_faults_test.go`. Mark:
  CHANGES (new).

**CH-120**
- Given: a project with `backlog_pull: fixes`, a free slot within `max_parallel` after the normal fill, and parked
  fixes in its backlog that could start.
- Then: fanin queues exactly one of them per free slot, the first in the pick order (priority, owner's rank, task
  ID), and the normal pick starts it; a further fix leaves the backlog only for a further free slot. A queued task
  that can start takes the slot first, also before a parked fix of higher priority; a queued task that cannot start
  does not stop the pull. While a reserve gap scan of the project is in flight nothing is pulled; the step after it
  pulls. With `off` or without the key no task leaves the backlog.
- Source: owner task fanin-1778 (2026-12-26). Test: `internal/sched/backlog_pull_test.go`. Mark: CHANGES (new).

**CH-121**
- Given: the pull of CH-120.
- Then: it takes only a backlog task of shape `pr` whose title, after one optional leading `# `, starts with the
  Conventional Commit type `fix` or `perf`, with or without a scope. A feature, a refactoring, docs, a breaking fix
  (`fix!:`), a type in capitals, an untyped title, a plan, an analysis, a learn task and a task of a milestone stay
  in the backlog without an event.
- Source: owner task fanin-1778 (2026-12-26). Test: `internal/sched/backlog_pull_test.go`. Mark: CHANGES (new).

**CH-122**
- Given: the pull of CH-120 and a parked fix that a queued task's checks would refuse: an `after` that is not met, a
  stop hold, a pending pause, a deploy drain, the active or the parked PR limit, a held serial project, a busy lane,
  a file a holder reserves, a plan quota that is low or cannot be read, no worker host with room; or a project with
  an activated milestone.
- Then: the fix stays in the backlog with no run, no event and no question, and is pulled once the reason is gone;
  another fix that passes is pulled in the same step. A milestone that is only planned stops nothing. An unreadable
  quota is logged with its cause.
- Source: owner task fanin-1778 (2026-12-26). Test: `internal/sched/backlog_pull_test.go`,
  `internal/store/backlog_test.go`. Mark: CHANGES (new).

**CH-123**
- Given: the pull of CH-120.
- Then: the move to `queued` is one transaction that reads the task again and applies the rule of CH-121 and the
  open milestone of CH-122 to that row: a task that left the backlog, was retitled to another type or moved into a
  milestone since the probe, and any task once a milestone was activated since, is not queued. Its `task_state`
  event reads `pulled from the backlog by fanin: a slot was free`. A restart after the move finds an ordinary queued
  task. While a pulled task is open without running (queued, failed, paused or with the owner) and no run of it has
  worked, nothing more is pulled: a start that is refused (the task fails), that meets a network outage (the task is
  queued again) or whose setup fails (the task is paused `env_broken`) lets at most one task per slot leave the
  backlog.
  An unreadable backlog, milestone, pause or pulled-task read pulls nothing and is logged with its cause; a failed move leaves the task
  in the backlog, and the next step tries again.
- Source: owner task fanin-1778 (2026-12-26). Test: `internal/sched/backlog_pull_test.go`,
  `internal/store/backlog_test.go`. Mark: CHANGES (new).

**CH-124**
- Given: the project key `backlog_pull`.
- Then: it defaults to `off`, takes `off` and `fixes`, is live on a reload, and any other value is a config error
  that names the key.
- Source: owner task fanin-1778 (2026-12-26). Test: `internal/config/backlog_pull_test.go`. Mark: CHANGES (new).

**CH-125**
- Given: a project with `backlog_pull: fixes`.
- Then: `fanin why` of a backlog task the pull may take names the pull beside the owner's promote; of any other
  backlog task, and in a project without the pull, only the promote. `fanin why` of a queued task that the pull
  queued says after its reason that fanin pulled it from the backlog; a promoted task and a pulled task that runs
  get no such note. An unreadable `task_state` read is a 500.
- Source: review of PR #1073 (2026-12-27). Test: `internal/api/why_test.go`, `internal/api/why_route_test.go`,
  `cmd/fanind/backlog_pull_test.go`. Mark: CHANGES (new).
