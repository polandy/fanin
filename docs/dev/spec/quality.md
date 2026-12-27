# Quality ladder

Every quality requirement of a project moves as far down the ladder as it can go (owner-approved concept):

1. **Compiler and types**: what the language refuses to build.
2. **Deterministic checks** in the CI mirror: linters, architecture rules, tests, size and doc checks.
3. **Verification**: a fresh agent runs the head ([verify spec](verify.md)).
4. **Review skills**: the review agent reads the diff against the rules a check cannot hold.
5. **The human**: only what nothing below can decide.

A finding that recurs moves one rung down: a review remark seen `promote_after` times becomes a check. The checks
live in the project's repo and run without fanin. fanin never runs a linter itself: it knows the mirror command, reads
the report and guards the files that hold the checks (SCENARIOS QL-1 to QL-15). The `quality` block and its load
checks are built; the behaviour is tracked in `scripts/scenario-open.txt`.

## Review findings

The pr-review comment ends with one fenced `fanin-findings` block before the verdict line: a JSON array of
`{rule, layer, path, severity}` with an optional one-line `lesson` (QL-31). `layer` is a ladder rung (`compiler`, `check`, `verify`, `review`, `human`),
`severity` is `blocker` (exactly for a finding that blocks by the [blocking rule](review.md#the-blocking-rule-scenarios-oc-73)), `major` or `minor`, `rule` a catalogue id or a new key, kept normalised ([rule keys](learn.md#rule-keys), LR-23).
`review.ParseFindings` reads it; a
missing, repeated, unclosed or malformed block is `ErrUnreadable`, so the run retries once and then fails (or posts
not ready while a not ready answer stands, OC-85): a review
never turns into a verdict without findings. fanind stores each finding as a `review_finding` event (detail: the
finding as JSON) in the transaction of `review_posted` and `/metrics` counts them as
`fanin_review_findings_total{project,rule,layer}` (QL-12 to QL-15).

## Lessons

A project with `quality` keeps lessons in the store table `lessons`, one row per rule: text, layer, source (where it
was first seen: `review:<task>` or `retro:<milestone>`), first date, last-hit date, hit count, archive date and the
check task it opened (`model.Lesson`, SCENARIOS QL-25 to QL-31).

- **Feed.** Each finding of a posted review is a hit on its rule, in the transaction of `review_posted`. A finding may
  carry an optional `lesson`, one line of at most 200 bytes; a non-empty one replaces the text, which starts as the
  rule key. A milestone close counts one hit, source `retro:<id>`, for each rule that findings named on two or more of
  its tasks (the retrospective's lessons, ADR-0010).
- **Decay and budget.** `lesson.Sweep` orders the hot lessons by hits, then last hit (newer first), then rule. A
  lesson whose last hit is `lesson_decay_weeks` old moves to the cold archive; so does the first prose lesson whose
  line would take the rendered block past `lesson_budget_bytes`, and every prose lesson after it. Each recording
  sweeps; a hit on an archived lesson brings it back with its count kept.
- **Injection.** A worker prompt (all worker templates) ends, before any handover, with the block `lesson.Render`
  makes from the same sweep at the spawn's clock, so a lesson that decayed since the last recording is left out. An
  unreadable store refuses the spawn.
- **Checks, not prose.** A lesson whose rung is `compiler` or `check` is never prose. At `promote_after` hits it opens
  one owner PR task `check: enforce <rule>` (QL-7) of priority high and keeps its ID; while `auto_task_limit` check
  tasks are open (lesson proposals and the follow-ups below), the next one waits for a later hit (QL-9).
- **Learn row** (QL-42). The task and its learn row are written in one transaction: kind `check`, cause
  `review:<rule>` (`model.ReviewRuleCause`; no red trigger reads it), count the lesson's hits, threshold
  `promote_after`, window the project's `lessons.window`. `fanin stats learn` lists it, and the `learned` gate check
  ([learn](learn.md#gate-the-learned-check)) does not apply to its PR.
- **Verdict** (QL-43). For every project with a `quality` block, whatever `learn` says, a merged check task is judged
  one window after its merge, and again one window later while `inconclusive`, at most 3 evaluations. Leaks are the
  distinct tasks created after the merge with a finding of the rule; reviewed are the distinct tasks created after it
  with a review result. Learn tasks and every check task count on neither side. `lesson.Verdict`: `ineffective` from
  2 leaks on (`LeakTasks`), `effective` with no leak in at least 30 reviewed tasks (`MinReviewed`), else
  `inconclusive`. An unreadable store is logged and judged again next pass, never a verdict.
- **Follow-up and note** (QL-44). An `ineffective` check queues one task `check: close the gaps of <rule>`, priority
  high, with a learn row of kind `follow_up` and the check as parent, in the transaction of the verdict; at the
  `auto_task_limit` nothing is queued and the check stays unjudged for the next pass. Its text names the rule, the
  first check task and PR and the newest 5 leaked findings (task, PR, path), redacted and fenced as data. An
  `ineffective` follow-up sends one note to the owner and queues nothing: fanin never queues a task that removes a
  check.

The archive is kept, never deleted; a project without `quality` records and injects nothing.

## Ratchet

`quality/baseline.json` holds one number per check: lint findings per rule, `//nolint` comments, skipped tests
(`t.Skip*`), and the entries in `scripts/file-size-exceptions.txt`, `scripts/scenario-exceptions.txt` and
`scripts/scenario-open.txt` (`scenario_open`, QL-23).
`make check-ratchet` (part of `make ci`) measures them with `scripts/ratchet-measure.sh` and
`scripts/check-ratchet.sh` fails when a number is worse than the baseline, and also when it is better: the same PR
must lower the baseline, so a gain cannot slip back. Regenerate with `scripts/ratchet-measure.sh > quality/baseline.json`.
Both failure paths and the pass path are tested in `scripts/test-checks.sh`.

## Config

```yaml
quality:
  preset: [go, shell]
  mirror: make ci
  report: quality-report
  api_paths: ["pkg/**"]
  guard_paths: [Makefile, ".golangci.yml", "quality/**", ".github/workflows/**"]
  promote_after: 2
  nightly: [mutation]
  auto_task_limit: 3
  lesson_decay_weeks: 8
  lesson_budget_bytes: 2048
```

| Key | Type | Default | Notes |
|---|---|---|---|
| `preset` | list of `go`, `web-ts`, `php`, `nix`, `shell` | none | the check presets the project's setup is built from |
| `mirror` | command | none | the one CI mirror command; the push hook and the gate run it with `sh -c` in the worktree. Without it the project keeps its `verify` steps, the old worker prompt text and, on Gitea, a gate without a mirror run |
| `report` | artifact name | none | the CI artifact on a head that holds `quality-report.json` |
| `api_paths` | list of globs | none | the files that make up the project's API surface |
| `guard_paths` | list of globs | none | files whose loosening needs the owner's go: lint config, Makefile, `quality/**`, exception lists, workflows |
| `promote_after` | integer, at least 1 | `2` | how often a finding recurs before it moves one rung down |
| `nightly` | list of `mutation`, `bombadil`, `formal` | none | the nightly checks the project's CI runs |
| `auto_task_limit` | integer, at least 1 | `3` | most tasks fanin opens by itself from quality findings at once |
| `lesson_decay_weeks` | integer, at least 1 | `8` | weeks without a hit after which a lesson moves to the cold archive |
| `lesson_budget_bytes` | integer, 256 to 16384 | `2048` | most bytes of the lessons block of a worker prompt |

An absent `quality` changes nothing. The block is a project key only, never under `defaults`; an unknown key inside
it is an error (QL-2). A block names `mirror`, a non-empty `guard_paths` or both: with neither it is an error that names
`/quality`. A project with `guard_paths` alone has its guard files held for the owner's go and runs no mirror
(QL-41); the other keys of the block apply as usual. `config effective` prints it with its defaults filled in (QL-3). Go: `config.Project.Quality`
(`*config.Quality`), next to `ReviewChecks`; the defaults come from `project.schema.json`.

## Random order (scheduler)

`TestRandomOrder` in `internal/sched/random_test.go` drives the scheduler harness with seeded random actions (a
worker result, a push, CI, a review verdict, an owner answer, the clock, a restart) and checks the scheduler
invariants after every step (SCENARIOS RP-8 to RP-11). `make ci` runs 32 fixed seeds of 200 steps in its plain
(coverage) pass; the `-race` passes run the first 4 seeds of 50 steps, since the race detector slows the driver tenfold. A failure prints
the seed and the step trace; replay one seed with

```sh
go test ./internal/sched -run 'TestRandomOrder$' -sched.seed=N -sched.steps=M
```

`-sched.steps` defaults to that size; cut it down to the failing step to shorten the trace. `FuzzSchedOrder` feeds the
seed through the same driver, with the 32 seeds as corpus (the first 4 in the coverage pass and the first one under `-race`, where
`TestRandomOrder` runs the same seeds): `go test ./internal/sched -run '^$' -fuzz FuzzSchedOrder`.
A seed whose violation needs more than a small fix goes into `knownFailing` with a one-line reason; the test fails
once that seed passes, so the entry is removed with the fix. The same seed always gives the same trace (RP-10): the
driver settles until the loop and its background goroutines are done, and timers due at the same instant fire in a
fixed order.

`TestCrashOrder` in `internal/sched/crash_test.go` replays seeds of the same driver on a store with a write hook
(SCENARIOS RP-12): once per write index n with `storetest.CrashAt(n)` (write n and all later ones fail; the harness
stops the scheduler, reopens the DB file and starts a fresh one) and once with `storetest.FailAt(n, err)` (write n
alone fails). After the restart it checks the invariants plus at most one merge call per PR head, one hook run per
merge and one green verdict per head. `make ci` runs 4 seeds of 40 steps with every index in `make test-crash`
(in `ci-test`, without `-race` or cover): `-sched.part=k/4` replays the indexes i with (i-1)%4 == k, one part per
`go test`. The coverage pass replays part 0 of the same seeds and covers the same statements; the `-race` passes
run 1 seed of 12 steps and part 0. `-sched.crash=all` replays every seed. A failure prints
the replay command; replay one index with

```sh
go test ./internal/sched -run 'TestCrashOrder$/RP-12_seed_N$/crash_at_K$' -sched.seed=N -sched.crash=all -sched.write=K
```

(`fault_at_K` for the single failed write). A replay that needs more than a small fix goes into `knownCrashFailing`
as `seed/mode/index` with a reason, under the same rule as `knownFailing`. `TestCrashMerge` crashes one merge at
each of its writes (RP-13, RP-14). The hook (`store.WithWriteHook`) is test-only; fanind never sets it (SQ-16).

## Scheduler test harness: waits and speed

The harness of `internal/sched` (`harness_test.go`) never spins. A driver that waits for the
scheduler's background work blocks until the loop waits again or the background count drops: the scheduler calls
`backgroundEnded`, a hook only tests set, after each drop. A call that a fake holds changes neither, so a test waits
for that call on the fake's own channel (`await`), or the fake posts the harness's signal itself, as the branch work
fake does once it recorded a salvage. A test of the package fails when one of its files yields in a loop.

The progress check (SCENARIOS WD-8, RP-48) runs at every loop wait. It keeps the questions and holds it read
until the store's `WriteCount` moves, and judges them anew each time. It reads the phase rows at every wait, because
`Store.EndLease` changes leases and phases without moving the count, and takes the task states and leases of the timer
check from the same rows. Nearly every loop step commits something, so keeping more rows saves nothing. The harness
reads the store under a context without an end (`harness.ctx`): the SQLite driver starts goroutines for each query
under a context that can end. A test that writes past the store calls
`touched`, as `exec` does. `exec` runs its raw statements on one connection per harness.

A top-level test whose subtests build harnesses starts with `parallel(t)`. Without it only its own subtests overlap,
and the package runs such tests one after the other with cores idle.

## Behaviour (later tasks)

- **Mirror** (QL-4, QL-11): the push hook and the gate run `mirror`; a red or unreadable run denies the push or
  blocks the gate, never passes it (fail closed). Built for the worker side (QL-4): with `quality.mirror` the verify tier of the
  project (`fanin_verify` and the push guard hook) is that one command, a step named `mirror` that wins over
  `verify` steps, and the worker prompt names it instead of "what CLAUDE.md names". A project without `quality`
  or without `quality.mirror` keeps its `verify` steps and the old prompt text. The gate side is built for Gitea projects (GT-11, GT-12, [gate](gate.md)); a GitHub project's CI runs the mirror itself.
- **Report** (QL-5): fanin reads `quality-report.json` from the head's artifact `report`; a missing or unparsable
  report is an error, not a pass.
- **Guard** (QL-6): a diff that touches a `guard_paths` file and loosens it (a rule off, a threshold up, an exception
  added, a check step removed) is not mergeable on a green gate alone: the gate is RED with cause `owner` (event
  reason `guarded_path`), the task goes to the owner, and the owner's go for that PR head releases it. The gate
  reads the PR's files and diff after every other check is green. The same check runs in every project on the
  [fixed protected paths](gate.md#fixed-protected-paths-scenarios-ql-60-to-ql-64-sc-66), also without `guard_paths`.
  fanind never adds a `guard_paths` file to a task's `allowed_paths` on its own: such a widening is always the
  owner's scope question ([gate](gate.md#fanind-widens-on-its-own-scenarios-sc-4-to-sc-8), SC-5).
  Detection is deterministic from the hunks of each guarded file (`internal/loosen`):
  - a number that moved up on a line of the same shape is a baseline up; for a line naming `min`, `cover`, `floor`
    or `fail_under`, down is the loosening;
  - an added `disable`, `enabled: false` or `off`, or a removed `enable`/`severity`/`strict` line, is a rule disabled;
  - an added `nolint`, `noqa`, `ignore`, `exclude`, `skip`, `allow`, `baseline`, `|| true` or `continue-on-error`
    line is an exception added;
  - a removed workflow step (`- run:`, `- name:`, `- uses:`) or Makefile recipe line is a check step removed;
  - anything else that is not a comment, a blank line, a removed exception, an added enable or an added step is
    ambiguous and counts as a loosening, as does a guarded file the forge gave no hunks for;
  - no comment, so ambiguous (QL-61): a `#!` line, and a `//` line of a file without extension or a shell, make, Python,
    YAML or TOML file. In a Markdown file every changed text line that is no other loosening is ambiguous, headings and
    removed lines too, because agents follow it as an instruction; only a number that moves the strict way passes;
  - a guarded file that is or was no regular file, or that was renamed from an unguarded path, is ambiguous whatever its
    hunks say.
  A diff with none of these passes. A forge that cannot read the diff, or an unreadable diff, is an error.

  A **suppression list**, a guarded file whose base name ends in `suppressions.json` (such as
  `eslint-suppressions.json`), is judged by its content instead (`loosen.Suppressions`), because git may shift a hunk
  so that the removed lines alone do not say which file a rule belongs to:
  - the gate reads the list at the PR's merge base (`forge.MergeBases`) and at its head (`forge.FileReader`). It is the
    merge base, not the tip of the base branch, so another PR that shrank the list meanwhile does not count as growth;
  - the list is an object file -> rule -> `{"count": n}`. A new entry is an exception added and a higher count a
    baseline up; the reason names the file, the rule and both counts, `0` as the old count of a new entry. A removed
    entry or a lower count is no finding, so a list that only shrinks passes without the owner;
  - a renamed source file moves its entry to a new key, which is a new entry;
  - a list missing at the merge base is new, so each of its entries is one; a list missing at the head is deleted and
    has no finding. Missing at both contradicts the PR's file list and is an error;
  - a list that is not exactly of that form (broken JSON, an existing file that is empty at the head, a duplicate key, a
    key that is not valid Unicode, a field beside `count`, a count that is missing, negative or not a whole number) is
    one ambiguous finding;
  - a failed read is an error, a rate limit stays recognisable as one, and a PR whose head moved since the gate read it
    is read again. A forge client without file reads keeps the line-by-line judgement; one that reads files but
    cannot name the merge base is an error.

  Only a regular file is judged by its content, because a forge read may follow a symlink to a file no guard holds. The
  gate reads the diff for the file modes (`forge.FilePatch`): a list that is or was a symlink or a submodule, a list
  whose mode the diff does not show (a pure rename, which may move a symlink), a list missing from the diff, and a list
  below a directory the PR turns into a file or symlink are each one ambiguous finding.
- **Promotion** (QL-7): a finding seen `promote_after` times is proposed as a check one rung down. Built for
  lessons whose rung is `compiler` or `check` ([Lessons](#lessons)).
- **Nightly** (QL-8): fanin reads the nightly result of each `nightly` kind from CI and shows a red one; it runs none.
- **Auto tasks** (QL-9): fanin opens at most `auto_task_limit` tasks from findings at once; the rest wait. Built for
  the check tasks of lessons and their follow-ups.
- **Placement** (QL-10): a requirement fanin proposes names the lowest rung that can hold it.
