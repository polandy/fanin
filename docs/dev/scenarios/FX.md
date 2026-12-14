## 57. Fix admission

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
