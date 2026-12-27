## Quality ladder

Every quality requirement moves as far down as it can: compiler, deterministic checks, verification, review skills,
the human ([spec](spec/quality.md)). The block is `quality`; fanin runs no check itself.

**QL-1**
- Given: a project with and without `quality`; the block may leave `mirror` out (QL-41).
- Then: without it the project is unchanged (no `Quality`); with it, `promote_after` defaults to 2 and
  `auto_task_limit` to 3, from the embedded schema.
- Source: issue Q-01. Test: `internal/config/quality_test.go`. Mark: CHANGES (new).

**QL-2**
- Given: an unknown key, a block with neither `mirror` nor a non-empty `guard_paths`, an empty `mirror`, an unknown `preset` or `nightly` value, a bad `report` name, a
  `promote_after` or `auto_task_limit` below 1, a duplicate glob, or `quality` under `defaults`.
- Then: the load fails with the file and the pointer.
- Source: issue Q-01. Test: `internal/config/quality_test.go`. Mark: CHANGES (new).

**QL-3**
- `fanin config effective` prints `quality` with its defaults for a project that sets it, and nothing for one that
  does not.
- Source: issue Q-01. Test: `internal/config/quality_test.go`. Mark: CHANGES (new).

**QL-4**
- Given: a project with `quality.mirror`.
- Then: the push hook (the verify tier, also behind `fanin_verify`) runs it as one step `mirror` instead of the
  `verify` steps; a red or unreadable run denies the push. The worker prompt names it. Without `quality` or
  without `mirror` both stay as before.
- Source: issue Q-01, Q-02. Test: `internal/verify/verify_test.go`, `internal/prompt/worker_test.go`,
  `internal/sched/dispatch_test.go`. Mark: CHANGES (new).

**QL-5**
- Given: `quality.report` names a CI artifact.
- Then: fanin reads `quality-report.json` from the head's artifact; a missing or unparsable report is an error, never
  a pass.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-6**
- Given: a PR that loosens a file matching `quality.guard_paths`.
- Then: the gate is RED with cause `owner` and a reason naming each file, the kind of loosening and the line, even
  when every check is green; the owner's go for that PR releases it. The task then waits in `gating` as ready for
  go with one owner question (MG-15), never in `needs_owner`. A tightening diff stays green. An unreadable
  file list or diff is an error, never a pass. A guarded suppression list (`*suppressions.json`) is judged by its
  content at the merge base and the head: one that only shrinks stays green, a new entry or a higher count is RED and
  named with both counts, a list that does not parse exactly, is no regular file (a symlink) or shows no file mode in
  the diff (a pure rename) is ambiguous, and a failed read is an error. Which of these REDs the second guard check may
  clear: QL-55.
- Source: issue Q-01, Q-09, task fanin-1237. Test: `internal/loosen/loosen_test.go`,
  `internal/loosen/suppressions_test.go`, `internal/gate/guard_test.go`,
  `internal/forge/diff_test.go`, `internal/forge/github/read_test.go`, `internal/forge/github/mergebase_test.go`,
  `internal/forge/gitea/read_test.go`, `internal/forge/gitea/mergebase_test.go`, `internal/sched/attrs_test.go`,
  `internal/sched/gate_go_test.go`, `internal/sched/reader_forward_test.go`. Mark: CHANGES (new).

**QL-7**
- Given: a finding seen `quality.promote_after` times.
- Then: it is proposed as a check one rung down the ladder: a lesson whose rung is `compiler` or `check` opens a
  check task (QL-29).
- Source: issue Q-01. Test: `internal/sched/lesson_test.go`. Mark: CHANGES (new).

**QL-8**
- Given: `quality.nightly` lists a kind.
- Then: fanin shows that kind's nightly CI result and a red one; it runs no nightly check itself.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-9**
- Given: more findings than `quality.auto_task_limit`.
- Then: fanin opens that many tasks at once; the rest wait. Built for the check tasks of lessons (QL-29).
- Source: issue Q-01. Test: `internal/sched/lesson_test.go`. Mark: CHANGES (new).

**QL-10**
- Given: a quality requirement fanin proposes.
- Then: it names the lowest ladder rung that can hold it.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-11**
- Given: a project with `quality.mirror`.
- Then: the gate runs it; a red or unreadable run blocks the gate. Built for Gitea projects (GT-11, GT-12).
- Source: issue Q-01. Mark: CHANGES (new).

