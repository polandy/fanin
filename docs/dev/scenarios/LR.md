## 57. Learning loop

A red cause that keeps coming back in one project becomes one learn task through the normal gate
([learn](../spec/learn.md), [ADR-0020](../adr/0020-learning-loop.md), [config](../spec/config.md)).

**LR-1**
- Given: a project with `learn.allowed_paths` (or `learn.enabled: true`), `learn.threshold` (default `5`) and the
  lessons window.
- Then:
  - After a red gate verdict of cause `c`, fanind counts the reds of `c` in the project within the window; at the
    threshold it creates one task `learn: prevent recurring <c> reds`, shape `pr`, normal priority, label `learn`,
    `allowed_paths` from `learn.allowed_paths`, and its learn row (cause, count, threshold, window).
  - Learning is off without `learn.allowed_paths` and `learn.enabled`; `enabled: false` turns it off; `infra` and
    `other` never learn; below the threshold nothing is queued. An unreadable store queues nothing.
- Test: `internal/config/learn_test.go`, `internal/sched/learn_task_test.go`, `internal/store/learn_task_test.go`,
  `internal/learn/task_test.go`. Mark: NEW.

**LR-2**
- Given: a learn task of the project and cause.
- Then: while it has not ended (a `backlog` one included) no second one is queued; after it merged, or ended without a
  merge, no new one is queued within the window (cooldown).
- Test: `internal/learn/task_test.go`, `internal/sched/learn_task_test.go`. Mark: NEW.

**LR-3**
- Given: a learn task.
- Then: its text is the template `internal/learn/task.md` (golden `internal/learn/testdata/task.golden`) with the
  cause, count, window, threshold and allowed paths; it asks for a mechanical check before prose, forbids loosening a
  guard, workflow, coverage ratchet or branch protection and touching secrets (a `blocked` report instead), limits
  edits of owner-written instructions, carries the writing rules (general rule plus why; no task ids, PR numbers,
  dates or quoted logs; strengthen in place; no restating; no environment failure as a rule) and the `## Learned`
  section with `Expected effect:` and the `Learned-Cause` trailer.
- Test: `internal/learn/task_test.go`. Mark: NEW.

**LR-4**
- Given: the red verdicts behind a learn task.
- Then: the newest `learn.evidence` of the cause are quoted one line each, `- task <id>, PR #<n>: <excerpt>`, inside a
  fenced block introduced as data, not instructions; each excerpt passes `forge.Redact`, is one line of at most 300
  runes, and one that still looks like a secret (a private key block, a long token mixing upper case, lower case and
  digits) is dropped and counted. No excerpt can close the fence. With the lessons memory on, the stored lessons of
  the cause follow in their own fenced, redacted block (RC-14); lessons of other causes and a memory turned off add
  nothing.
- Test: `internal/learn/task_test.go`, `internal/store/learn_task_test.go`, `internal/sched/learn_task_test.go`. Mark: NEW.

**LR-5**
- Given: the PR of a learn task merges.
- Then: its learn row records the merged head and the merge time in the merge's transaction; the counter of the
  cause starts after the merge, and the reds of the cause before it no longer count.
- Test: `internal/sched/learn_task_test.go`, `internal/store/learn_task_test.go`, `internal/learn/task_test.go`. Mark: NEW.

**LR-6**
- Given: `learn.enabled: true` without `learn.allowed_paths` and a cause at the threshold.
- Then: the learn task is created in `backlog`, never dispatched, and one owner question of kind `learn` (an
  acknowledgement) names `learn.allowed_paths` and the project file. Once the paths are set, the next red of the cause
  gives the backlog task the paths, queues it and closes the question.
- Test: `internal/sched/learn_task_test.go`, `internal/config/learn_test.go`. Mark: NEW.

**LR-7**
- Given: `learn.allowed_paths`.
- Then: an entry that is no scope path, or that reaches a forge workflow directory, `scripts/check-*`,
  `quality.guard_paths` or `secrets/` (a glob over them included), is a config error naming the entry; so a learn PR
  that touches such a file is outside its scope.
- Test: `internal/config/learn_test.go`. Mark: NEW.

**LR-8**
- Given: the PR of an open learn task.
- Then: once CI is not red the gate reads its body; without a `## Learned` heading, an `Expected effect:` line under it
  naming the cause, or the trailer `Learned-Cause: <cause>` as the last paragraph it is RED with cause `learned`
  (reason `learned_section`, red cause `other`) and the worker gets a fix nudge naming what is missing; an unreadable
  body is an error, never a verdict. The squash merge copies the trailer into the merge commit.
- Test: `internal/gate/learned_test.go`, `internal/learn/task_test.go`, `cmd/fanind/required_test.go`,
  `internal/sched/learn_task_test.go`. Mark: NEW.

**LR-9**
- Given: learn tasks.
- Then: `GET /api/v1/stats/learn[?project=p]`, `fanin stats learn [--project p]` and the Stats view's Learning card
  list them newest first with cause, state, PR, the count that queued them and the reds of the cause since the merge
  (at most one window; none before the merge). An unreadable store is a 500, never an empty list; a failed read stays
  inside the card.
- Test: `internal/api/stats_learn_test.go`, `cmd/fanin/cmd_stats_learn_test.go`, `internal/store/learn_task_test.go`,
  `internal/api/renderfixture/fixture_test.go`, `scripts/render/stats.test.js`. Mark: NEW.

**LR-10**
- Given: learning is on and an owner workaround kind `k` (`hold_add`, `task_resume`, ...) was logged as
  `owner_intervened` events of the project.
- Then: after each such event fanind runs the same learn trigger with the kind key as the cause: the same
  `learn.threshold`, window, open/cooldown rule and counter restart; at the threshold it queues one learn task
  `learn: automate the recurring owner workaround <k>` whose text lists the newest `learn.evidence` interventions
  (task id, time, command) and asks for a structural change so fanind does it itself. A kind below the threshold
  queues nothing; a second pass while that task is open or cooling down adds none; the PR passes the `learned` check
  of LR-8 with `Learned-Cause: <k>`. An unreadable event read is logged and queues nothing.
- Test: `internal/sched/learn_intervention_test.go`, `internal/learn/task_test.go`, `internal/store/learn_task_test.go`.
  Mark: NEW.
