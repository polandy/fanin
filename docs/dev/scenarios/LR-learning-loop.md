## Learning loop

A red cause that keeps coming back in one project becomes one learn task through the normal gate
([learn](../spec/learn.md), [ADR-0020](../adr/0020-learning-loop.md), [config](../spec/config.md)).

**LR-1**
- Given: a project with `learn.allowed_paths` (or `learn.enabled: true`), `learn.threshold` (default `10`) and the
  lessons window.
- Then:
  - After a red gate verdict of cause `c`, fanind counts the distinct tasks with a red of `c` in the project within the window; at the
    threshold it creates one task `learn: prevent recurring <c> reds`, shape `pr`, high priority, label `learn`,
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
  list them newest first with cause, state, PR, the reds of the cause counted when they were queued (not the tasks),
  the reds of the cause since the merge
  (at most one window; none before the merge) and the verdict of LR-11 (none before it). An unreadable store is a 500, never an empty list; a failed read stays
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

**LR-11**
- Given: a merged learn task of cause `c`, `learn.min_tasks` (default `5`), `learn.min_drop` (default `50`) and the
  row's window.
- Then:
  - Nothing is judged before a full window has passed since the merge.
  - The rate is the reds of `c` per task created in the project (learn tasks excluded), before (the window up to the
    merge) and after (from the merge on). With fewer than `learn.min_tasks` tasks after the merge the verdict is
    `inconclusive`, judged again one window later, at most 3 evaluations in all, then final. Else it is `effective`
    when the rate after is at most `100 - min_drop` percent of the rate before, otherwise `ineffective`.
  - The verdict is recorded once and shown by the stats API, `fanin stats learn` and the Learning card.
  - Learning off judges no fix; an unreadable store judges again next pass.
- Test: `internal/learn/eval_test.go`, `internal/sched/learn_eval_test.go`, `internal/store/learn_task_test.go`,
  `internal/config/learn_test.go`. Mark: NEW.

**LR-12**
- Given: an `ineffective` learn fix of cause `c`.
- Then: in the same transaction as the verdict fanind queues one learn task of kind `follow_up` (same gate, shape,
  `allowed_paths` and rules) whose text names the first fix (task, PR, merge commit), the rates before and after, and
  asks to replace it with a mechanical check or to remove the rule that did not help. While a learn task of `c` is
  open, or `learn.allowed_paths` is empty, nothing is queued and the verdict waits for the next pass.
- Test: `internal/learn/eval_test.go` (golden `followup.golden`), `internal/sched/learn_eval_test.go`. Mark: NEW.

**LR-13**
- Given: a merged follow-up that is `ineffective` too.
- Then: fanind queues one task of kind `revert` that reverts the instruction changes of both fixes and keeps only
  mechanical checks; the owner gets a note and no question. An `ineffective` revert queues nothing.
- Test: `internal/learn/eval_test.go` (golden `revert.golden`), `internal/sched/learn_eval_test.go`. Mark: NEW.

**LR-14**
- Given: lessons memory entries and `lessons.memory_chars` > 0.
- Then: each entry is judged from its merge time and cause as in LR-11: `ineffective` removes it from the memory (logged
  with the reason), `effective` marks it judged, `inconclusive` keeps it and counts the evaluation; nothing is judged
  before its window has passed or while the memory is off.
- Test: `internal/sched/learn_eval_test.go`. Mark: NEW.

**LR-15**
- Given: a project with learning on, `learn.allowed_paths` and `learn.curate_after` (default `5`).
- Then: once that many learn tasks merged since the creation of the newest curate task (all of them before the first),
  the reconcile pass queues one task `learn: curate the learned project instructions`, shape `pr`, labels `learn` and
  `curate`, `allowed_paths` from `learn.allowed_paths`. Without `allowed_paths` nothing is queued; an unreadable store
  or checkout queues nothing and the next pass checks again.
- Test: `internal/learn/curate_test.go`, `internal/sched/learn_curate_test.go`, `internal/config/learn_test.go`.
  Mark: NEW.

**LR-16**
- Given: `learn.instruction_budget` set.
- Then: when the Markdown files under `learn.allowed_paths` hold more characters than the budget and at least one learn
  task merged since the last curate task, a curate task is queued; at the budget, or without a new merge, nothing.
  Unset means no budget trigger.
- Test: `internal/learn/curate_test.go`, `internal/sched/learn_curate_test.go`. Mark: NEW.

**LR-17**
- Given: a curate task that has not ended.
- Then: no second curate task is queued, whatever the triggers say. After it ends, the next one counts the merges from
  its creation on and lists only those.
- Test: `internal/sched/learn_curate_test.go`, `internal/store/learn_task_test.go`. Mark: NEW.

**LR-18**
- Given: a curate task is queued.
- Then: its text names the trigger, lists each learn merge since the last curate task (task, PR, kind, cause, merge
  commit, verdict) and the lessons memory with entry ids as fenced, redacted data, and asks to merge duplicate rules,
  replace prose by checks, remove a learned rule only when a check enforces it or its learn task was `ineffective`,
  leave lines no learn task added (the `Learned-Cause` trailer history) untouched, and list every removed rule with
  its reason in the PR body.
- Test: `internal/learn/curate_test.go` (golden `curate.golden`), `internal/sched/learn_curate_test.go`. Mark: NEW.

**LR-19**
- Given: a merged curate PR whose body has a `## Folded lessons` section and the lessons memory on.
- Then: fanind drops the listed entries of the project after the merge; unknown or repeated ids are skipped, the
  section of any other task's PR is ignored, and an unreadable task, memory or removal drops nothing.
- Test: `internal/learn/curate_test.go`, `internal/sched/learn_curate_test.go`. Mark: NEW.