**QL-12**
- Given: a review comment with one fenced `fanin-findings` block, a JSON list of findings with `rule`, `layer`
  (`compiler`, `check`, `verify`, `review`, `human`), `path` and `severity` (`blocker`, `major`, `minor`).
- Then: `review.ParseFindings` returns the findings in order; `[]` is a review without findings; the review's
  `Result` carries them.
- Source: issue Q-06. Test: `internal/review/findings_test.go`, `internal/review/review_test.go`. Mark: CHANGES (new).

**QL-13**
- Given: a review comment with no block, an unclosed or a second block, JSON that does not parse, an unknown key, or
  a finding without `rule` or `path` or with an unknown `layer` or `severity`.
- Then: the comment is unreadable (`ErrUnreadable`), never a verdict with no findings; the review run retries once
  with a correction note and then fails.
- Source: issue Q-06. Test: `internal/review/findings_test.go`, `internal/review/review_test.go`. Mark: CHANGES (new).

**QL-14**
- Given: a posted review with findings.
- Then: fanind records each as a `review_finding` event whose detail is the finding as JSON, in the transaction of
  `review_posted`; a review without findings records none.
- Source: issue Q-06. Test: `internal/sched/review_test.go`. Mark: CHANGES (new).

**QL-15**
- Given: `review_finding` events.
- Then: `/metrics` serves `fanin_review_findings_total{project,rule,layer}` counted from the store; an event detail
  that is not a finding fails the scrape with the cause.
- Source: issue Q-06. Test: `internal/metrics/metrics_test.go`, `internal/store/count_test.go`. Mark: CHANGES (new).

