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

**AU-3**
- For every routine class of a stuck question: the answer is the named option, the command runs, `auto_answered`
  carries class and cause, and a `pending` decision by `fanind` holds the question, its options, the option taken and
  `routine: <class>, <n> of <limit>`, all in one transaction. A failed command leaves the question open and stores no
  decision, as does a stale question. An overturn after the merge queues a follow-up task.
- The scheduler offers the stuck question of every routine class once `auto_answer_grace` has passed. After an
  `undecided` resume the next run's handover says, once, to take the blocked report's recommendation.
- A `blocker` question that recommends `Fix it in this PR` is answered once per blocker: the paused task is queued for a
  fresh run whose handover says to fix the blockers. The same blocker ID again, or no ID, is refused; a new ID is
  answered. A `parked` question takes its recommendation once per task: `Keep waiting` moves nothing, `Unpark` queues
  the fix task. A failed command leaves either open with no decision.
- A `blocker` question left from an earlier stop, on a task whose last stop's cause is not `blocker`, is refused: it
  stays open and no run starts.
- A `parked` question of a task with another open question (`secret`, `mockup`, `permission`, gated or any other), or
  stopped with an owner-only cause or `other`, is refused: both stay open and the task does not restart.
- Source: —. Test: `internal/owner/auto_decision_test.go`, `internal/owner/auto_blocker_test.go`,
  `internal/sched/auto_answer_test.go`, `internal/sched/auto_scope_shared_test.go`,
  `internal/sched/handover_autopilot_test.go`, `internal/owner/auto_test.go`. Mark: CHANGES (new).

**AU-4**
- A routine row whose question recommends another option than the row's is refused.
- Source: —. Test: `internal/owner/classify_test.go`. Mark: CHANGES (new).

**AU-5**
- Under the policy `ask`, `AutoAnswer` refuses a question of every stop cause with `policy ask`: it stays open, no
  decision and no `auto_refused` is written, also when the policy changed after the scheduler's offer. A worker's
  `fanin_decide` still records.
- Source: —. Test: `internal/owner/auto_decision_test.go`, `internal/sched/auto_answer_test.go`. Mark: CHANGES (new).

**AU-7**
- The counts of the per-task limits come from the task's events: a new owner service and scheduler over the same store
  refuse the same way. An unreadable event read is an error: nothing is answered and the question is unchanged.
- Source: —. Test: `internal/owner/limits_test.go`, `internal/sched/auto_answer_test.go`. Mark: CHANGES (new).

**AU-8**
- `answers_per_task` answers of a task, or a class's constant of answers of that class (`worker` per cause): the next
  stop is refused, the question stays open and names the limit, `auto_refused` has `limit=answers_per_task` or
  `limit=class`, and one high-priority note goes out.
- Source: —. Test: `internal/owner/limits_test.go`, `internal/sched/auto_answer_test.go`. Mark: CHANGES (new).

**AU-9**
- `resumes_per_task` resumes of a task: a further `resume` is refused the same way with `limit=resumes_per_task` and
  no run starts; a retry gate is not held by this limit.
- Source: —. Test: `internal/owner/limits_test.go`, `internal/sched/auto_answer_test.go`. Mark: CHANGES (new).

**AU-10**
- The newest self-help that started a run had the stop's cause: a `resume` is refused with `limit=same_cause`; a stop
  of another cause is answered.
- Source: —. Test: `internal/owner/limits_test.go`. Mark: CHANGES (new).

**AU-21**
- There is no `autonomy` config key, under `defaults` or a project: a written one is an unknown key, an error that
  names it, and the config does not load.
- Source: owner 2026-12-22 (one home per setting). Test: `internal/config/autonomy_test.go`. Mark: CHANGES (new).

**AU-22**
- `auto_answer` is a moved key: it loads whatever it holds, and a change of it is no change at a reload. `config
  validate`, `doctor`, the start and a reload say `the auto_answer entry of project <name> has no effect and can be
  deleted: the autonomy policy is kept in fanin ('fanin autonomy')` only once the take-over mark is stored and the
  value is `true` or the project has a stored policy; else they say it `still counts and must be kept`, also when the
  store does not read. `config effective` marks it `(no effect)`.
- At the first start fanind takes the entries over in one transaction: `false` becomes the project's policy `ask`,
  `true` `autopilot`, a `false` under `defaults` the global `ask`, one `autonomy_set` per row written, and a mark
  (`auto_answer_taken_over`). A stored policy stays, and `true` writes nothing over a global `ask`. With the mark, a
  start takes nothing and a reload never does.
- One value that is neither `true` nor `false` writes no row and no mark, records `auto_answer_rejected` and an error
  line naming the project, the value and the two ways out, and the start goes on.