**LR-20**
- Given: a curate task.
- Then: its `allowed_paths` are `learn.allowed_paths`, so a PR that touches a forge workflow or a CI guard path is
  outside its scope and red by `fanin/scope`.
- Test: `internal/sched/learn_curate_test.go` (`TestCurateScope`). Mark: NEW.

**LR-21**
- Given: `review_finding` events of a project and a review of one of its PRs.
- Then: the prompt lists the 40 keys with the most distinct tasks of the last 28 days under "Known rule keys of this
  project; reuse one when it fits, write a new key only for a new rule", one per line with the layer of its newest
  finding, ties by key, at most 2000 bytes cut by whole lines.
- Test: `internal/store/rulekeys_test.go`, `internal/review/rulekey_test.go` (`TestLRKnownKeysBlock`),
  `cmd/fanind/review_rulekeys_test.go`. Mark: NEW.

**LR-22**
- Given: no finding in the window, or a store whose findings cannot be read.
- Then: the prompt has no key block; the unreadable store logs a warning and the review runs.
- Test: `cmd/fanind/review_rulekeys_test.go` (`TestLRKnownKeysAbsent`), `internal/review/rulekey_test.go`. Mark: NEW.

**LR-23**
- Given: a new finding with any rule text.
- Then: its key is lowercase, each run outside `a-z0-9` is `-`, outer `-` are trimmed, it is at most 40 bytes without a
  trailing `-`, and an empty key is `unkeyed`; stored events keep their keys.
- Test: `internal/review/rulekey_test.go` (`TestLRRuleKeyNormalise`). Mark: NEW.

**LR-24**
- Given: a PR whose open task carries the label `learn` (a learn task or a curate task, with or without a learn row),
  and `learn.allowed_paths` entries.
- Then: config refuses an entry that reaches `Makefile`, `.golangci*`, `.claude/settings*.json`, `.claude/hooks/`,
  `.claude/skills/pr-review/`, `.claude/overlay/pr-review.md` or `shared/claude/`, naming entry and guarded path, and
  `.claude/skills/` as a whole, while `.claude/skills/<skill>/` passes. The gate turns the PR RED with cause
  `learn_modifies_code` (gate reason `learn_modifies_code`, red cause `other`) naming each file that is modified,
  renamed or deleted and does not end in `.md`, a rename judged by its old and new path; added files and edited
  Markdown pass, a PR without the label is not checked, and an unreadable file list or label is an error. The learn
  task text says to add a new check file and never edit an existing script, test or config.
- Test: `internal/gate/learn_code_test.go`, `internal/config/learn_test.go`, `internal/store/learn_task_test.go`
  (`TestLR24PRLearnLabelled`), `cmd/fanind/required_test.go` (`TestForgesLearnPR`), `internal/sched/learn_task_test.go`
  (`TestLR24GateReason`), `internal/learn/task_test.go` (`TestLR3TextGolden`). Mark: NEW.

**LR-25**
- Given: several causes over the threshold, or `learn.max_open` learn tasks open.
- Then: the cause with the most tasks is queued, a tie taking the key that sorts first. At the cap nothing is queued,
  a curate task included, and `limit_open` is logged once per cause and day.
- Test: `internal/sched/learn_limits_test.go` (`TestLR25OpenCap`), `internal/config/learn_test.go`. Mark: NEW.

**LR-26**
- Given: `learn.max_per_week` learn tasks created in the last 7 days.
- Then: the next is refused with `limit_week`; a follow-up waits, its fix stays unjudged.
- Test: `internal/sched/learn_limits_test.go`, `internal/store/learn_limits_test.go`. Mark: NEW.

**LR-27**
- Given: the billable tokens of learn tasks' runs ended in the last 7 days.
- Then: at or over `learn.max_tokens_per_week` nothing is queued (`limit_tokens`); an unreadable sum queues nothing and
  is an error.
- Test: `internal/sched/learn_limits_test.go` (`TestLR27TokenCap`). Mark: NEW.

**LR-28**
- Given: the two newest ended fix or follow-up tasks of the project are failed, canceled or `ineffective`.
- Then: nothing is queued for 4 windows from the later end and the owner gets one note; a revert is still queued, and
  its merge writes one note.
- Test: `internal/sched/learn_limits_test.go` (`TestLR28Breaker`), `internal/store/learn_limits_test.go`. Mark: NEW.

**LR-29**
- Given: reds or workarounds of tasks labelled `learn`, or workaround events naming no task.
- Then: they count in no trigger, no evidence and neither side of a rate.
- Test: `internal/sched/learn_limits_test.go`, `internal/store/learn_limits_test.go`. Mark: NEW.

**LR-30**
- Given: a learn, follow-up, revert or curate task.
- Then: it is created with priority high, which only orders the queue: a task labelled `learn`, a revert included,
  waits at the parked ceiling (`max_parked_prs`) and on a soft-full host like an ordinary task. The owner's expedite
  and start now still pass. Its high counts as normal in a clash (CH-32), and is not handed to a replacement
  (OA-63). Its run still counts as a priority start on its host; fanind's scope replacement (SC-15) still leaves a high
  learn task to the owner.
- Test: `internal/sched/learn_limits_test.go` (`TestLR30Priority`, `TestLR30NoStartPassOnASoftFullHost`,
  `TestLR30ALearnPRYieldsAClash`), `internal/model/pileup_test.go`, `internal/store/inherit_test.go`,
  `internal/store/hostruns_test.go`. Mark: NEW.

**LR-31**
- Given: reds or owner workarounds of one cause.
- Then: the counter is the number of distinct tasks in the counted range (threshold default 10): five reds of one task
  queue nothing, ten tasks queue one learn task.
- Test: `internal/sched/learn_limits_test.go` (`TestLR31DistinctTasks`). Mark: NEW.
