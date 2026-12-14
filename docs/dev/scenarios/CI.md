## 45. CI run statistics

**CI-1**
- Every completed check the gate reads on a PR head (success, failure or cancelled; not pending, skipped,
  expected or one of fanin's own `fanin/review` and `fanin/verify`) is stored once as a `ci_runs` row: project, task, PR, head, check name, conclusion,
  start, finish, duration, branch kind `pr`, reason. The head (project, task, PR, branch) and the check name are
  stored once in `ci_heads` and `ci_checks`, conclusion and reason as `internal/model` codes. The gate makes no extra forge call and nothing of a log is stored.
  A re-read of the same check run adds no row; a re-run of the check (new finish time) adds one.
- Source: —. Test: `internal/store/ci_test.go`, `internal/sched/ci_test.go`.
  Mark: CHANGES (metrics M05).

**CI-2**
- A red run's `reason` is `test`, `lint`, `build`, `spec_guard`, `infra`, `timeout` or `other`, from the check name
  by an ordered default table; a cancelled run is `timeout`; a green run has none.
- Source: —. Test: `internal/model/ci_test.go`. Mark: CHANGES (metrics M05).

**CI-3**
- A flake is a green run of a check on a head where the same check ran red before, with no new commit between.
  The green row is marked `flake`. A red run on one head and a green one on a new head is no flake.
- Source: —. Test: `internal/store/ci_test.go`. Mark: CHANGES (metrics M05).

**CI-4**
- A revert is a PR whose title is `Revert "<title> (#N)"` where PR #N merged in the project within 24 hours before
  the revert PR was first seen. It is stored once per revert PR, tied to the merged task.
- Source: —. Test: `internal/store/ci_test.go`. Mark: CHANGES (metrics M05).

**CI-5**
- When a new observation is stored, single runs that finished before the UTC midnight 30 days back are folded into
  per-day counts (`ci_daily`: runs, flakes and duration sum per project, check, conclusion and reason) and deleted;
  the counts equal a count of the folded runs, history across the fold has no gap and no double count, and a folded
  run read again is not stored again. Daily counts and reverts older than 400 days are deleted by the daily retention
  pass; a failed prune is logged and retried after an hour and fails no step. A fold that fails rolls back with the
  observation. Migration 0088 moves the old rows in batches and checks the row count. A forge
  read that failed stores nothing. A store write that fails is logged and never changes the gate verdict.
- Source: —; fold owner task fanin-748. Test: `internal/store/ci_test.go`, `internal/store/cifold_test.go`,
  `internal/sched/ci_test.go`. Mark: CHANGES (metrics M05).