**QL-16**
- Given: `gate.owner_paths_file` names a list of globs in the repo (fanin's own: `.fanin/owner-paths`).
- Then: the gate reads the list from the PR's base branch; a green PR that changes a listed path, or the list file
  itself, is RED with cause `owner`, a reason naming the matched paths and `changes fanind's guard code; it needs
  the owner's go for this PR`, together with the reasons of a loosened guard (QL-6); the task waits in `gating` as ready for go (MG-15) and the owner's go merges it. A
  PR outside the list merges as before. A list missing on the base, an invalid entry or a forge that cannot read
  repo files holds the PR the same way (fail closed); a forge read that fails is an error, never a pass.
  fanin's own list holds the paths of the not-built second guard check (they may match no file yet) and no
  `[checkable]` line, so every entry is the owner's alone ([guard-check](../spec/guard-check.md)). Which held PRs the
  second guard check may clear: QL-55.
- Source: task fanin-636, fanin-1473. Test: `internal/gate/owner_paths_test.go` (`TestQL16ShippedListSecondGuardCheck`), `internal/sched/gate_go_test.go`,
  `internal/forge/github/read_test.go`, `internal/forge/gitea/read_test.go`, `internal/config/config_test.go`,
  `cmd/fanind/required_test.go`. Mark: CHANGES (new).

**QL-17**
- Given: a cover profile and `quality/coverage.txt` (`<pkg> <percent>` lines).
- Then: `scripts/check-coverage.sh` passes a package at or above its floor and fails one below it, naming the package,
  its measure and the floor; a malformed floor line or missing floors file is a usage error, never a pass.
- Source: arch review E39. Test: `internal/coveragefloor/script_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**QL-18**
- Given: a floor line for a package that has code but no statements in the profile.
- Then: the script fails and tells to add tests (fail closed); a package without code yet is skipped.
- Source: arch review E39. Test: `internal/coveragefloor/script_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**QL-19**
- Given: a package more than 1.0 point above its floor.
- Then: the script prints a hint to raise the floor and still passes; floors only rise
  ([guidelines](guidelines.md)).
- Source: arch review E39. Test: `internal/coveragefloor/script_test.go`. Mark: CHANGES (new).

**QL-20**
- Given: `quality/coverage.txt`.
- Then: it holds a floor for gate, sched, store, hook, permission, report, owner, review and watchdog; `make coverage`
  reads its packages from it.
- Source: arch review E39. Test: `internal/coveragefloor/script_test.go`. Mark: CHANGES (new).

**QL-21**
- Given: `.golangci.yml`, the depguard `store` rule.
- Then: its allow list is exactly `$gostd`, `internal/model`, `internal/clock` and the SQLite driver; it never
  grows for a pure function the store needs at write time, which lives in `internal/model`
  ([guidelines](guidelines.md)).
- Source: arch review E36. Test: `internal/model/layering_test.go`. Mark: CHANGES (new).

**QL-22**
- Given: `internal/stats` as a package.
- Then: it does not exist; the derivation code the store calls (`Derive`, `Rollup`, `AfterWindows`, the stats
  types) lives in `internal/model` and behaves as before: the moved tests stay green.
- Source: arch review E36. Test: `internal/model/layering_test.go`. Mark: CHANGES (new).

**QL-23**
- Given: `quality/baseline.json`, `scripts/scenario-open.txt`.
- Then: the baseline holds `scenario_open`, the count of open scenarios; `ratchet-measure.sh` measures it and
  `check-ratchet.sh` fails when it rises (and when it falls with the baseline not lowered).
- Source: arch review E40. Test: `internal/scenariocheck/ratchet_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**QL-24**
- Given: the Test field of every scenario under `docs/dev/scenarios/`.
- Then: it names a fanin test or `—`, never a test of the retired bash orchestrator (`loop.sh#21`); the Source field
  keeps the origin.
- Source: arch review E40. Test: `internal/scenariocheck/ratchet_test.go`. Mark: CHANGES (new).

**QL-25**
- Given: a project with `quality` and a posted review whose findings name rules, some with a one-line `lesson`.
- Then: each finding's rule is a lesson of the project in the transaction of `review_posted`: a new rule gets its
  first date, the source `review:<task>`, its layer, its text (the `lesson`, else the rule key) and one hit; a known
  rule gets one more hit and a new last-hit date, keeps its first date and source, and takes a new non-empty text. A
  project without `quality` records none.
- Source: task fanin-874. Test: `internal/store/lesson_test.go`, `internal/sched/lesson_test.go`. Mark: CHANGES (new).

**QL-26**
- Given: lessons of a project and `quality.lesson_decay_weeks` (default 8).
- Then: a lesson whose last hit is that many weeks old or older moves to the cold archive; a younger one stays. A
  new hit on an archived lesson brings it back with its count kept and one more hit.
- Source: task fanin-874. Test: `internal/lesson/lesson_test.go`, `internal/store/lesson_test.go`,
  `internal/sched/lesson_test.go`. Mark: CHANGES (new).

**QL-27**
- Given: the hot prose lessons of a project and `quality.lesson_budget_bytes` (default 2048).
- Then: they are ordered by hits, then by last hit (newer first), then by rule; lines are taken in that order while
  the rendered block stays within the budget, and the first lesson that does not fit and every one after it move
  to the archive.
- Source: task fanin-874. Test: `internal/lesson/lesson_test.go`. Mark: CHANGES (new).

**QL-28**
- Given: a worker run of a project with hot prose lessons.
- Then: its prompt ends with a `Lessons from past reviews` block, one line per lesson in the QL-27 order with its
  hits and last-hit date; a project without `quality`, or without hot prose lessons, gets no block. A store read that
  fails refuses the spawn, never a prompt without lessons.
- Source: task fanin-874. Test: `internal/prompt/prompt_test.go`, `internal/sched/lesson_test.go`. Mark: CHANGES (new).

**QL-29**
- Given: a lesson whose layer is `compiler` or `check`.
- Then: it is never prose in a prompt. Once it has `quality.promote_after` hits it opens one owner PR task
  `check: enforce <rule>` naming the rule, its text, layer and hits, and the lesson keeps that task; it opens no second
  one. While `quality.auto_task_limit` such tasks are open, a further one waits for a later hit.
- Source: task fanin-874. Test: `internal/sched/lesson_test.go`. Mark: CHANGES (new).

**QL-30**
- Given: a milestone of a project with `quality` closes.
- Then: each rule that review findings named on two or more of its tasks gets one hit with the source
  `retro:<milestone>`.
- Source: task fanin-874, ADR-0010. Test: `internal/milestone/lesson_test.go`. Mark: CHANGES (new).

**QL-31**
- Given: a finding with a `lesson` that is not a string, holds a line break or is longer than 200 bytes.
- Then: the review comment is unreadable (QL-13); a finding without `lesson` stays readable.
- Source: task fanin-874. Test: `internal/review/findings_test.go`. Mark: CHANGES (new).

**QL-32**
- Given: a function whose cognitive complexity is over 20 (`gocognit`, `min-complexity: 20`) is added.
- Then: `make lint` flags it and `scripts/check-ratchet.sh` fails because `lint.gocognit` is above the baseline;
  `scripts/ratchet-measure.sh` counts the whole tree, not only the diff.
- Source: task fanin-818. Test: `internal/scenariocheck/gocognit_ratchet_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**QL-33**
- Given: a change that lowers the `lint.gocognit` count.
- Then: `scripts/check-ratchet.sh` fails and asks to lower `quality/baseline.json` to the new count in the same PR; with
  the baseline lowered it passes.
- Source: task fanin-818. Test: `internal/scenariocheck/gocognit_ratchet_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**QL-34**
- Given: the repository at a head.
- Then: `gocognit` is enabled in `.golangci.yml` and `quality/baseline.json` holds the current count of existing
  offenders under `lint.gocognit`, with no `//nolint`.
- Source: task fanin-818. Test: `internal/scenariocheck/gocognit_ratchet_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**QL-35**
- Given: a domain service (`gate`, `review`, `owner`, `report`, `intake`, `scope`) imports an edge (`api`, `notify`,
  `cli`) or `sched`.
- Then: `make lint` fails with a depguard finding that names the layer rule; an import of a lower layer (`model`)
  passes.
- Source: task fanin-485 (arch review E37). Test: `internal/model/layering_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**QL-36**
- Given: `internal/config` imports `internal/forge` or `internal/scope`.
- Then: `make lint` fails with a depguard finding; on the repo tree `go list -deps ./internal/config` lists no
  `internal/forge`.
- Source: task fanin-485 (arch review E37). Test: `internal/model/layering_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**QL-37**
- Given: a PR diff whose changed files are test files or Markdown docs, whose added code lines in the test files all
  loosen timing (a longer timeout, a retry, a sleep, `waitForTimeout`, `test.slow()`, a skip or fixme, retry config)
  and whose removed lines are timing lines or lines an added timing line only extends, as in honeycomb #894.
- Then: `timingfix.Only` returns the added timing lines.
- Source: task fanin-1039 (honeycomb-486). Test: `internal/timingfix/timingfix_test.go`. Mark: CHANGES (new).

**QL-38**
- Given: a diff that adds a completion signal or any other non-timing line, changes a production file, only removes a
  sleep, or has a test file without hunks.
- Then: `timingfix.Only` returns nothing.
- Source: task fanin-1039. Test: `internal/timingfix/timingfix_test.go`. Mark: CHANGES (new).

**QL-39**
- Given: a PR whose checks are green, or only its review is missing, and whose diff is timing-only (QL-37).
- Then: the gate is RED with cause `timing_fix` (reason `timing_fix`, red cause `test`), naming the timing lines and
  `gate.TimingFixReason`, before the owner-path and guard checks; the worker gets a fix nudge with those reasons and the
  owner no question. A seam diff stays green; a pending or CI-red head reads no diff; an unreadable diff is an error.
- Source: task fanin-1039. Test: `internal/gate/timing_test.go`, `internal/sched/timing_fix_test.go`,
  `cmd/fanind/required_test.go`. Mark: CHANGES (new).

**QL-40**
- Given: a prompt that fixes a failing test (`nudge-fix`, the ci hold fix task, the suspect-test and flaky-triage fix
  tasks) or the review run's prompt.
- Then: it carries `prompt.TimingRule`: no longer timeout, retry, sleep, slow or skip; a deterministic seam the test
  asserts on; a `Root cause:` section naming the cause, not the symptom. The review prompt adds that such a fix is not
  ready, a blocker of kind `weakened-guard` (OC-73).
- Source: task fanin-1039. Test: `internal/prompt/timing_test.go`, `internal/sched/timing_fix_test.go`,
  `internal/review/prompt_test.go`. Mark: CHANGES (new).

**QL-41**
- Given: a project whose `quality` names `guard_paths` but no `mirror`.
- Then: it loads with the defaults; the push check runs its `verify` steps; a Gitea gate runs no mirror; a green PR
  that loosens a guarded file is RED with cause `owner` (QL-6), the same PR without the loosening passes.
- Source: task fanin-1381. Test: `internal/config/quality_test.go`, `internal/verify/verify_test.go`,
  `cmd/fanind/guard_only_test.go`. Mark: CHANGES (new).

**QL-42**
- Given: a project with `quality` and an enforceable lesson that reaches `quality.promote_after` hits.
- Then: its check task has priority high and, written in the same transaction, a learn row of kind `check`, cause
  `review:<rule>`, the hits, `promote_after` and `lessons.window`; a failed row write creates no task. No red trigger
  reads the cause, `fanin stats learn` lists the task with cause and kind, and its PR needs no `Learned` section.
- Source: task fanin-1564. Test: `internal/lesson/propose_test.go`, `internal/model/learn_task_test.go`,
  `internal/store/rulerate_test.go`. Mark: CHANGES (new).

**QL-43**
- Given: a merged check task of a project with `quality`, one window after its merge.
- Then: it is judged from the tasks created since the merge, without learn and check tasks: 2 or more tasks with a
  finding of the rule are `ineffective`, none in 30 or more reviewed tasks `effective`, else `inconclusive`, judged
  again each window at most 3 times. Nothing is judged before the window, without `quality` or from a failed read.
  `fanin stats learn` counts the leaking tasks since the merge, at most one window.
- Source: task fanin-1564. Test: `internal/lesson/verdict_test.go`, `internal/store/rulerate_test.go`,
  `internal/sched/lesson_eval_test.go`. Mark: CHANGES (new).

**QL-44**
- Given: a check task judged `ineffective`.
- Then: one high-priority task `check: close the gaps of <rule>` is queued with the rule, the first task and PR and the
  newest 5 leaked findings fenced as data; at `auto_task_limit` open check tasks none is queued and the check stays
  unjudged. An `ineffective` follow-up sends one note and queues no task.
- Source: task fanin-1564. Test: `internal/sched/lesson_eval_test.go`, `internal/store/rulerate_test.go`.
  Mark: CHANGES (new).

**QL-45**
- Given: the list `scripts/source-rules.txt` of source-rule tests, run by `scripts/check-source-rules.sh`.
- Then: `ci-checks` runs it first, one `go test` per package and tag in list order; a listed test that fails, is
  skipped or does not exist is red with its rerun command; a red first group (the migration numbers) stops the run,
  a later one lets the other groups run on; a `go test` that fails although every listed test passed names the
  package and its rerun command; a missing or empty list and a malformed line exit 2. Every listed test
  exists in its package.
- Source: task fanin-1309. Test: `scripts/test-checks.sh`, `internal/scenariocheck/source_rules_test.go`.
  Mark: CHANGES (new).

**QL-46**
- Given: the production files of `internal/sched` and `make test-sched`.
- Then: `docs/dev/spec/sched-files.md` has exactly one row per non-test `.go` file, under a group heading; a missing,
  stale, double or ungrouped row is a test failure that names the file. `make test-sched RUN=<regex>` on the command
  line runs the matching tests without `-race`; without it, or with `RUN` from the environment only, the race run
  stays.
- Source: task fanin-1023. Test: `internal/sched/filetable_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**QL-47**
- Given: `docs/dev/README.md`, the page that says where code goes and what a change must touch.
- Then: a file of `docs/dev/spec` it does not link, a first-level folder of `cmd`, `internal` or `pkg` whose
  backticked path it lacks, or a backticked path under `cmd/`, `internal/`, `pkg/`, `scripts/`, `config/` or `docs/`
  that does not exist is a test failure that names it; a path with `<`, `*` or `NNNN` is a placeholder. The push hook
  runs the check through `scripts/source-rules.txt` (QL-45).
- Source: task fanin-1341. Test: `internal/scenariocheck/devreadme_test.go`. Mark: CHANGES (new).

**QL-48**
- Given: an owner-path list with a `[checkable]` line.
- Then: the entries before it are owner-only and those after it checkable; a file both parts match, one neither matches
  and the list itself are owner-only, as is every entry of a list without the line. A PR on a checkable path is still
  RED with cause `owner`, and a companion rule may not reach one. A second section line, another bracketed line without
  a slash and a bad glob are errors naming the line, and the gate holds the PR.
- Source: task fanin-1475. Test: `internal/gate/owner_paths_test.go`, `internal/config/companion_test.go`.
  Mark: CHANGES (new).

**QL-49**
- Given: a project's `gate.guard_check` block with `mode`, `model` and `timeout`. Nothing reads it yet.
- Then: a project without the block, or with an empty one, has mode `off`, model `opus` and timeout `15m`; the modes
  `off`, `shadow` and `on` load; `config effective` prints a set block with model and timeout; a changed mode is a live
  change. `quality.guard_paths` counts as something to check, like `gate.owner_paths_file`.
- Source: task fanin-1474. Test: `internal/config/guard_check_test.go`. Mark: CHANGES (new).

**QL-50**
- Given: a `gate.guard_check` block that cannot be used.
- Then: an unknown mode or key, an empty model, a bad timeout, the block under `defaults` of `fanin.yaml`, and mode
  `shadow` or `on` without `gate.owner_paths_file` and without `quality.guard_paths` fail the load with the file and
  the key. The schema has no `default` for the block or its keys, so a schema change cannot turn the check on.
- Source: task fanin-1474. Test: `internal/config/guard_check_test.go`. Mark: CHANGES (new).

**QL-51**
- Given: a green PR without a go that renames a file, in a project with `gate.owner_paths_file` or `quality.guard_paths`.
- Then: the old path counts as changed. Out of a listed path it is RED with cause `owner` and names the old path; an
  old path matching `quality.guard_paths` is RED with `guarded file <old path>: moved away`. A rename whose two paths
  are unguarded stays green. A failed diff read, a forge that cannot read diffs, and a `rename to` line without
  `rename from` are errors, never a pass.
- Source: task fanin-1472. Test: `internal/gate/moved_test.go`, `internal/forge/diff_test.go`. Mark: CHANGES (new).

**QL-52**
- Given: a PR's guarded files, its other files, the head and a nonce.
- Then: the prompt holds the spec's definition of loosening word for word and the diff between two marker lines with the
  nonce, each file with its modes and old path, and no PR text; past 200 KB, or with a hidden character, an other file is
  only named, a guarded patch never. The run is offered `Read`, `Grep` and `Glob` only, with the flags that confine it to
  its working directory and load no settings, `CLAUDE.md` or MCP servers. Every file judged `no` is `clear`, one `yes` is
  `loosens`, else `unsure`. `why` and `summary` are plain text of at most 300 characters.
- Source: task fanin-1476. Test: `internal/guardcheck/guardcheck_test.go`. Mark: CHANGES (new).

**QL-53**
- Given: an answer of the guard check that is not exactly the asked one.
- Then: no block, two blocks, an open block, text after the block, any other code fence, bad JSON, an unknown or double
  key, a wrong nonce or head (also in a block quoted from the diff), a file missing, twice or not guarded, an empty `why`
  or `summary` and any other value are `ErrUnreadable`, never a verdict. A timeout and an input without a head, a nonce or
  a guarded file are errors too.
- Source: task fanin-1476. Test: `internal/guardcheck/guardcheck_test.go`. Mark: CHANGES (new).

**QL-54**
- Given: guarded files of which one has no hunks, changes its mode, is or was no regular file, is renamed, has an unknown
  mode or old path or is in the diff twice; or more than 800 changed lines or 100,000 bytes of guarded patches; or a
  control (tab excepted), separator, zero-width or bidirectional character in a changed line; or the nonce in the diff.
- Then: the verdict is `unsure` with that reason and no model is asked; an added or deleted regular file, exactly 800
  lines, a tab, or a hidden character in an unchanged line do not stop the run.
- Source: task fanin-1476. Test: `internal/guardcheck/guardcheck_test.go`. Mark: CHANGES (new).

**QL-55**
- Given: a green PR without a go that is held by files of the checkable part of the owner-path list, by an ambiguous
  change of a `quality.guard_paths` file, or by both. Nothing sets the cleared head yet.
- Then: without a verdict it is RED with cause `owner` and the reasons of QL-6 and QL-16, owner paths first, marked
  checkable, and names the files that hold it, each once; a file of `quality.guard_paths` that only tightens is not
  among them.
  When the head the second check cleared is the PR's head, the result is the green one, unchanged: title, reviewer
  and draft mark stay.
- Source: task fanin-1478. Test: `internal/gate/guard_clear_test.go`. Mark: CHANGES (new).

**QL-56**
- Given: the same PR with a cleared head that may not release it.
- Then: a verdict for another head clears nothing, and neither do two empty heads. The PR is RED with cause `owner` and
  not checkable, also with its head cleared, as soon as one file is the owner's alone: a file of the first part of the
  list, the list itself or a list that cannot be used, a guarded file moved away, a definite loosening (every kind but
  an ambiguous change, and an ambiguous one without a diff), or a guarded workflow, `.claude/`, `scripts/check-*`,
  `scripts/verify*`, `scripts/ci*` or secret-like file, even one that only tightens beside a file that holds the PR.
  An unreadable diff is an error although the head is cleared.
- Source: task fanin-1478. Test: `internal/gate/guard_clear_test.go`. Mark: CHANGES (new).

**QL-57**
- Given: a Go line of 121 columns in a non-test file, and one of 120; a non-test file of 401 lines.
- Then: `make lint` (lll, `line-length: 120`, `tab-width: 1`, `_test.go` exempt, changed lines only) rejects the first and
  accepts the second; `scripts/check-file-size.sh` fails the 401-line file with a message that says to move one concept
  into its own file and not to join lines.
- Source: task fanin-1335. Test: `scripts/test-checks.sh`, `internal/scenariocheck/line_length_test.go`.
  Mark: CHANGES (new).

**QL-58**
- Given: fanin's own owner-path list `.fanin/owner-paths` and the wall: the list and the agent instructions, CI and
  checks, `internal/owner/`, `internal/pathglob/`, `internal/review/`, the gate and scope code, the forge reads of a
  PR's diff, files, head, base, checks and required contexts on both forges, the scheduler files that answer,
  carry, park, replay, bind, re-arm or accept a go, the kept GitHub diffs the gate reads and the store code of the
  go state.
- Then: every file of the wall, and every file below its directories, exists and an entry of the owner-only part
  matches it; every entry matches a file of the repository and none is covered by a wider one. A PR on any of them
  is RED with cause `owner` until the owner's go (QL-16).
- Source: task fanin-1697. Test: `internal/gate/owner_paths_test.go`. Mark: CHANGES (new).

**QL-59**
- Given: a green PR that changes a file the owner-path list matches and that is an exact entry of
  `scope_shared_paths` (fanin's: `scripts/scenario-open.txt`, `quality/baseline.json`).
- Then: when its patch only tightens the file (`loosen.Ratchet`), the file is no changed owner path and a PR with
  nothing else listed stays green on both forges. A loosened line, a missing, truncated or binary patch, a pure
  rename, a file not on the base (moved in), a new, emptied or deleted file, a non-regular file,
  a diff the forge refuses for its size (QL-64), a listed file that is not an exact shared entry and the list file itself, even when it is a shared entry, keep it
  an owner path, and so does an added line that is not a JSON value line swapping the number of a removed line
  with the same key: a scenario ID swapped for a lower one (`VF-14` to `VF-9`) or a key renamed is a new entry, not a
  tightening. A diff or base read that fails and a forge without diffs are an error, never a pass. The RED names only the files still matched.
- Source: task fanin-1697. Test: `internal/gate/owner_paths_test.go`, `cmd/fanind/required_test.go`.
  Mark: CHANGES (new).

**QL-60**
- Given: a green PR of any task without a go, in a project without `quality.guard_paths` and `gate.owner_paths_file`,
  that edits, adds, deletes or renames (old and new name) a file under `.github/workflows/`, `.gitea/workflows/`,
  `.forgejo/workflows/` or `secrets/`, whatever the change does.
- Then: the gate is RED with cause `owner`, reasons `changes protected files: <files>` and `changes a workflow or secret
  file; it needs the owner's go for this PR`; the task waits as ready for go and the go merges it. A cleared head does not
  release it, and a go for an older head does not pass a newer one.
- Source: owner task fanin-1745 (decision of 2026-12-25). Test: `internal/gate/protected_test.go`,
  `internal/sched/gate_go_test.go`. Mark: CHANGES (new).

**QL-61**
- Given: the same project and a PR that touches `Makefile`, `.golangci*`, `scripts/verify*`, `scripts/ci*`,
  `scripts/check-*` or `.claude/`.
- Then: the loosening check of QL-6 judges it, on top of the project's own `guard_paths`: a loosening is RED with cause
  `owner`, a tightening or neutral change stays green, and a file moved away is RED under its old name. A file renamed
  onto such a path, a symlink in its place, a changed `#!` line, a `//` line of a script and any changed text line of a
  Markdown file are ambiguous, so RED. A feature map counts as docs unless `guard_paths` names it.
- Source: owner task fanin-1745. Test: `internal/gate/protected_test.go`, `internal/loosen/loosen_test.go`,
  `internal/sched/gate_go_test.go`. Mark: CHANGES (new).

**QL-62**
- Given: the same PR, and its file list or diff cannot be read, the forge cannot read diffs, or the diff does not show a
  protected file the file list names.
- Then: an error, never a pass. A protected file without hunks is RED. A path with a space is read without the tab git
  adds. A path git quotes, such as a non-ASCII name, is read unquoted: added, edited or deleted, it is green unless it
  is protected; a broken quoted path is an error.
- Source: owner task fanin-1745. Test: `internal/gate/protected_test.go`, `internal/gate/patches_test.go`,
  `internal/forge/diff_test.go`.
  Mark: CHANGES (new).

**QL-63**
- Given: the diff of a branch.
- Then: `gate.ProtectedNeedingGo` names each file the gate would hold for the owner in every project, once: a workflow or
  secret file, the owner-path list file, a loosened file of QL-61 and one moved away by its old name.
- Source: owner task fanin-1745. Test: `internal/gate/protected_test.go`. Mark: CHANGES (new).

**QL-64**
- Given: a green PR whose diff the forge refuses for its size, on GitHub (HTTP 406) or Gitea (answer above the cap).
- Then: the timing, protected-path, owner-path and `guard_paths` checks judge the complete file list, old names of renames
  included. Without a protected or guarded file or an owner path the PR stays green; with one it is RED with cause `owner`,
  a guarded file as `ambiguous change: no diff available`. A PR whose every file is a test file or a Markdown doc is RED with
  cause `owner` and `gate.TimingNotJudged`, because the timing check (QL-39) saw no diff; only the owner's go releases it.
  A list that cannot be read, is empty or is shorter than the PR's own count is an error, and so is any other failed diff
  read.
- Source: review of owner task fanin-1745. Test: `internal/gate/patches_test.go`,
  `internal/forge/github/complete_files_test.go`, `internal/forge/gitea/complete_files_test.go`,
  `internal/sched/reader_forward_test.go`. Mark: CHANGES (new).

**QL-65**
- Given: a run of fanin's CI workflow, by its event, its ref and the repository variable `FULL_AT_TURN`.
- Then: the quick jobs (`lint`, `checks`) run in every run. `scripts/ci-full.sh plan` decides the costly jobs (`test`
  with its parts, `coverage`, `integration`, `flake`, `render`): a `pull_request` runs them unless it runs light. It runs
  light when the switch is `true`, or when the switch is `release` and the PR is the release PR: head branch exactly
  `release-please--branches--main` and author `release-please[bot]`. An unset, empty or unknown switch, another branch
  (a release-prefixed one too) or another author runs them. A push to `fanin/train`, `fanin/full` or `main`, a
  `merge_group` and any other event run them, whatever the switch. A plan job that fails or answers nothing runs every
  job. Pushes to `fanin/full` and `fanin/train` share one run per ref, and a newer push cancels the older run.
- Source: owner task fanin-1862 (ADR-0039 stage 1). Test: `scripts/test-checks.sh`,
  `internal/scenariocheck/ci_full_test.go`. Mark: CHANGES (new).

**QL-66**
- Given: the summary job `full set` of a CI run.
- Then: it runs under `always()`, needs every quick and every costly job and is green only when each of them succeeded
  in this run, or when the run reuses a tree whose `full set` passed (QL-67). A skipped, failed, cancelled or missing
  job, or an unreadable answer, makes it red, so a light `pull_request` run (every costly job skipped) never shows a
  green `full set`, and a quick job skipped on a push to `fanin/full` or `fanin/train` cannot hide a red one of the
  pull request run.
- Source: owner task fanin-1862 (ADR-0039 "One summary job"). Test: `scripts/test-checks.sh`,
  `internal/scenariocheck/ci_full_test.go`. Mark: CHANGES (new).

**QL-67**
- Given: a CI run, its `reuse` job and `scripts/ci-reuse.sh`.
- Then: the `reuse` job runs only on a push to `main` (`refs/heads/main`), never on `fanin/full`, `fanin/train` or
  another event, so a merge-turn run always runs its jobs. A push to `main` is reused only when a source commit with
  the same tree passed `lint`, `checks`, `test`, `coverage`, `integration`, `flake`, `render` and `full set`. A source is the head of the one merged pull request whose merge
  commit is the pushed commit, or the commit at `fanin/train`. A source that cannot be read, has another tree or a red,
  pending, skipped or missing check proves nothing; without a proving source the run is a full run, and its one line
  names why for each source.
- Source: owner task fanin-1862 (ADR-0039 stage 2 "The runs on main"). Test: `scripts/test-checks.sh`,
  `internal/scenariocheck/ci_full_test.go`. Mark: CHANGES (new).
