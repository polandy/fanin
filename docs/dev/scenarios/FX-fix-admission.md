## Fix admission

A fix task never waits behind a limit that the very red state it fixes occupies. Part of the fix-admission design
(owner-approved 2026-12-04).

**FX-2**
- Given: a ci hold with `scope` `branches` (`fanin hold add ci --scope branches [--prs 12,15]`; the wire field is
  `scope`, the optional PR list `prs`). The scope is `base` (default, today's behaviour: a green base head or the
  fix merge lifts the hold) or `branches`. Existing holds read `base` after the migration.
- Then: a branches hold is lifted only by its fix task's merge (`fix PR merged #<n>`, by fanind or anyone): a green
  base never lifts it, on the timer, before a held merge or after the fix task was cancelled (which asks the owner as
  for any ci hold), and the re-read does not read the base. Its lift cancels no queued fix task, its own or a
  duplicate. An unknown scope, or a PR number below 1, is refused (400 on the route, a usage error in the CLI). The
  scope and the PR list show in the snapshot's holds (`scope`, `prs`), in `fanin status` and in `fanin overview` as
  `(scope branches, PRs #12, #15)`.
- Source: owner task fanin-397, fix-admission design (owner 2026-12-04). Test: `internal/sched/branch_hold_test.go`,
  `internal/store/hold_test.go`, `internal/model/hold_test.go`, `internal/owner/commands_test.go`,
  `internal/api/owner_routes_test.go`, `internal/api/hold_dto_test.go`, `cmd/fanin/cmd_owner_test.go`,
  `cmd/fanin/cmd_overview_test.go`. Mark: NEW.

**FX-3**
- Given: `projects.<p>.shared_red_min_prs` (default 2, `0` off) and a green base; open PR tasks of the project gated
  red on CI alone.
- When: that many of them are red on the same cause key (the digest of the failed log: checks, kind and failing
  tests; never the check name alone) and no ci hold stands.
- Then: one transaction opens a ci hold with scope `branches` (reason `fix red CI shared by PRs: <checks>`, the PRs
  listed) on one fix task: the open fix-lane task that fixes the same cause, else a new owner task in the fix lane of
  priority high whose prompt names the PRs and carries the digest; `shared_red_opened` is appended on it. The PRs
  park on the hold through the park-on-hold path without a fix round (a PR gated red before the hold took its round
  and parks on its next red); a further PR red on the cause parks and adds no fix. One red PR, or PRs red on the
  same check for different tests, open nothing. A red whose failed log is unreadable counts toward none and appends
  `shared_red_unreadable`. A second cause that reaches the count folds into the standing shared-red hold: its checks,
  PRs and fix cause grow and the fix task's prompt names it while the task has not started. The fix task runs past
  `max_active_prs` in the next fill; its merge lifts the hold (`shared_red_lifted`) and the parked PRs are gated
  again, with no owner question.
- Source: owner task fanin-612. Test: `internal/sched/shared_red_test.go`, `internal/store/hold_test.go`,
  `internal/config/shared_red_test.go`. Mark: NEW.

**FX-4**
- Given: a project's fix lane with `fix_lane_slots` slots. Each slot is a row of `lane_slots` (migration 0111): the
  occupant, its project, its lane (`fix`) and since when.
- When: a lane task's run starts; a lane task moves to `needs_owner`, `paused`, `failed`, `post_merge` or an ended
  state; the owner resumes a parked lane task.
- Then: the run's start takes the slot in the same transaction that writes the run, and the move to a parked or ended
  state gives it up in the transaction of that move (`model.LeavesLane`). Who holds the lane is read from these rows
  only, never derived per task from its runs or admission events; an occupant gating behind a hold that stops its
  merge holds no slot while the hold stands. A resume queues the task without a slot: it waits in lane order (ahead
  of ordinary tasks, in the lane's own slots) and takes a slot again only when its next run starts. Two lane tasks
  resumed in the same tick against one free slot start exactly one run; the other waits on the started one, never on
  a task that itself waits. The waiting line of a lane task names the first holder only once the holders fill
  `fix_lane_slots`. Migration 0111 records the running and gating lane tasks as occupants; a queued one takes its
  slot on its next start. An unreadable slot table is an error of the step, never an empty lane.
- Source: owner task fanin-1134 (two expedited fix tasks resumed in the same second waited on each other for 1.5 h,
  2026-12-21). Test: `internal/sched/lane_invariant_test.go`, `internal/store/lane_slot_test.go`,
  `internal/model/lane_slot_test.go`, `internal/model/waiting_test.go`, `internal/sched/branch_faults_test.go`.
  Mark: NEW.

**FX-5**
- Given: a fix-lane occupant that is queued with no live run and no picker while a ready lane task waits because the
  lane is full.
- When: the scheduler pass checks its invariants, right after it fills the project.
- Then: the occupant is stale: one transaction frees its slot and appends `sched_invariant_violated` (attr `kind`
  `stale_occupant`, detail naming the occupant and the waiting tasks) on it, the owner gets one note (prefix
  `scheduler invariant violated`), and the project is filled again, so the oldest waiting lane task starts. A running
  or gating occupant is no violation. A failed release or event write rolls back both and holds the project as any
  failed fill does; an unreadable slot, task, run or hold read is an error, never a verdict.
- Source: owner task fanin-1134. Test: `internal/sched/lane_invariant_test.go`,
  `internal/sched/branch_faults_test.go`. Mark: NEW.

**FX-6**
- Given: the waits-for graph of a project on each pass: a ready lane task that the full lane keeps back waits on each
  lane holder, a queued task waits on each open task of its `after`, and a ready task a hold keeps back waits on the
  hold's open fix task.
- When: the graph has a cycle.
- Then: `sched_invariant_violated` (attr `kind` `wait_cycle`, detail `wait cycle: c1 -> c2 -> c1`) is appended on the
  cycle's smallest task ID and the owner gets one note, once while the cycle stands; a cycle that clears and comes
  back is reported again. A cycle through a lane slot is healed by FX-5; a cycle of `after` edges or holds alone is
  reported, not changed, because only the owner drops a dependency or lifts a hold.
- Source: owner task fanin-1134. Test: `internal/sched/lane_invariant_test.go`, `internal/model/lane_slot_test.go`.
  Mark: NEW.