- A project whose entry is not `true` and that has no stored policy of its own is treated as `ask`, before and after
  the take-over: also one added or renamed later.
- The scheduler answers by the stored policy in effect: under `ask`, or while it does not read, fanin offers no
  question.
- Source: owner 2026-12-22. Test: `internal/config/autonomy_test.go`, `internal/owner/autonomy_takeover_test.go`,
  `internal/sched/auto_answer_test.go`, `cmd/fanind/autonomy_takeover_test.go`, `cmd/fanin/moved_key_test.go`. Mark: CHANGES (new).

**AU-26**
- A mockup, plan or milestone question is never answered by fanin and its dependents stay queued, under either policy
  and with `merge.policy: auto`.
- Source: —. Test: `internal/sched/auto_answer_test.go`. Mark: CHANGES (new).

**AU-27**
- A release PR and a guard-loosening PR wait for the go under `autopilot`.
- Source: —. Test: `internal/sched/auto_answer_test.go`. Mark: CHANGES (new).

**AU-28**
- A paused project is never resumed by fanin except at the owner's own `resume_at`; a `stalled` question stays open.
- Source: —. Test: `internal/sched/auto_answer_test.go`. Mark: CHANGES (new).

**AU-23**
- A project's policy and limits are, key by key, its own row, else the global row, else the built-in value
  (`autopilot`, 4, 2, 10, 30); `GET /settings` gives them per project with `own`. `SetAutonomy` stores the named keys
  and logs `autonomy_set`; an unknown policy, a limit below 1 and a call that names nothing are
  `ErrInvalidSetting` and change nothing, and a project the config does not name is a 404.
  `ClearProjectAutonomy` makes the project follow the global value again. A project named `global` is a config
  error.
- Source: —. Test: `internal/owner/settings_test.go`, `internal/api/settings_test.go`, `cmd/fanin/autonomy_test.go`,
  `internal/config/reserved_name_test.go`. Mark: CHANGES (new).

**AU-24**
- The queue token is refused (401) on every change of the autonomy settings, and a worker's `fanin autonomy` and
  `fanin away` commands are denied.
- Source: —. Test: `internal/api/settings_test.go`, `internal/sched/deny_test.go`. Mark: CHANGES (new).

**AU-25**
- An unreadable setting is an error naming scope and key: the read gives no values, and `AutoAnswer` leaves the
  question open. No default stands in.
- Source: —. Test: `internal/owner/settings_test.go`, `internal/api/settings_test.go`,
  `internal/sched/auto_answer_test.go`. Mark: CHANGES (new).

**AU-29**
- A task with a high-impact label: no answer of any class, `fanin_decide` refused.
- Source: —. Test: `internal/owner/classify_test.go`, `internal/decide/decide_test.go`. Mark: CHANGES (new).

**AU-31**
- `scope`: a scope question whose paths fail the path part of the SC-4 rule (a guard path, a forge workflow
  directory or another protected file, a glob, no path) or that names a `scope_shared_paths` file (SC-35) is of class
  `guard` and waits.
- Source: —. Test: `internal/owner/classify_test.go`, `internal/owner/auto_blocker_test.go`,
  `internal/sched/auto_scope_shared_test.go`. Mark: CHANGES (new).

**AU-32**
- `blocker`: a question that recommends `Accept as it is` is refused: it stays open and no command runs.
- Source: —. Test: `internal/owner/classify_test.go`, `internal/owner/auto_blocker_test.go`. Mark: CHANGES (new).

**AU-33**
- A `failed` task with another cause than `worker` or `transient`, such as `env`, waits; one with either of these
  causes is resumed and `auto_answered` recorded, when its question recommends `resume`.
- Source: —. Test: `internal/owner/classify_test.go`, `internal/owner/auto_test.go`,
  `internal/sched/auto_answer_test.go`. Mark: CHANGES (new).

**AU-40**
- `auto_answers` and `auto_refusals` count the `auto_answered` and `auto_refused` events of a window, by project and
  class; `auto_refusals` also by limit, where a refusal that hit none is `none`. `owner_wait` is the mean seconds a
  real question waited until someone other than fanin answered it, by project and class.
- A wait is that of the question answered, also when an older one of the task is still open.
- fanind's refusal of a scope question by a widening rule (SC-46) is not in `auto_refusals`: its scope rules decide it.
- Class and limit come from the typed attrs, never from the detail; an event without them counts under `other`.
  `question_asked` carries the stop class of the question and `question_answered` repeats it.
- An update and a rebuild of the stats give the same values; a failed event read is an error, never a zero.
- Source: —. Test: `internal/model/stats_autonomy_test.go`, `internal/store/stats_autonomy_test.go`,
  `internal/api/stats_autonomy_test.go`, `cmd/fanind/stop_class_test.go`. Mark: CHANGES (new).
