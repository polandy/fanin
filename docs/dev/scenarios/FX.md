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
