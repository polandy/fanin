## 56. Red-cause lessons

Recent red gate verdicts of a project, classified into stable cause keys and fed back into the worker prompt as a
short checklist ([prompt](../spec/prompt.md#lessons), [stats](../spec/stats.md#stats-api-metrics-m07),
[config](../spec/config.md)); and the lessons memory: what the worker that fixed a red wrote down in its PR, kept per
project and fed to the next workers ([prompt](../spec/prompt.md#lessons-memory),
[stats](../spec/stats.md#lessons-memory-rc-14)).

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

**RC-7**
- Given: a red CI gate that sends `nudge-fix`.
- Then:
  - The nudge asks the worker, after the fix, to add or update a `## Lessons` section in the PR description: one
    entry per fix round, at most 3, each field one line of at most 300 characters: `cause` (one of the lesson keys),
    `rule` (one imperative sentence), `why`, `check` (a command or lint rule, or `none`), and optionally `trigger`,
    `bad` and `good` (at most 3 lines each).
  - The format the nudge shows parses with `learn.Parse`.
  - A stored entry keeps every field and its provenance (task, PR, merge time, hits).
- Test: `internal/prompt/lessons_test.go`, `internal/store/learn_test.go`. Mark: NEW.

**RC-8**
- Given: a merged PR whose body has a `## Lessons` section.
- Then:
  - fanind reads the PR after recording the merge and stores each well-formed entry in the project's lessons memory
    with task, PR and merge time; only the structured fields, never a log or verdict text.
  - An entry with an unknown cause key (`infra`, `other` or none), an unknown or repeated field, a missing `cause`,
    `rule` or `check`, a second line of a one-line field or a one-line field over 300 characters is dropped; entries
    past the third are dropped too; each is counted as `malformed`. An example over 3 lines or 300 characters a line
    is cut, not dropped; an entry without examples is valid.
  - An unreadable PR or store learns nothing and never changes the merge.
- Test: `internal/learn/parse_test.go`, `internal/learn/memory_test.go`, `internal/sched/learn_test.go`. Mark: NEW.

**RC-9**
- Given: a lesson of the same cause whose rule is equivalent to a stored one (word sets without stop words share at
  least 75%).
- Then: the stored entry gets one more hit, the new last-hit time and its empty fields filled; its provenance stays,
  and no second entry is added. The same rule under another cause is a new entry.
- Test: `internal/learn/memory_test.go`, `internal/store/learn_test.go`. Mark: NEW.

**RC-10**
- Given: a lesson whose field carries a secret or an instruction to ignore rules, change permissions, push, fetch a
  URL, touch secrets, or loosen tests, coverage, lint, CI or guards.
- Then: every field passes `forge.Redact` and the injection scan; a match in any field rejects the whole entry, which
  is counted as `rejected` and never stored. The shipped red-cause lines pass the scan.
- Test: `internal/learn/scan_test.go`, `internal/learn/memory_test.go`. Mark: NEW.

**RC-11**
- Given: `lessons.memory_chars` (default `1500`, `0` turns the memory off, at most `16000`).
- Then: after each merge's lessons, while the rendered entries of the project are over the budget, the entry with the
  fewest hits, then the oldest merge, then the lowest id is evicted and counted as `evicted`. With `0` nothing is
  learned or rendered.
- Test: `internal/learn/memory_test.go`, `internal/config/lessons_test.go`, `internal/sched/learn_test.go`.
  Mark: NEW.

**RC-12**
- Given: a project with a lessons memory.
- Then:
  - Every new PR worker prompt and every `nudge-fix` render it in one section right after the red-cause checklist:
    the heading, one entry per lesson most-hit first with its cause, rule, hits and source and an indented line per
    field, then the line `Before pushing, check your diff against these lessons; when a check message matches a
    lesson's trigger, apply its good example.`
  - No entries, `memory_chars: 0` or an unreadable store render no section.
  - A PR without the section merges unchanged and changes no memory.
- Test: `internal/prompt/lessons_test.go`, `internal/learn/render_test.go`, `internal/learn/memory_test.go`,
  `internal/sched/learn_test.go`. Mark: NEW.

**RC-13**
- Given: the owner removes an entry: `fanin lessons rm <project> <id>` or `DELETE /api/v1/lessons/{project}/{id}`.
- Then: the entry is gone and no later prompt carries it; an unknown entry is a 404 (the CLI exits 1), a bad id a
  400 (a usage error).
- Test: `cmd/fanin/cmd_lessons_test.go`, `internal/api/lessons_route_test.go`, `internal/store/learn_test.go`.
  Mark: NEW.

**RC-14**
- Given: `fanin lessons`, `fanin stats lessons`, `GET /api/v1/stats/lessons` or the Stats view, or a learn task of a
  cause.
- Then:
  - Each project's memory is listed with every field, its provenance, its size in characters and the counts of
    `added`, `strengthened`, `malformed`, `rejected` and `evicted`; an unreadable store is a 500, never an empty list,
    and in the web UI the failure stays inside the Lessons memory card.
  - `learn.Evidence` renders the stored entries of one cause, redacted and fenced, for the evidence of a learn task of
    that cause; a cause without entries renders nothing.
- Test: `internal/api/lessons_route_test.go`, `cmd/fanin/cmd_lessons_test.go`, `internal/learn/render_test.go`,
  `internal/api/renderfixture/fixture_test.go`, `scripts/render/stats.test.js`. Mark: NEW.
