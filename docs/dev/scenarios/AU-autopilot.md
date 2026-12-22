## Autopilot

The requirements of the [autopilot spec](../spec/autopilot.md) that are implemented.

**AU-1**
- Every stop has a cause (`model.StopCause`): a move into `paused`, `needs_owner` or `failed` names it, the stuck
  question takes it from that move, and a question without one is refused by the store. An unknown stored cause is
  an error. A stop whose cause is `other` is the owner's: fanin does not answer it.
- Source: —. Test: `internal/model/stopcause_test.go`, `internal/store/stop_cause_test.go`,
  `internal/owner/stop_cause_test.go`, `internal/sched/stopcause_lint_test.go`,
  `internal/sched/ask_retryable_test.go`, `internal/sched/plan_test.go`, `internal/shadow/apply_test.go`,
  `internal/ask/ask_test.go`. Mark: CHANGES (new).
