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

**AU-2**
- For every owner-only class, under autopilot, with every limit unused: `AutoAnswer` is `ErrAutoRefused`, the
  question stays open, no command runs and `auto_refused` names the class. One row per class key and per detector of
  the [class table](../spec/autopilot.md#classes).
- Source: —. Test: `internal/owner/classify_test.go`. Mark: CHANGES (new).

**AU-4**
- A routine row whose question recommends another option than the row's is refused.
- Source: —. Test: `internal/owner/classify_test.go`. Mark: CHANGES (new).

**AU-29**
- A task with a high-impact label: no answer of any class, `fanin_decide` refused.
- Source: —. Test: `internal/owner/classify_test.go`, `internal/decide/decide_test.go`. Mark: CHANGES (new).

**AU-21**
- A project's config states `autonomy.policy` (`autopilot` or `ask`) and `autonomy.limits`; a missing key takes
  `defaults`, then the built-in value. An unknown policy, a limit below 1 and an unknown key are errors naming key,
  value and fix.
- Source: —. Test: `internal/config/autonomy_test.go`. Mark: CHANGES (new).

**AU-22**
- `auto_answer: false` reads as `ask`, `true` changes nothing, and `config validate` warns and names
  `autonomy.policy`. A written value that contradicts `autonomy.policy` is an error. A changed policy is one live
  change at a reload.
- Source: —. Test: `internal/config/autonomy_test.go`, `internal/config/diff_test.go`. Mark: CHANGES (new).

**AU-31**
- `scope`: a scope question whose paths fail the path part of the SC-4 rule (a guard path, a forge workflow
  directory or another protected file, a glob, no path) is of class `guard` and waits.
- Source: —. Test: `internal/owner/classify_test.go`. Mark: CHANGES (new).

**AU-32**
- `blocker`: a question that recommends `Accept as it is` is refused.
- Source: —. Test: `internal/owner/classify_test.go`. Mark: CHANGES (new).

**AU-33**
- A `failed` task with another cause than `worker` or `transient` waits; one with the cause `transient` is resumed
  and `auto_answered` recorded.
- Source: —. Test: `internal/owner/classify_test.go`, `internal/owner/auto_test.go`. Mark: CHANGES (new).
