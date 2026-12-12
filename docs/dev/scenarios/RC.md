## 54. Red-cause lessons

Recent red gate verdicts of a project, classified into stable cause keys and fed back into the worker prompt as a
short checklist ([prompt](../spec/prompt.md#lessons), [stats](../spec/stats.md#stats-api-metrics-m07),
[config](../spec/config.md)).

**RC-1**
- Given: a red gate verdict.
- Then:
  - Its `gate_verdict` event carries the attr `red_cause`, one of `lint`, `test`, `coverage`, `scope`,
    `commit-order`, `screenshots`, `e2e`, `conflict`, `review`, `verify`, `infra` or `other`, classified from the
    gate reason, the failed check names and the verdict text (red key and summary).
  - A conflict or behind PR is `conflict`, a review red `review`, a failed verify run `verify`, checks that never
    started or timed out `infra`, a closed PR or guarded path `other`. A CI red is `infra` when its text names a
    cancelled run, a rate limit, a lost runner or a network failure; else the first rule that matches a check name,
    then the failing step text, in the order commit-order, screenshots, scope, coverage, lint, e2e, test; else `other`.
  - An older red verdict without the attr gets its key derived on read, the same way.
- Test: `internal/model/redcause_test.go`, `internal/sched/attrs_test.go`, `internal/store/redcause_test.go`. Mark: NEW.

**RC-2**
- Given: a project with `lessons.window` (default `168h`) and `lessons.max` (default `5`, `0` turns it off).
- Then:
  - The red verdicts of the project inside the window are counted per cause, most frequent first, then by key.
  - The checklist names the first `max` causes that are lessons; older verdicts and other projects' do not count.
- Test: `internal/store/redcause_test.go`, `internal/prompt/lessons_test.go`, `internal/config/lessons_test.go`,
  `internal/model/redcause_test.go`. Mark: NEW.

**RC-3**
- Given: a cause on the checklist.
- Then:
  - Its line is the shipped template `internal/prompt/templates/lessons/<cause>.md`: one imperative rule with one
    clause of why and the command to run where one exists; no task ids, PR numbers or dates.
  - `lessons.lines.<cause>` in the project config replaces it; a line for `infra`, `other` or an unknown key, an empty
    or multi-line one, or one over 200 characters is a config error.
- Test: `internal/prompt/lessons_test.go`, `internal/config/lessons_test.go`. Mark: NEW.

**RC-4**
- Given: red verdicts with cause `infra` or `other`, or a verdict text that reads like an instruction.
- Then:
  - `infra` and `other` are counted in the stats but never named in the checklist; a history of only `infra` reds
    renders no section.
  - Neither the verdict text nor the CI log text is ever rendered into a prompt by the checklist: only the template
    or override line of the cause.
- Test: `internal/prompt/lessons_test.go`, `internal/sched/lessons_test.go`, `internal/model/redcause_test.go`.
  Mark: NEW.

**RC-5**
- Given: a new PR worker prompt or a `nudge-fix`.
- Then:
  - With lessons, the prompt ends its standing blocks with one section, `Recent red causes in this project — check
    before done_pr:` (the fix nudge: `— check before you push:`, as red-PR nudges never name `done_pr`), one line per
    cause: `- <cause> (red <n>x): <rule>`.
  - The section holds at most 8 lines, each rule at most 200 runes, at most 1600 bytes.
  - No red history, `lessons.max: 0` or an unreadable store: no section; the prompt is sent as before.
- Test: `internal/prompt/lessons_test.go`, `internal/sched/lessons_test.go`. Mark: NEW.

**RC-6**
- Given: the stats API or `fanin stats breakdown`.
- Then: the measure `red_causes` counts the red verdicts in the range, `infra` included; `by=kind` counts them per
  cause, `by=project` per project; the drill-down lists the tasks behind it.
- Test: `internal/model/stats_redcause_test.go`, `internal/api/stats_interventions_test.go`. Mark: NEW.
