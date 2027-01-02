## GitHub gate

These scenarios cover `pr-gate.sh` and the waits around it.

**GH-1**
- Given: the PR is open and mergeable, checks passed (skipped is fine), and the last "PR quality review" comment
  has a "Merge readiness" verdict of ready, updated after the head commit.
- Then: `GREEN <title>`.
- Source: `pr-gate.sh:30-60`. Test: `cmd/fanind/sched_test.go`, `internal/gate/github_test.go`. Mark: PARITY.

**GH-2**
- Then RED for each of these:
  - The review is older than the head commit.
  - The verdict is "not ready" below the heading.
  - There is no verdict, or no review at all.
  - Only the last review comment counts.
- Source: `pr-gate.sh`. Test: `internal/gate/github_test.go`. Mark: PARITY.

**GH-3**
- Then PENDING for each of these:
  - Checks running (review findings wait until CI settles).
  - No checks yet.
  - `mergeable=UNKNOWN`.
- Source: `pr-gate.sh`. Test: `internal/gate/github_test.go`. Mark: PARITY.

**GH-4**
- Then RED for each of these:
  - A failed or cancelled check, ahead of running ones, with the review reasons appended.
  - `CONFLICTING`.
  - The PR is not open.
- Source: `pr-gate.sh`. Test: `cmd/fanind/sched_test.go`, `internal/gate/github_test.go`. Mark: PARITY.

**GH-5**
- Given: the PR, the review edit time or the PR JSON cannot be read.
- Then: an error and a non-zero exit, never a verdict.
- Source: `pr-gate.sh`. Test: `cmd/fanind/sched_test.go`, `internal/forge/github/read_test.go`, `internal/forge/github/write_test.go`, `internal/gate/github_test.go`. Mark: PARITY.

**GH-6**
- Given: the gate itself fails or prints nothing.
- Then: retry with doubling backoff (60 s, 2 min, 4 min, 8 min; 5 reads in all), then `ERROR: gate unreachable`.
  Nobody is nudged.
- Source: `loop.sh:193-203`. Test: `internal/gate/wait_test.go`. Mark: PARITY.

**GH-7**
- Given: PENDING.
- Then: wait with `gh pr checks --watch` (at most 1800 s, 20 s settle), up to 12 waits, then
  `RED: still … after 12 waits`. Network failures of the watch use up no wait (GH-57).
- Source: `loop.sh:206-219`. Test: `internal/gate/helpers_test.go`, `internal/gate/wait_test.go`, `internal/sched/shape_pr_test.go`. Mark: CHANGES.
  fanin polls through `timers` every 30 s within each wait; the limits become config.

**GH-8**
- Given: DONE, and the worker ended right after its review.
- Then: the loop waits for CI itself and merges without a nudge.
- Source: `loop.sh:467-480`. Test: `internal/sched/shape_pr_test.go`. Mark: PARITY.

**GH-9**
- Given: RED from CI.
- Then: a fix nudge with the reason and the digest (at most 4 KB, redacted) of the failed CI log (GH-21), up to 2, then
  `paused #n: … (worker <a> still open)`. The log goes in as the GH-21 digest; a log that cannot be read is warned
  about and the digest says so.
- Source: `loop.sh:237-266`. Test: `internal/forge/github/workflows_test.go`, `internal/prompt/handover_test.go`, `internal/sched/shape_pr_test.go`. Mark: CHANGES (C-BUDGET).
  After 2 fix rounds in a run, a fresh run starts with a handover; after 3 runs, `paused`. A fresh run that reports the same head with the same red check is GH-32, not another round.

**GH-10**
- Given: a review-only RED.
- Then: the review nudge carries the review comment's whole text, Blockers first, then Findings (the gate's reasons if it is unreadable), does not use the fix budget, up to 3, then `paused`, the detail listing the open blockers.
- And: a review text already nudged on the same PR head is not nudged again and not counted; the gate reads the PR again every 30 s (20 times, then `paused`) until a new head or a new review text arrives. Exactly one nudge goes out per review text and head.
- Source: `loop.sh:237-266`. Test: `internal/prompt/handover_test.go`, `internal/review/review_test.go`, `internal/sched/shape_pr_test.go`. Mark: CHANGES (C-BUDGET), same as GH-9.

**GH-11**
- Given: an analysis DONE PR that is GREEN but changes more than docs.
- Then: `ready` for the owner's go, no merge.
- Source: `loop.sh:472-476`. Test: `internal/sched/analysis_test.go`. Mark: PARITY.

**GH-12**
- The docs-only rule: the file list is non-empty and every path matches `^docs/|\.md$`, except any `CLAUDE.md`
  and anything under `.claude/` (that counts as code).
- Source: `lib.sh:26-34`. Test: `internal/gate/gitea_test.go`, `internal/sched/analysis_test.go`. Mark: PARITY.

**GH-13**
- Given: a GitHub DONE PR that is GREEN.
- Then: it merges without the owner (merge grant).
- Source: `loop.sh:477`, `SKILL.md` ground rules. Test: `internal/sched/shape_pr_test.go`. Mark: PARITY (owner decision: GitHub
  auto-merges on green).

**GH-14**
- Given: a DONE line without a PR number, a PR that another lane's worker claims, or a PR that heads the base
  branch.
- Then: `blocked` with the line, never gated or merged.
- Source: `loop.sh:378-395`. Test: `internal/api/report_routes_test.go`, `internal/forge/github/read_test.go`, `internal/report/report_test.go`, `internal/sched/shape_pr_test.go`. Mark: CHANGES (C-REPORT).
  `fanin_report` carries the PR number; fanin checks that the PR's head is the run's branch.

**GH-15**
- Given: a task that names `pr` or `branch`, and a run that reports a PR.
- Then: the PR must be the task's `pr` and its head the task's `branch`; any other is `blocked`, never gated. The
  task's own PR and branch pass the head check.
- Source: —. Test: `internal/sched/shape_pr_test.go`. Mark: CHANGES.

**GH-16**
- Given: a worker of a PR task reports `pushed` (a branch, no PR).
- Then: the first such report of the task sends one `nudge-pushed` back to the run (open the PR, report
  `done_pr`), the run works again and its timers rearm; a `done_pr` after it is gated as usual, without the
  owner. A second `pushed` report of the task goes to the owner: `needs_owner` with `reported pushed without a
  PR` and its question (OA-16).
- Source: owner addition 2026-11-30 (a worker that forgot the PR was blocked at once). Test:
  `internal/sched/shape_pr_test.go`. Mark: CHANGES.

**GH-19**
- Given: a worker of a PR task got `nudge-secure` after a stall and reports `pushed` (it only waited on a long local
  verification).
- Then: `nudge-secure` is worded per task kind (`nudge-secure-pr` for a PR task: push and carry on, no report). The
  `pushed` report is an intermediate safe point: one `nudge-secured` (carry on, open the PR, report `done_pr`) sends
  the run back to work with its timers rearmed, without using the `nudge-pushed` of GH-16; the task stays live and
  the owner is not asked.
- Source: a PR task blocked as pushed without a PR after it waited on its verification. Test:
  `internal/sched/shape_pr_test.go`. Mark: CHANGES.

**GH-17**
- Given: a GitHub head that is red for more than one reason: a conflict with the base, failed checks, a review
  that is not ready.
- Then: the gate's RED names all of them; the worker gets one nudge with every reason, the review comment's text
  and the failed step's log, and it counts as one fix round, never as a fix round plus a review nudge.
- Source: the journal (a fix nudge for CI, then a separate review nudge for the same head). Test:
  `internal/gate/github_test.go`, `internal/sched/shape_pr_test.go`. Mark: CHANGES.

**GH-18**
- Given: a worker of a PR task whose PR is known (the run reported `done_pr` before, or the task names `pr`)
  reports `pushed`, e.g. after it pushed review fixes to that PR.
- Then: the report is stored as `done_pr` for that PR and gated again; a `pushed` without a known PR keeps GH-16.
  The red-PR nudges ask for no report (GH-59).
- Source: the journal (a task was blocked as pushed without a PR after a review nudge). Test:
  `internal/report/report_test.go`. Mark: CHANGES (GH-59).

**GH-20**
- Given: a gate that cannot reach a verdict: fanin's review failed on every attempt on one head, or a required
  status check nobody posts (GitHub `EXPECTED`) keeps the PR pending past the wait limit.
- Then: the forge reads an `EXPECTED` status as a pending check marked expected; the wait limit ends RED with cause
  `unposted`, `required check <name> never posted after <n> waits` (GitHub, nothing running: `never started on <sha>` after `required_wait` is scoped to its PR instead, GH-59; runs that ended in `startup_failure` are a forge outage instead, GH-56). The scheduler sets one `stop` hold on the
  project (or reuses the active one) and moves the task to `needs_owner` with one question that names the cause
  and `fanin hold lift <id>`. No fresh worker of that project starts, not even one the one-open-PR cap lets through;
  other projects go on; more ticks ask no second question and set no second hold. The lift starts the project's
  next task.
- Source: owner addition 2026-12-01 (a failed review freed the slot and the next task started from the base).
  Test: `internal/forge/github/read_test.go`, `internal/gate/github_test.go`, `internal/gate/wait_test.go`,
  `internal/sched/broken_gate_test.go`. Mark: CHANGES.

**GH-21**
- Given: a RED from CI whose failed run log fanind can read.
- Then: fanind parses the log in Go into a digest of at most 4 KB: per failing step the job, the step, the failing
  test identifiers (`go test`, pytest, Playwright, phpunit and jest output), their assertion lines (GH-52) and the
  last lines of the step's log. The fix nudge
  carries the digest instead of a raw log tail. Each failing test is also reported once per task to the
  suspect-test table (BR-2), so a test that fails in two unrelated tasks queues one fix task without a model. A log
  that cannot be read gives a digest that says so, with the cause; the nudge still goes out.
- Source: owner addition 2026-12-02 (workers spent turns fetching and reading full logs). Test:
  `internal/digest/digest_test.go`, `internal/sched/shape_pr_test.go`. Mark: CHANGES (GH-9).

**GH-22**
- Given: a PR whose checks are pending, on GitHub or Gitea; and a project that lists `gate.required_checks`.
- Then: the gate tells the pending checks apart. A check that waits for a runner (GitHub check run not
  `IN_PROGRESS`, Gitea status `pending`) is queued; one that runs (GitHub `IN_PROGRESS`, Gitea `running`) is running.
  The PENDING verdict counts both and reports the age of the oldest of each (`queued 2, oldest 12m0s; running 1,
  oldest 3m0s`); a check without a time has no age. With nothing running the wait is `checks queued`, and a limit
  reached then is `still checks queued after <n> waits|polls`. A required check that is not in the head's checks
  (or is `EXPECTED`) is `never started`: the verdict is PENDING `required checks not started` naming it in
  `Result.Unposted`, and the wait limit ends RED `unposted` (`required check <name> never posted after <n> waits`
  on GitHub, `… polls` on Gitea) instead of waiting for ever.
- `fanin doctor` warns (`job-timeouts`, status `warn`, no failure) about each workflow job of a local project's
  `.github/workflows` and `.gitea/workflows` without `timeout-minutes`; a job calling a reusable workflow counts as
  set; a workflow file that cannot be parsed fails the row.
- Source: owner addition 2026-12-02 (a queued job with no runner looked like a running one). Test:
  `internal/gate/phases_test.go`, `internal/forge/github/read_test.go`, `internal/forge/gitea/read_test.go`,
  `internal/doctor/doctor_test.go`. Mark: CHANGES.

**GH-23**
- Given: a GitHub PR whose required checks passed and a pending check that `gate.required_checks` does not list (such
  as GitHub's `CodeQL` code-scanning results check, which can stay queued for hours); the project lists at least
  one required check.
- Then: the PENDING reason and the gate log name every pending check (`pending: build, lint`). A pending check
  outside `gate.required_checks` holds the gate (`advisory checks pending`) for `gate.github.advisory_wait` (default
  20 m, from its first sighting, using up no `max_waits`), then the gate goes on: the verdict is reached as if it
  were absent and lists it as `Result.Advisory`, shown as `advisory, not waited for: <names>`. Required pending
  checks keep waiting up to the wait limits, and a failed check is RED at once. Without `gate.required_checks`
  every check counts as required.
- Source: owner addition 2026-12-02 (a queued `CodeQL` check held the gate for 1.5 h). Test:
  `internal/gate/advisory_test.go`. Mark: CHANGES.

**GH-24**
- Given: a GitHub PR head whose rollup holds several runs of one check name, such as a green run and a cancelled
  run of a superseded workflow run (concurrency `cancel-in-progress`, a re-triggered workflow).
- Then: the gate judges the newest run per check name. A cancelled run is not red when another run of the check
  exists on the head; of the other runs the newest counts, so a red newest run stays red over a green older one and a
  green newest run beats a red older one. A check whose only run is cancelled is still RED (`ci cancelled`).
- Source: owner addition 2026-12-03 (a green head kept RED for 15 fix rounds because of a cancelled
  superseded run). Test: `internal/gate/github_test.go`. Mark: CHANGES.

**GH-25**
- Given: a GitHub PR head whose rollup holds several runs of one check name, one of them cancelled, each with a
  start time.
- Then: the run that started last counts. A cancelled run with a newer run (pending or green) is ignored, so the
  verdict is PENDING or GREEN and no fix nudge goes out; a cancelled run that is the latest on the head is RED
  (`ci cancelled`), so a timeout or a manual cancel is not swallowed. Cancelled runs of an older head are not in
  the rollup of the head and never count.
- Source: owner addition 2026-12-04 (half of all RED verdicts and fix nudges in one project came from a run
  cancelled by a newer run of the same check). Test: `internal/gate/github_test.go`. Mark: CHANGES.

**GH-27**
- Given: a GitHub head (open PR or merged branch) whose rollup holds several runs of one check name and workflow, with start and completion times.
- Then: of finished runs the one with the latest completion counts; a run in progress beats an older finished one by its start. An older failure superseded by a newer pass is green, an older pass followed by a newer failure is red, an older failure beside a newer run in progress is pending, and one name from two workflows stays two checks. The post-merge verdict reads the same reduction.
- Source: owner addition 2026-12-07 (PR #659: a failed first run of the screenshots comment check kept the head RED beside the passing rerun). Test: `internal/forge/latest_test.go`. Mark: CHANGES.

**GH-26**
- Given: a GitHub PR head whose rollup lists several runs of one check (same workflow, same name), such as three
  cancelled runs of a superseded workflow run beside the green latest ones after a title edit.
- Then: the forge read hands out one run per workflow and check, the one that started last, so the gate and the
  review evidence both see it. An older cancelled run beside a newer success is green; a newer cancelled run after an
  older success stays cancelled; a lone cancelled run stays cancelled; one name in two workflows is two checks.
- Source: owner addition 2026-12-04 (a head kept RED on cancelled older runs and the task burned its fix budget).
  Test: `internal/forge/github/read_test.go`, `internal/review/evidence_test.go`. Mark: CHANGES.

**GH-27**
- Given: a GitHub PR head on which a check that the base branch's protection or rulesets require never ran (a merge
  of `main` into the branch got no `ci` and no `render` run, only CodeQL and fanin's own statuses).
- Then: the gate reads the required checks of the base branch (rulesets and branch protection, next to
  `gate.required_checks`; cached per project for 10 minutes; an unreadable answer is a gate error, never "none"). A
  required check absent on the head is PENDING `required checks not started`, never GREEN. After
  `gate.github.required_wait` (default 15 m) without a run the gate ends RED `never_started` with `required check
  <name> never started on <sha>` (`required checks <a>, <b> …` for more), which holds only that PR (GH-59). A merge the
  base branch policy refuses (`the base branch policy prohibits the merge`, `forge.ErrMergePolicy`) reads the gate
  again instead of going to `needs_owner`; a second refusal of the same head with the gate green asks the owner.
- Source: owner addition 2026-12-04 (#211, head 6e3bbbb: GREEN, then `gh pr merge` refused by the base branch
  policy). Test: `internal/gate/required_test.go`, `internal/forge/github/required_test.go`,
  `cmd/fanind/required_test.go`, `internal/sched/merge_serial_test.go`. Mark: CHANGES.

**GH-29**
- Given: a GitHub PR head on which a required check has not started (the aggregating job waits for its needs or
  for a busy runner) while a workflow run of the head is queued or in progress.
- Then: the gate does not end RED `never started`, however long the run's last update lies back (a run waiting on
  runners does not update). `gate.github.required_wait` ends the wait only when no run of the head is queued or in
  progress; the gate then keeps waiting under `max_waits` and `watch_timeout`, so no project `stop` hold is set
  while the run is alive. With no active run the wait starts at the first sight as in GH-27. An unreadable run list
  is a gate error, never "no runs".
- Source: owner addition 2026-12-05 (#426, #434: a project stop hold on a head whose run was in progress with jobs queued).
  Test: `internal/sched/gate_control_test.go`, `internal/gate/required_test.go`, `internal/forge/github/workflows_test.go`. Mark: CHANGES.

**GH-28**
- Given: the first read of a reported PR's head (before the gate) fails.
- Then: a transient error (`forge.ErrNetwork`: transport failure, HTTP 5xx, gh's `GraphQL: Something went wrong while
  executing your query`) reads the head again on the injected clock with doubling backoff (60 s, 2 min, …), at most 5 reads in all; the last error
  then goes to `needs_owner`. A permanent error (`forge.ErrAuth`, `forge.ErrNotFound`, anything unclassified) goes to
  `needs_owner` at once. Only the forge API read is repeated, never CI checks or tests. The reconcile pass never disarms the retry timer of
  a reported run.
- Source: owner addition 2026-12-05 (#257). Test: `internal/sched/gate_control_test.go`, `internal/sched/shape_pr_test.go`,
  `internal/sched/shape_pr_gap_test.go`, `internal/forge/github/read_test.go`. Mark: CHANGES.

**GH-29**
- Given: the changed-files read of a green PR (merge policy `go`) fails.
- Then: a transient error (`forge.ErrNetwork`) gates the task again with the GH-28 doubling backoff, at most 5 reads
  in all; the last error then goes to `needs_owner`. A permanent error goes to `needs_owner` at once.
- Source: owner addition 2026-12-05 (#421). Test: `internal/sched/merge_policy_test.go`. Mark: CHANGES.

**GH-31**
- Given: a worker reports `done_pr` for a PR whose head is a branch other than the run's (it opened the PR from a new
  branch and switched its worktree to it), and no other live task claims the PR.
- Then: the head becomes the run's branch and, when the task names no branch, the task's, so the gate runs and the
  next run's worktree is prepared on that branch instead of failing `worktree: in use`.
- Source: owner addition 2026-12-05 (#301). Test: `internal/sched/shape_pr_test.go`. Mark: CHANGES.

**GH-32**
- Given: a run reports `done_pr` and the gate is RED on CI, the PR head and the failed checks being those an earlier
  run of the task already got red.
- Then: no run starts on that head. When the failed checks are red on the base branch too, a ci hold opens on one fix
  task (an existing `fix red CI on <base>: <checks>` task, else a new one) and the task pauses until that fix merges.
  A check the base passes is the diff's own: the report is answered as in GH-109. With an edited PR text it is gated and
  gets one more fix round with the log digest, and a second repeat goes to the owner with the failing tests (GH-53). An unreadable base goes to the owner, never to a verdict. The decision is one `gate_verdict` event with
  `repeat` set and the failed checks in `red`; a new head is no repeat (GH-33 judges the same cause there).
- Dedupe: queueing a `fix red CI on <base>: <checks>` task while an open task of the project fixes the same checks is
  refused with a pointer to that task.
- Source: owner addition 2026-12-05 (#581). Test: `internal/sched/repeat_red_test.go`, `internal/intake/intake_test.go`. Mark: CHANGES.

**GH-33**
- Given: a PR task whose CI goes red and whose red cause is the same as in the task's previous red CI verdict. The
  cause is, per failed check, the check name with the failing step and the normalised first error line of the
  failed CI log (timestamps and the `##[error]` marker stripped, line and column numbers kept); a matrix job's
  unrelated steps are different causes. A check the log does not name, or an unreadable log, keeps the plain check
  name as its key.
- Then: no fix nudge. The task gets exactly one run on the project's `model_rules.upgrade` model (the AW-39 diagnosis
  run) with the failure analysis in its handover, recorded as `worker_nudged` `diagnosis` and
  `breaker_opened` `diagnosis: <checks>`. The same cause again, or without a diagnosis run to start, waits for the open
  fix tasks of the failing tests (GH-101), else pauses the task
  with an owner question and one `breaker_opened` `paused: <checks>`; the question names the step and error line
  that repeat, recommends `resume` (never `cancel`), is never auto-answered and carries the failing tests (GH-53).
  A red with another cause takes the normal nudge path.
- Source: owner addition 2026-12-06. Test: `internal/sched/breaker_test.go`. Mark: CHANGES.

**GH-34**
- Given: `gh` answers a GitHub call with a primary limit (`API rate limit exceeded` or `already exceeded`, HTTP
  403/429 with `x-ratelimit-remaining: 0`) or a secondary limit (`secondary rate limit`, `retry-after`).
- Then: the client's error wraps `forge.ErrRateLimited` (never `forge.ErrAuth`, even on an HTTP 403) and carries the
  reset: `retry-after`, else `x-ratelimit-reset`, else `forge.RateLimitDefaultWait`, never beyond
  `forge.RateLimitMaxWait`. The `gh auth status` hint stays on auth errors only. A secondary limit surfaces only
  after its retries (GH-96, GH-97); a primary one at once.
- Source: owner addition 2026-12-06 (#619). Test: `internal/forge/github/ratelimit_test.go`. Mark: CHANGES.

**GH-35**
- Given: any scheduler step that reads the forge (building the gate target, the head read, PR hygiene, the scope post
  and file reads, the changed-files read) fails with `forge.ErrRateLimited`.
- Then: the task keeps its state and no owner question opens. A `forge_rate_limited` event names the wait ("forge
  rate limited until HH:MM UTC"), and the step starts again through the injected clock at the reset plus
  `gate.RateLimitMargin` (GH-106). The gate's own status and files reads wait as GH-94 says. The wait counts no read
  toward `gate.MaxReadErrors`. An auth failure still asks the owner.
- Source: owner addition 2026-12-06 (#619). Test: `internal/sched/rate_limit_test.go`. Mark: CHANGES.

**GH-36**
- Given: one forge account hit a rate limit.
- Then: its client keeps one shared backoff: every later `gh` call of the account fails with the same rate limit
  without running `gh`, until the reset, so no task keeps hitting the limit. `fanin status` and `fanin overview`
  print `forge <name> rate limited until HH:MM UTC` while it lasts (snapshot `forge_limits`).
- Source: owner addition 2026-12-06 (#619). Test: `internal/forge/github/ratelimit_test.go`,
  `cmd/fanin/cmd_status_test.go`. Mark: CHANGES.

**GH-37**
- Given: fanind runs with GitHub forges.
- Then: after a successful `gh` call, at most once per `forge.BudgetCheckInterval`, the client reads `gh api
  rate_limit` (free) and logs `forge: API budget low` with the resource (`core`, `graphql`), `remaining` and `limit`
  for each resource below `forge.BudgetLowThreshold`, so the cause of a high spend is visible. The same read logs
  `forge: API calls` at info with `core_remaining`, `core_reset`, `graphql_remaining`, `graphql_reset` and `calls`, the `gh`
  calls per operation since the last report (REST paths as templates such as `gh api repos/{repo}/pulls/{n}/files`).
- Source: owner addition 2026-12-06 (#619); call counts owner task fanin-1072. Test:
  `internal/forge/github/ratelimit_test.go`, `internal/forge/github/secondary_test.go`. Mark: CHANGES.

**GH-64**
- Given: a worker's idle or stalled pane (herdr or hc), or the output of a failing `claude -p` run (review, verify,
  arbiter), shows Claude's usage-limit notice in its last `quota.NoticeLines` lines: `5-hour limit reached ∙ resets
  3pm`, `weekly limit reached ∙ resets Mon 9am`, `usage limit reached` or `Claude AI usage limit reached|<epoch>`.
- Then: the event carries the notice line (`RunEvent.Quota`), the headless error wraps `quota.ErrLimited`. The
  reset is the epoch, else the next such clock time in the zone the notice names (else the host's), else
  `quota.DefaultWait` from now; never before now plus `quota.MinWait`, never beyond `quota.MaxWait` (5 h), so a
  longer limit is probed again. A notice higher up in the scrollback is no notice.
- Source: owner task fanin-861 (2026-12-12). Test: `internal/runtime/quota/quota_test.go`,
  `internal/runtime/herdr/observe_test.go`, `internal/runtime/hc/observe_test.go`,
  `internal/runtime/headless/headless_test.go`. Mark: NEW.

**GH-65**
- Given: a live Claude run whose idle or stalled event carries the usage-limit notice.
- Then: fanind opens (or extends) one daemon-wide Claude quota backoff to the reset and holds the run: it stays
  live, its task stays `running`, no nudge is sent, no ladder count (`FooterWaits`, `ContinueNudges`,
  `SecureNudges`, `Stalls`) moves, no `needs_owner`, no handover. Its stall, worker_timeout and await timers that
  fall due during the hold move to the reset, and the held time is added to its worker_max_wall. A
  `model_quota_limited` event names the reset (`claude quota exhausted until HH:MM UTC`).
- Given: an idle without the notice while no backoff lasts.
- Then: the silent-stop ladder of AW-11 runs unchanged.
- Source: owner task fanin-861 (2026-12-12). Test: `internal/sched/quota_test.go`. Mark: NEW.

**GH-66**
- Given: the Claude quota backoff lasts.
- Then: no project fills a slot (no pick, no new run), no fanin review, verify or arbiter run starts (the gate is
  read again at the reset), and every other Claude run that stops or stalls is held as in GH-65 with no ladder
  step. A nudge other than the ladder's (a fix round, a review nudge) is not sent and counts nothing; it is sent,
  and counted, at the reset in place of the resume nudge. No fix round, review attempt, verify attempt or
  `max_runs_per_task` is spent.
- Source: owner task fanin-861 (2026-12-12). Test: `internal/sched/quota_test.go`. Mark: NEW.

**GH-67**
- Given: the reset of the Claude quota backoff passes (`quota_resume` timer of each held run).
- Then: each held run gets one `nudge-quota-resumed` ("the usage limit has lifted, carry on where you stopped"),
  or its deferred nudge, and a fresh stall window; then the loop fills slots again. A run that shows the notice
  again extends the backoff and is held again, without a ladder step. A resume timer that fires while an extended
  backoff lasts waits for the new reset.
- Source: owner task fanin-861 (2026-12-12). Test: `internal/sched/quota_test.go`. Mark: NEW.

**GH-68**
- Given: a fanin review, verify or arbiter run fails with `quota.ErrLimited`.
- Then: the backoff opens or extends as in GH-65; the run counts toward no `ReviewAttempts` or `VerifyAttempts`,
  an escalated arbiter run asks no owner, and the gate is read again at the reset.
- Source: owner task fanin-861 (2026-12-12). Test: `internal/sched/quota_test.go`. Mark: NEW.

**GH-69**
- Given: the Claude quota backoff lasts.
- Then: `fanin status` and `fanin overview` print `claude quota exhausted until HH:MM UTC` (snapshot
  `model_limits`), the owner gets one notification per backoff (not a question; an extension or a re-probe within
  `quota.EpisodeGap` of the last reset sends none), and `fanin_model_quota_limited_total` counts each backoff.
- Source: owner task fanin-861 (2026-12-12). Test: `internal/sched/quota_test.go`,
  `cmd/fanin/cmd_status_test.go`. Mark: NEW.

**GH-70**
- Given: fanind starts with a `needs_owner` task blocked as `no status` whose live latest run's stored tail shows
  the usage-limit notice.
- Then: the task goes back to `running`, its stuck question closes and the run is held as in GH-65 until the
  reset, where it gets the resume nudge. Without the notice the task stays blocked.
- Source: owner task fanin-861 (2026-12-12). Test: `internal/sched/quota_test.go`. Mark: NEW.

**GH-38**
- Given: a CI log that ends in a go test timeout (`panic: test timed out after 10m0s`) with the hung tests listed
  under `running tests:`.
- Then: the digest of the step has kind `timeout` and names the hung tests with their durations, qualified by the
  package of the following `FAIL<TAB><pkg>` line; its excerpt is the panic line and the `running tests:` block, not
  the end of the goroutine dump. The rendered digest opens with one headline (the limit, the hung tests, the hint that
  goroutines parked in `t.Parallel()` only wait). A log cut to `forge.FailLogMax` keeps the timeout block in front of
  its tail. The automatic ci-hold fix task reads the failed run of the red base head and carries the rendered digest
  in its prompt and the test names (at most 3) in its title after the `fix red CI on <base>: <checks>` prefix; an unreadable log still
  creates the task and its prompt says so. The suspect-test fix task carries the digest of the log that named the
  test. `Digest.Cause().Key()` is one stable string of checks, kind and sorted tests, the same for any log order.
- Source: owner addition 2026-12-06 (four fix runs chased a test parked in `t.Parallel()`). Test:
  `internal/digest/digest_test.go`, `internal/forge/github/workflows_test.go`, `internal/sched/ci_hold_digest_test.go`.
  Mark: CHANGES (GH-21).

**GH-39**
- Given: a PR task is running with a known PR (an earlier `done_pr` named it) and the worker pushes a new head
  without any report.
- Then: the next reconcile pass reads the PR head; a head other than the task's `gated_head` starts a gate turn on
  it, as if `done_pr` had come: the run goes to `reported`, the task to `gating`, and one `gate_started` event and
  the new `gated_head` are written in one transaction. A head equal to `gated_head` starts nothing. A gate start
  that fails on the store, before or after the run went to `reported`, starts nothing; the next pass gates the head.
  A head the run did not push is GH-105, a turn that ends before its gate GH-104.
- Source: owner addition 2026-12-05 (#460, #560). Test: `internal/sched/head_gate_test.go`,
  `internal/sched/head_faults_test.go`. Mark: CHANGES.

**GH-40**
- Given: a forge webhook delivers a `push` of a branch, and the reconcile pass then reads the same head.
- Then: the push is only a trigger: fanind reads the head from the forge (never the payload sha) for each open PR
  task of the webhook's project whose run branch is the pushed one, and starts one gate turn for the new head; the
  reconcile pass on that head starts none, so the task has exactly one `gate_started` per head. A new head on a
  gating task starts a fresh gate turn on it once no gate turn or merge is in flight. A push that comes while
  a head read of the task is in flight is read again when that read ends, so it is never lost. Tag pushes and
  branch deletions are ignored.
- Source: owner addition 2026-12-05 (#460, #560). Test: `internal/sched/head_gate_test.go`,
  `internal/intake/push_test.go`. Mark: CHANGES.

**GH-41**
- Given: the gate was started on a head without a report, and the worker then reports `done_pr`.
- Then: no second gate turn starts; `done_pr` keeps working unchanged for a task that is still running. The same holds
  for the `done_pr` of a fresh run that worked on while its task was gated on an earlier run's head (GH-105).
- Source: owner addition 2026-12-05 (#460, #560). Test: `internal/sched/head_gate_test.go`. Mark: CHANGES.

**GH-42**
- Given: the head read of a head trigger fails (the forge or the gate target is unreadable).
- Then: fanind logs an error and starts nothing; no verdict is recorded and the task keeps its state. The next
  reconcile pass reads again.
- Source: owner addition 2026-12-05 (#460, #560). Test: `internal/sched/head_gate_test.go`. Mark: CHANGES.

**GH-43**
- Given: fanind restarts after a head-triggered gate start.
- Then: `task_loop.gated_head` survives the restart, so the same head starts no second gate turn.
- Source: owner addition 2026-12-05 (#460, #560). Test: `internal/sched/head_gate_test.go`,
  `internal/store/loop_test.go`. Mark: CHANGES.

**GH-44**
- Given: a gate turn starts on a head of a GitHub project with `gate.review_parallel` true (the default).
- Then: fanind starts the review of that head at once under a review lease and waits for CI in parallel. The task is
  green only when CI and a ready `fanin/review` are both green on the same head; a ready review with CI still
  pending keeps the gate pending, and the head is reviewed once.
- Source: arch review E09 (#560). Test: `internal/sched/review_parallel_test.go`, `internal/gate/github_test.go`.
  Mark: CHANGES.

**GH-45**
- Given: CI of the head goes red while its parallel review still runs.
- Then: the worker gets the fix nudge; going back to work cancels the review (its context is cancelled and its lease
  ends), and its late result is dropped by the lease token mismatch: no `review_posted`, no blockers, no second
  nudge.
- Source: arch review E09 (#560). Test: `internal/sched/review_parallel_test.go`. Mark: CHANGES.

**GH-46**
- Given: the parallel review posts blockers (a red `fanin/review`) while CI of the same head is pending.
- Then: the gate is RED with cause review at once and the worker gets the review nudge without waiting for CI. A red
  check and a red review of the same head go to the worker in one nudge (GH-17).
- Source: arch review E09 (#560). Test: `internal/sched/review_parallel_test.go`, `internal/gate/github_test.go`.
  Mark: CHANGES.

**GH-47**
- Given: a new head is seen while the review of the older head runs.
- Then: the older review is cancelled; no review starts until it has returned, its late result is dropped by the
  lease token mismatch (logged, no `review_posted`), and the new head is then reviewed in parallel with its CI.
- Source: arch review E09 (#560). Test: `internal/sched/gate_control_test.go`, `internal/sched/review_parallel_test.go`. Mark: CHANGES.

**GH-48**
- Given: a project sets `gate.review_parallel: false`.
- Then: the old order holds: the review starts only after CI of the head is green, and a red review while CI runs
  waits for CI.
- Source: arch review E09 (#560). Test: `internal/sched/review_parallel_test.go`, `internal/gate/github_test.go`,
  `internal/config/config_test.go`. Mark: CHANGES.

**GH-49**
- Given: a project with an active ci hold on base checks `<checks>` and its fix task, and a run that reports
  `done_pr` whose gate is RED on CI only.
- Then: when every red check of the PR is one the hold names, the task pauses on the hold before any nudge: one
  suspect wait per check (key `check:<name>`, fixed by the hold's fix task), detail `parked on ci hold <id> until fix
  <task> merges or the base is green: red only on <checks>`. No nudge, no fix round and no diagnosis run is spent;
  the run stays reported and the worker stays open. A PR red on another check, red for another cause, or whose
  failed-step digest names a test the hold's cause does not name (both naming tests) is red on its own and takes
  the normal fix round. An unreadable hold is an error; an unreadable log names no test of its own.
- Source: owner task fanin-608 (2026-12-06). Test: `internal/sched/hold_park_test.go`. Mark: CHANGES.

**GH-50**
- Given: tasks parked on a ci hold as in GH-49.
- When: the hold is lifted, by the merge of its fix PR or by a green base.
- Then: each such task is moved on once and its waits are forgotten. A task whose worker is still open with its
  reported `done_pr` runs again (`gate_retried`): the head is read, tidied (catch-up of the base) and gated anew on
  the same run; the catch-up's new head is what can go green, the red head itself stays red (GH-83). A task whose worker is gone is queued again and continues on a new run. A task the owner already
  moved on is only forgotten.
- Source: owner task fanin-608 (2026-12-06). Test: `internal/sched/hold_park_test.go`. Mark: CHANGES.

**GH-51**
- Given: a gate verdict whose summary is long, e.g. a red PR with 40 advisory checks.
- When: fanind stores it as a `gate_verdict` event.
- Then: the structured record is stored whole (up to `model.VerdictCap`, 4000 bytes) and parses. A summary that would
  exceed the cap is shortened before encoding, so the JSON stays valid; failed checks are never cut (an error). A gating
  task whose latest verdict still cannot be parsed reads the gate again instead of stalling; the new verdict replaces it.
- Source: owner task fanin-645 (2026-12-06). Test: `internal/model/verdict_test.go`, `internal/store/verdict_detail_test.go`,
  `internal/sched/gate_go_test.go`. Mark: CHANGES.

**GH-52**
- Given: a red CI run whose failed log comes from phpunit, jest or `go test`.
- Then: the digest names each failing test (phpunit `Class::method`, jest `describe › test`, `go test`
  `pkg.TestName`), the test files the log names, and the assertion lines that say why: the message and the
  expected/actual diff of each failure (phpunit `-`/`+` lines and `Failed asserting …`, jest `Expected:`/`Received:`,
  `go test` `file_test.go:N: …`). Summary lines, coverage noise and code frames are left out. The lines are bounded:
  at most `digest.MaxAssertLines` (40) per step and `digest.AssertBlockLines` (10) per failure, each cut at
  `digest.MaxLine`, and the whole digest stays within `digest.MaxBytes` (4 KB), the first failures first. A digest
  without a step renders nothing.
- Source: owner task fanin-690 (2026-12-07). Test: `internal/digest/assertions_test.go`. Mark: CHANGES (GH-21).

**GH-53**
- Given: a PR task whose CI stays red on the same cause after a fix round and a diagnosis run (GH-33), or on the same
  head after a fix round (GH-32).
- Then: the fix round, the diagnosis run's handover (section `Failed CI log`) and the run resumed from the owner
  question carry the GH-52 digest of the failed log. The owner question names the first failing tests
  (`failing: …`) and their first assertion lines (`assertion: …`). A diagnosis run whose first report is on the head
  from before the diagnosis (gated, or answered as in GH-109) and states no blocker is named: `the diagnosis run failed: it reported without a push or
  a stated blocker`. When every failed step names failing tests in test files inside the task's `allowed_paths` (a
  task without a scope owns every test), the question of GH-32 recommends `resume`; otherwise (a timeout, a check
  without test names, a file outside the scope, an unreadable log) it keeps `cancel`. The question of the GH-33
  breaker always recommends `resume`. The question is
  never auto-answered; no gate check is loosened and a red head is never merged.
- Source: owner task fanin-690 (2026-12-07). Test: `internal/sched/breaker_failures_test.go`. Mark: CHANGES (GH-32,
  GH-33).

**GH-54**
- Given: a local GitHub project whose repo has files under `.github/workflows`.
- Then: `fanin doctor` reads the token's scopes (`gh api -i user`, header `X-OAuth-Scopes`) into a `token-scope` row.
  `workflow` missing fails the row and names the fix (`gh auth refresh -s workflow`); present is ok; a token that
  reports no scopes is `skip`; an unreadable call fails. A repo without workflows gets no row.
- Source: owner task fanin-715. Test: `internal/doctor/doctor_test.go`, `internal/forge/github/scopes_test.go`. Mark: NEW.

**GH-55**
- Given: a gate read (required checks, PR) whose `gh` call is cut off by a fanind shutdown or killed by a signal.
- Then: a read cancelled by the context asks the owner nothing and leaves the task gating, so the gate reads again
  after the restart. A `gh` killed by a signal (exit below 0) is a transient forge error (`ErrNetwork`), not an auth
  failure. The "check that gh is authenticated" hint appears only on an error that points at auth (`ErrAuth`).
- Source: owner task fanin-722. Test: `internal/forge/github/required_test.go`, `internal/sched/ask_retryable_test.go`.
  Mark: NEW.

**GH-56**
- Given: a GitHub PR head whose required checks never started because its workflow runs ended in `startup_failure`
  (a forge CI outage), with nothing else running on the head.
- Then: the gate ends RED with cause `forge_outage` (`forge CI outage: workflow run <id> ended in startup_failure on
  <sha>`) instead of `unposted`. The scheduler sets one `merge` hold on the project (workers keep starting), asks the
  owner nothing, and polls the forge's public status page (`gate.github.status_url`, component
  `gate.github.status_component`) every `gate.github.status_interval` (default 5 m). Not operational or unreadable
  keeps the hold and polls again. Operational reruns the head's failed runs once, lifts the hold and reads the gate
  afresh. A `startup_failure` on the same head after that one rerun is a broken gate: the `stop` hold and the owner
  question of GH-20. Each step is a `forge_outage` event (`held`, `degraded`, `rerun`, `lifted`, `persisted`). Without
  a status reader the outage is a broken gate. A task that leaves gating during the outage (a cancel) leaves no
  merge hold: the reconciliation pass lifts it.
- Source: owner task fanin-733 (a GitHub Actions outage set a stop hold the owner had to lift by hand). Test:
  `internal/forge/health_test.go`, `internal/forge/github/workflows_test.go`, `internal/gate/outage_test.go`,
  `internal/sched/outage_test.go`, `cmd/fanind/outage_test.go`. Mark: NEW.

**GH-57**
- Given: a gating task whose forge reads fail with a network failure (`forge.ErrNetwork`: connection refused, DNS,
  timeout, 5xx), before or during a wait on pending checks.
- Then: the failure is transient. The task stays gating; the gate reads again on `gate_retry` with backoff from 60 s,
  doubling, capped at 10 min, and the failures use up neither a wait (GH-7) nor a read error (GH-6). The first good
  read clears the outage and the gate goes on to its real verdict, with no question. An outage that lasts
  `gate.network_outage` (default 2 h) from its first failure ends the gate `gate unreachable` and asks the owner once,
  a retryable question with `retry gate` recommended. A read refused as `forge.ErrAuth` or `forge.ErrNotFound` asks at
  once.
- Source: owner task fanin-760 (honeycomb-260: a short api.github.com outage sent a healthy PR to needs_owner with
  `cancel` recommended). Test: `internal/gate/wait_test.go`, `internal/sched/network_outage_test.go`. Mark: NEW.

**GH-58**
- Given: a RED from CI whose failed log names a failing test that would be recorded as a suspect (GH-21), and the
  base branch's CI (`Deps.MainTests`: the base head's checks, and its failed log when one is red).
- Then: before a "red outside the diff" fix task can be queued, the test is read on the base head. It passes on main
  (every check green, or the failed log names other tests; a red log naming none is unknown): the red belongs to the branch. The test is not recorded,
  no fix task is queued, and the fix nudge names the test and says it passes on main, so the cause is in the branch's
  own diff even when the test file is not; the `suspect_test` event carries the main head
  (`no fix task queued: <test> passes on main at <sha>; ...`). It fails on main too: the fix task queues as before
  under the same duplicate guard and the event says `<test> fails on main at <sha> as well`. A result that cannot be
  read (forge error, pending check, unreadable log) queues as before and logs `result of the suspect test on main unreadable`
  with the cause.
- Source: owner task fanin-787 (2026-12-08: a branch red in `TestNoStateLiteralsOutsideModel` queued a fix task whose
  worker found main green). Test: `internal/sched/main_tests_test.go`. Mark: CHANGES (GH-21).

**GH-59**
- Given: a GitHub PR head on which a required check is absent after `gate.github.required_wait` while every workflow
  run of the head has completed (none queued or in progress, none in `startup_failure`).
- Then: the gate compares the head with the base. A head behind the base (a branch older than a CI change that
  added the check) ends RED `behind` (`required check <name> never started on <sha>; the head is <n> commits behind
  <base>: merge <base> into the branch and push`): the worker gets that hint as a fix nudge from the fix budget, and
  no hold is set. A head current with the base ends RED `never_started`: the task goes to `needs_owner` with the
  reason, no `stop` hold is set and the project's other tasks start and merge. An unreadable run list or base compare
  is a gate error retried like any unreadable read, never a verdict.
- Source: owner task fanin-442 (2026-12-10, follow-up to #434: a project stop hold for one old branch that lacked a
  new CI workflow). Test: `internal/gate/required_test.go`, `internal/sched/never_started_test.go`. Mark: CHANGES
  (GH-20, GH-27).

**GH-60**
- Given: a red PR nudge (`nudge-fix`, `nudge-review`, `nudge-verify`, `nudge-conflict`, `nudge-regate`) rendered for a worker.
- Then: it asks only to push the fix to the PR branch; it never mentions `done_pr` or `fanin_report`.
- Source: arch review E01. Test: `internal/prompt/prompt_test.go`. Mark: CHANGES (GH-18).

**GH-61**
- Given: a PR task whose worker was nudged and pushes a fix without any report.
- Then: the head trigger (GH-39) gates the new head; no `result_reported` event is written for the fix round.
- Source: arch review E01. Test: `internal/sched/head_gate_test.go`. Mark: NEW.

**GH-62**
- Given: a task whose gate verdict, nudges and review rounds are recorded, then its event log is gone.
- Then: the stall check's verdict, the nudge counts and the next review round come from `task_loop` as before.
- Source: arch review E14. Test: `internal/sched/loopfacts_test.go`. Mark: NEW.

**GH-63**
- Given: a task without a `task_loop` row.
- Then: the latest verdict, the nudge count, the late PR check and the review end are errors wrapping
  `store.ErrNotFound`, never a default decision; no review event is written.
- Source: arch review E14. Test: `internal/sched/loopfacts_test.go`. Mark: NEW.

**GH-64**
- Given: a task's run reports a PR whose head is not the task's own branch or PR (GH-15) and is no other task's, a
  PR the task did not name.
- Then: the task is `needs_owner` with a non-retryable `stuck` question: `adopt branch <head>` (recommended; the task's
  branch and PR and the run's branch become the PR's, the PR is gated again), `close PR, keep branch` (the task is
  queued again on its own branch; the owner closes the PR) and `cancel`; never `retry gate`. fanin never auto-answers
  it. The worker prompt states that the PR comes from the task's branch.
- Source: owner task fanin-372 (follow-up to fanin-301 and fanin-331). Test: `internal/sched/shape_pr_test.go`. Mark: NEW.

**GH-71**
- Given: a RED from CI whose failed run log fanind can read, with a lint or static-analysis job (job or step name
  with lint, vet, static, check or analy) or a log without job columns.
- Then: the fix nudge carries the findings of that job (`file:line: message (rule)`), one per rule and message, at most
  `fix_lint_lines` (default 60, integer >= 1) in log order, the rest as `… and N more findings`, and the line
  `Fix each finding the way its message says; do not disable a rule to make the check pass.` A log that cannot be read
  leaves the nudge as GH-21 has it, with no findings block.
- Source: owner addition 2026-12-06 (projects write lint messages that state the fix). Test:
  `internal/digest/digest_test.go`, `internal/prompt/handover_test.go`, `internal/sched/shape_pr_test.go`,
  `internal/config/fix_lane_test.go`. Mark: CHANGES (GH-21).

**GH-72**
- Given: a task paused on a ci hold as in GH-49 (its suspect waits are all `check:<name>` keys and the project has
  an active ci hold with a fix task).
- Then: fanind asks the owner no stuck question about it: the hold names its own lift (GH-50). A task paused on a
  test, or on a base check once no ci hold stands, is asked as before.
- Source: owner task fanin-714 (2026-12-12). Test: `internal/owner/hold_park_test.go`. Mark: NEW.

**GH-82**
- Given: a fix-lane task paused on a ci hold as in GH-49 (all its suspect waits are `check:<name>` keys), and the hold's
  fix task is another task that is queued, running or gating.
- Then: fanind raises no parked (stuck fix lane) question about it; the fix merge or a green base lifts it. When the
  hold's fix task is not live (failed, canceled, paused, done) or the hold is gone, the question is asked as before.
- Source: owner task fanin-1012 (fanin-1009 asked "unpark it" while fix fanin-1010 ran). Test:
  `internal/sched/pileup_test.go`. Mark: NEW.

**GH-73**
- Given: tasks parked on a ci hold as in GH-49, and `fanin hold fix <id> <task>` names another fix task.
- Then: the waits of those tasks follow the hold to the new fix task, and each parked message is written again
  naming it (`until fix <task> merges`), so the merge of the new fix task lifts them (GH-50).
- Source: owner task fanin-714 (2026-12-12). Test: `internal/store/hold_park_test.go`. Mark: NEW.

**GH-74**
- Given: a red check on a head (the base branch's, for a ci fix task) whose workflow run has not concluded (empty
  conclusion), or whose failed run lies far down the run list.
- Then: the forge answers `ErrRunPending`, not `ErrNotFound`. The base watch opens no hold and queues no task, logs
  `the failed run has not concluded` and reads again on its next tick (the scheduler's clock); once the run
  concluded the fix task carries the failing test lines. The `The CI log is unreadable (...)` text stays only for a
  red with no failed run at all or an unreadable answer.
- Source: owner task fanin-843 (fanin-842 queued without the log of run 48552072955). Test:
  `internal/sched/base_watch_test.go`, `internal/forge/github/workflows_test.go`. Mark: NEW.

**GH-75**
- Given: a red-gate nudge (fix, review, conflict, hygiene) whose worker terminal no longer exists (hc `not_found`,
  `ErrTerminalGone`), against a live terminal that merely does not answer (`ErrUnreachable`).
- Then: a gone terminal hands the task over at once to a fresh run on the same branch and PR (rollover `lost`), and
  the undelivered nudge text is the first instruction in its handover; no owner question is asked. At most one fresh
  run starts per nudge; when none can start (`max_runs_per_task`) or the hand-over fails, the task goes to the owner
  as before. A terminal that does not answer fails the run and follows AW-50.
- Source: owner task fanin-921. Test: `internal/sched/gone_gate_test.go`. Mark: NEW.

**GH-76**
- Given: a red check whose job has completed and failed while other jobs of the same workflow run are still going
  (`gh run view --log` refuses until the whole run is done).
- Then: the forge reads that job's own log (`repos/<repo>/actions/jobs/<id>/logs`) at once, keeps the lines of its
  failed step (the whole job log when no step is marked failed), redacted and cut to `forge.FailLogMax`, in the
  `job<TAB>step<TAB>line` form of `--log-failed`. The digest strips ANSI codes and keeps, beside the tail, up to
  `digest.MaxErrors` distinct error lines of each step: coverage thresholds (`ERROR: Coverage ... does not meet`),
  compiler errors (`error TS…`, `file:line:col: …`, `error[E…]`) and lint errors; the fix round and the diagnosis
  run get that digest. A run still in progress without a completed failed job stays `ErrRunPending` (GH-74); a log
  endpoint or job list that answers an error is an error, never pending. The owner question of a repeated red
  (GH-33, GH-53) names the cause's text (`errors: …`, else the first error or last log line of each step) or, when
  no log can be read, `no CI log could be read: <reason>`; it never names a repeated cause by its check alone.
- Source: owner task fanin-919 (honeycomb PR #814, 2026-12-13). Test: `internal/forge/github/failed_jobs_test.go`,
  `internal/digest/errors_test.go`, `internal/sched/breaker_cause_text_test.go`. Mark: NEW.

**GH-114**
- Given: a red PR whose failed CI log is large or slow, so a read of it runs into `runtime.ForgeTimeout`.
- Then: no failed log, of a PR or of a base commit, is read on the scheduler loop: other tasks gate, spawn and answer
  meanwhile. The gate turn and the re-gate under the merge lock read it in their background job; a second `done_pr` on
  a red head (GH-110) and a resumed run (GH-53) whose digest a restart lost read it in the background first, and the
  queued task waits for it without a worker. The log is read once per gate verdict: every step of the red path, the fix
  nudge and the handover use that digest, and a failed read is not tried again within the verdict. The base log a
  repeated red (GH-32) or the main check of the failing tests (GH-58) needs is read once per verdict too. A log that
  cannot be read still gives the digest that says so (GH-9, GH-76). While the loop waits for the read, the state budget
  of that task stands still and the task has a driver (WD-28, WD-30). A triage or a main check that ends after a newer
  verdict took over the log judges nothing: the gate is read again. The loop guard (WD-26) fails a test that reads a
  failed log on the loop.
- Source: owner task fanin-1607 (honeycomb-689, 2026-12-23: 246 s in one step). Test: `internal/sched/ci_log_test.go`,
  `internal/sched/loopguard_test.go`. Mark: NEW.

**GH-115**
- Given: a red PR whose failed-log read (GH-114) outlasts the gate lease, so every new gate turn starts another read.
- Then: the reads hold the task's state budget for one gate lease at most, counted from the first hold since the task's
  newest progress and not from each turn. After that the budget counts on, although a read is in flight, and ends in
  one `budget_exceeded` (WD-28).
- Source: guard check of PR #1006 (fanin-1607). Test: `internal/sched/ci_log_test.go`. Mark: NEW.

**GH-117**
- Given: a review nudged on a PR head (GH-10) whose re-reads are spent, and the run's worktree has no uncommitted files and
  commits past that head: the worker committed its fixes and stopped while its verify still ran.
- Then: the task does not pause. The run goes back to work with one `nudge-no-push` that names the PR, the head and the
  commits and says to finish the verify the project asks for, then push; fanind pushes nothing. It counts no review nudge
  and no fix round and goes out at most once per run and head: the next pause on that head pauses as before. Nothing past
  the head, uncommitted files, no open worktree or a conflict re-read pause as before; an unreadable worktree logs a
  warning and pauses as before; unreadable nudge events are an error, never a pause or a nudge.
- Source: owner task fanin-1753 (fanin-1750, PR #1014, 2026-12-26: the task paused on "review nudged on this head" while
  three commits waited for the worker's verify). Test: `internal/sched/review_nudge_unpushed_test.go`. Mark: NEW.

**GH-116**
- Given: a read of a failed CI log off the loop (GH-114) that panics, in the reader or in the parse of the log.
- Then: it counts as a log that cannot be read (GH-9, GH-76): the read ends, the digest says so and names the panic, the
  panic is logged once as an error with its stack, and the read is not tried again within the verdict. A queued task
  that resumes its own CI failure starts with that digest in its prompt; a second `done_pr` on the red head asks the
  owner with it; a gate turn and a re-gate under the merge lock keep their red and nudge with it, never green and never
  a merge. A panicking read of a base log gives the ci hold's fix task that digest, and one in the main check of the
  failing tests (GH-58) leaves their result on main unknown. Before, a queued task whose read panicked every time
  started the read again on each pass, with no event and no question.
- Source: owner task fanin-1748 (guard check of PR #1006, fanin-1607). Test: `internal/sched/ci_log_test.go`.
  Mark: CHANGES (new).

**GH-77**
- Given: a PR task whose CI stays red on the same head after a fix round (GH-32).
- Then: the owner question names the red step and its first error line (`red step: <job / step>: <line>`). A
  deterministic red in the PR's own code (every failed step names failing tests in test files, or lint or
  static-analysis findings in files, inside the task's `allowed_paths`; no scope owns every file) recommends
  `resume`, and the resumed run carries the failing lines (GH-53). Any other repeated red (a timeout, infra, an
  unreadable log, a file outside the scope) recommends `retry gate`; `cancel` is never the recommendation of a
  repeated red on a task with a PR.
- Source: owner task fanin-876 (honeycomb PR #792, 2026-12-13). Test: `internal/sched/repeat_red_ask_test.go`,
  `internal/sched/red_failures_test.go`. Mark: CHANGES (GH-53).

**GH-78**
- Given: a gate read that fails with a transient forge error (`forge.ErrNetwork`, e.g. a `gh api` killed by a
  signal) while fanind drains or stops (a deploy restart), before its context is cancelled.
- Then: the failure says nothing about the forge: it asks the owner nothing and leaves the task gating, so the gate
  reads again after the restart (as GH-55 for a cancelled context). Outside a drain a transient error still asks a
  retryable question; a permanent error always asks.
- Source: owner task fanin-965 (honeycomb-397, PR #825, 2026-12-14: a deploy restart killed a gate read twice and
  the task went `needs_owner`). Test: `internal/sched/ask_retryable_test.go`. Mark: CHANGES (GH-55).

**GH-79**
- Given: a task reports `done_pr` (a fix task for a red base branch included), or its head moves, or its PR is merged outside fanind.
- Then: the task's PR number is stored in the same transaction as the move to gating, so `pr_url` of the task read is set as soon as the PR exists.
- Source: owner addition 2026-12-08. Test: `internal/sched/gate_pr_test.go`. Mark: CHANGES.

**GH-80**
- Given: a task is gating and has no stored PR.
- Then: the gate starts no read; it logs the violation and records one `gate_refused` event, never a verdict for an unknown PR.
- Source: owner addition 2026-12-08. Test: `internal/sched/gate_pr_test.go`. Mark: CHANGES.

**GH-81**
- Given: a store holds gating or post-merge tasks without a PR whose `gate_started` events name one.
- Then: the migration stores the PR of the newest such event on the task; a task that has a PR keeps it.
- Source: owner addition 2026-12-08. Test: `internal/store/gate_pr_migration_test.go`. Mark: CHANGES.

**GH-83**
- Given: a PR task got a red CI verdict (`reason` `ci_red`, failed checks in `red`) on head H, and a later gate read of
  H is green: a rerun of the failed job, by fanind, the owner or the forge, passed.
- Then: the gate stays red on H. The read records a red `gate_verdict` on H with the earlier failed checks and red
  cause and the summary ending in "red earlier on this head; a later green attempt of the same head never counts,
  only a new head can turn the gate green"; nothing merges, the red path goes on (fix nudge, breaker, triage). The
  re-gate under the merge lock reads it the same way. Only a new head turns the gate green. A review, conflict,
  behind, pending or verify red on H does not stick.
- Source: fanin-1015 (fanin-818 #700 merged on a same-head rerun after two reds). Test:
  `internal/sched/sticky_red_test.go`. Mark: NEW.

**GH-84**
- Given: a task is gating.
- Then: its snapshot task carries `gate` with `phase`, `word`, `sentence`, `waits_on`, `since`, `head`, the four
  conditions (`base`, `ci`, `review`, `turn`) and `eta` only with history; a task in any other state has none. The
  daemon computes it from the stored gate reading (`gate.NewReading`, pending answers included) and the snapshot's
  facts; the task state stays `gating` and no client derives a phase. A ready `fanin/review` that no review run of the
  head posted is `adopted`.
- Source: owner task fanin-993 (gate visibility series, approved 2026-12-14: the gate stall on #606 and the undriven
  fanin-567). Test: `internal/gate/phase_test.go`, `internal/api/gate_view_test.go`. Mark: NEW.

**GH-85**
- Given: a gating task for which several phases hold at once.
- Then: the phase is the first by the fixed precedence undriven > waits for your go > gate unreadable > being fixed >
  catching up with main > CI runs > review runs > held > waiting for merge turn > merging; CI and a review that run at
  once are "CI runs". A table test covers each row and each pair of neighbouring rows in both orders.
- Source: owner task fanin-993. Test: `internal/gate/phase_test.go`, `internal/api/gate_view_test.go`. Mark: NEW.

**GH-86**
- Given: the gate reads a gating task's PR again and again.
- Then: a read whose reading equals the stored one writes nothing; a changed reading rewrites `task_gate`; only a
  changed phase moves `since` and appends one `gate_phase` event. Repeated identical reads append no event, asserted
  next to the count of the forge reads that happened.
- Source: owner task fanin-993. Test: `internal/sched/gate_phase_test.go`. Mark: NEW.

**GH-87**
- Given: fanind restarts while a task is gating.
- Then: the stored gate record (phase, `since`, reading) is read back unchanged, and the first identical read after
  the start appends no `gate_phase` event.
- Source: owner task fanin-993. Test: `internal/store/gate_record_test.go`, `internal/sched/gate_phase_test.go`.
  Mark: NEW.

**GH-88**
- Given: a gate read fails (an unreadable forge answer, retried or final), or no gate reading is stored yet.
- Then: the phase is `unreadable` with every condition `unknown` and the cause in the sentence, never a green-looking
  phase; the next good read records its own phase again.
- Source: owner task fanin-993. Test: `internal/gate/phase_test.go`, `internal/sched/gate_phase_test.go`. Mark: NEW.

**GH-89**
- Given: the newest `fanin/review` status of the head has a state the gate does not know.
- Then: the review condition is `unknown`, never `ready`, and the phase stays `unreadable`.
- Source: owner task fanin-993. Test: `internal/gate/phase_test.go`. Mark: NEW.

**GH-90**
- Given: a gating task whose phase is "CI runs".
- Then: with at least three green heads of the project's stored CI history the sentence says how long CI is usually
  green after and about how much is left, and `eta` is set; without that history, or without a start time, there is
  no `eta` and no `usual_minutes`. An unreadable history fails the snapshot.
- Source: owner task fanin-993. Test: `internal/gate/phase_test.go`, `internal/store/gate_record_test.go`,
  `internal/api/gate_view_test.go`. Mark: NEW.

**GH-91**
- Given: a PR task got a CI red on head H, a fix round followed that only edited the PR description (no new commit),
  and the next gate read of H still shows the old red run, finished before the earlier verdict. Without an edit the
  report is answered instead (GH-109).
- Then: the gate waits (`PENDING`, re-run of the red check pending) for up to `gate.github.required_wait`, reading
  every 30 s, and asks nobody. A newer pending run keeps the wait; a newer green run makes the gate green (GH-83
  does not turn it red); a newer run that is red again is RED at once, a repeated red as in GH-32; with no newer run
  by the deadline the old red stands and the nudge or owner question is as before. A red on another head, or a
  failed check without a finish time, is not awaited.
- Source: owner task fanin-1038 (honeycomb-464 PR #888, 2026-12-16). Test: `internal/gate/rerun_test.go`,
  `internal/sched/rerun_wait_test.go`. Mark: NEW.

**GH-92**
- Given: a `stop` hold `broken gate #N: …` set by a gate that could not reach a verdict (GH-20), and a later gate of
  PR #N that is green (review included).
- Then: fanind lifts that hold itself with a `hold_lifted` event naming why, and the merge goes on. A `stop` hold
  with another reason (owner, hook, other cause) stays, and so does a broken gate hold of another PR; a green gate
  of PR B never lifts PR A's hold.
- Source: owner task fanin-1051 (honeycomb-505 #909, 2026-12-17: the gate went green on the same head, the merge
  stayed held until lifted by hand). Test: `internal/sched/broken_gate_lift_test.go`. Mark: NEW.

**GH-93**
- Given: a PR task got a CI red on head H whose failed checks all read only the PR title or body (`description`,
  `spec trailers`, `conventional title`, `title`), and the worker edited the body so a later read of H is green.
- Then: the gate is green on H and the PR merges (GH-83 does not turn it red). A red that also names a code, test or
  other CI check keeps GH-83: a green read of the same head stays red.
- Source: owner task fanin-1066 (honeycomb-527 #933, 2026-12-18). Test: `internal/sched/sticky_red_test.go`. Mark: NEW.

**GH-94**
- Given: a gate read (the PR statuses, `gh pr view`, or the changed files of `verify_run.required_for`, `gh api`)
  fails with `forge.ErrRateLimited`, which carries the reset.
- Then: the task stays `gating` and no owner question opens. The gate arms one `gate_retry` timer at the reset plus
  `gate.RateLimitMargin` (5 s) on the injected clock, and the gate reading shows `forge: rate limited until HH:MM UTC`
  in the task view and the queue. The wait uses up no wait and no read error; a good read clears the count. A limit
  whose reset is guessed and that persists past `gate.rate_limit_resets` (default 3) resets in a row ends the gate
  with `gate unreachable: still
  rate limited after <n> consecutive resets; gate.rate_limit_resets is <n>` and asks the owner once. A wait for a reset
  the forge named (GH-103) neither checks nor raises that count: four in a row do not end the gate. Such limits are
  bounded by time instead: one read `gate.KnownRateLimitMax` (6 h) or more after the first, with no good read between,
  ends the gate with `gate unreachable` and asks the owner once. A good read clears that time, a restart keeps it.
- Source: owner task fanin-1069 (17 tasks in `needs_owner` at once after one rate limit, 2026-12-19). Test:
  `internal/gate/rate_limit_test.go`, `internal/sched/rate_hold_test.go`. Mark: NEW.

**GH-95**
- Given: a gate step or head read of one task hit a forge rate limit.
- Then: the scheduler holds every gate forge call of all tasks on that forge account (the project's `forge` name; tasks on another account read on) until the reset plus the margin: a task that would
  read the forge arms its retry timer at the end of the hold instead and makes no call. One `forge_hold_started`
  event opens the hold (a later limit extends it without a new event); the first gate call after it ends appends one
  `forge_hold_lifted` event.
- Source: owner task fanin-1069. Test: `internal/sched/rate_hold_test.go`. Mark: NEW.

**GH-96**
- Given: `gh` answers a GitHub call with a secondary limit (`secondary rate limit`, or `HTTP 429` or `retry-after`
  without the primary wording and without `x-ratelimit-remaining: 0`).
- Then: the client retries the call itself after `retry-after`, else after `forge.SecondaryBaseWait` doubled per try
  plus jitter of up to a fifth, capped at `forge.SecondaryMaxWait`, all on the injected clock. Meanwhile every other
  call of the account waits out the same pause and starts no `gh`. A retry that succeeds leaves no account backoff
  and no owner question.
- Source: owner task fanin-1072 (every gating task `needs_owner` three times on 2026-12-19 while core points were
  left). Test: `internal/forge/github/secondary_test.go`. Mark: NEW.

**GH-97**
- Given: the secondary limit persists through `forge_calls.secondary_retries` retries (default 3), or advises a wait
  above `forge.SecondaryMaxWait`.
- Then: the call fails with `*forge.RateLimitedError` (wraps `forge.ErrRateLimited`, never `forge.ErrAuth`) and the
  account backoff holds until the last advised wait; the scheduler and the gate then wait as for a primary limit
  (GH-35, GH-94, GH-95).
- Source: owner task fanin-1072. Test: `internal/forge/github/secondary_test.go`. Mark: NEW.

**GH-98**
- Given: fanind runs several gating tasks on one or more GitHub accounts.
- Then: one process-wide `forge.Limiter` holds every `gh` call of its GitHub clients to `forge_calls.max_concurrent`
  at once (default 4), with starts at least `forge_calls.min_spacing` apart (default 250 ms), on the injected clock;
  a cancelled context ends the wait. The keys are restart-only.
- Source: owner task fanin-1072. Test: `internal/forge/github/secondary_test.go`,
  `internal/config/forgecalls_test.go`. Mark: NEW.

**GH-99**
- Given: gate steps read the same PR again while its head stays the same.
- Then: the files, added files, commits and diff of the PR are read once per head the client last saw (from a PR
  view or the open PR list) and again once that head moves; without a seen head, or after a failed read, they are
  read again. A PR view is reused for `forge_calls.pr_view_ttl` (default 10 s); a write of the client drops it, and
  a caller's change to a returned view never reaches the cache.
- Source: owner task fanin-1072. Test: `internal/forge/github/secondary_test.go`. Mark: NEW.

**GH-100**
- Given: a worker reports `done_pr` while its worktree holds commits no `origin` ref has.
- Then: fanind pushes them (never forced, no WIP commit) before it reads the PR head, and the gate starts on the pushed
  head. A forge that still shows the head from before the push is read again, never gated; a newer head than the pushed
  one is gated, also after a nudge before the gate. A push refused
  because origin has another head (non-fast-forward) asks origin for the branch head: at the worktree's `HEAD` the
  worker pushed itself and that head is gated without a question. At another head, or unread, the push is tried again on
  the `head_retry` timer (doubling from 60 s, at most `gate.MaxReadErrors` tries, counted with the head reads); origin's
  older head is not gated meanwhile, also when the forge still shows it after the worker's push landed. A
  retry that finds nothing left to push gates the head origin has then, also one newer than the worktree's `HEAD` at the
  refusal. The last refused
  try asks the owner once with the git error. An unreadable scan or any other git error starts no gate and asks at once.
  A task canceled or moved on while git ran or between the tries starts and asks nothing.
- Source: owner task fanin-1144. Test: `internal/sched/report_push_test.go`. Mark: NEW.

**GH-101**
- Given: the red-cause breaker (GH-33) would ask the owner, and every failing test the failed CI log names is covered by an
  open fix-lane task of the project other than this one. A task covers a test when its recorded fix cause lists the
  top-level test name, or its title or text holds that name as a whole word (`TestX` is not in `TestXtra`).
- Then: the task is queued again behind those fix tasks as in BR-15 (`fix wait: <tests> is red outside the diff; waits
  for fix task <ids> to merge, ...`); no question and no `breaker_opened`. The limits of BR-15 (once per fix task, never
  again for the same tests after such a fix merged) and BR-16 (no wait cycle) hold.
- One uncovered test, a failed job without a readable test name, an unreadable log, or as many tests as the digest keeps
  at most (`digest.MaxTests`, so the list may be cut) asks the owner as GH-33 says. So does a failed check of the gate
  that is no job of the log (a second workflow run, a commit status), a check name that failed in two workflows, and a
  log cut to `forge.FailLogMax`, which starts with `digest.CutMark`.
- Source: owner task fanin-1235. Test: `internal/sched/fix_wait_test.go`, `internal/digest/digest_test.go`,
  `internal/forge/github/workflows_test.go`. Mark: CHANGES (new).

**GH-102**
- Given: a GitHub head whose rollup holds the cancelled check of a matrix job that was never expanded (its name keeps
  the literal `${{`), such as the first of two CI runs that concurrency cancelled, beside another run of the same
  workflow with a higher run id.
- Then: the forge read drops that check, so the gate, the review evidence and the deploy route do not see it. The run
  id comes from the check run's details url (`.../actions/runs/<run id>/job/<job id>`); without it the id is zero. A
  literal name that failed, one of the newest run, one without a run id and a cancelled check with an ordinary name
  are judged as before.
- Source: owner task fanin-1301. Test: `internal/forge/latest_test.go`, `internal/forge/github/read_test.go`,
  `internal/forge/github/branch_test.go`. Mark: NEW.

**GH-103**
- Given: a `gh` call hits the primary hourly quota, and gh's answer names no reset.
- Then: the client runs `gh api rate_limit` once and the rate limit carries the latest reset after now of the used-up
  `core` and `graphql` resources, marked known, up to `forge.PrimaryResetMaxWait` (1 h 5 s) ahead. A reset in gh's
  answer is known as well and needs no read. Calls the backoff holds back carry the same mark. A failed or unreadable
  read, no used-up resource or a reset not after now logs one warning and waits the default, not known. `retry-after`
  and secondary limits stay guessed and cut to `forge.RateLimitMaxWait`.
- Source: owner task fanin-1308. Test: `internal/forge/github/ratelimit_test.go`, `internal/forge/ratelimit_test.go`.
  Mark: NEW.

**GH-104**
- Given: a head trigger started the way to the gate (hygiene, scope, a scope widening) and the gate has not started.
- Then: after a widening the gate starts on that head once, also when the run has no `done_pr` of its own. While a step is
  in flight, or a `head_retry` timer is armed, no second turn starts on the head. A turn that ended without a gate start is
  started again by the next reconcile pass, without the owner. Only a head whose worker was sent back for a broken PR rule
  (PH-10) waits for that worker. A forge outage on the way (PH-14) keeps its count over the retries, also while the run
  works on, so the owner is asked once at `gate.network_outage` (PH-15). A scope question fanind raised on the way and the owner answered `Leave as is` gates the
  head with `fanin/scope` red (SC-6) and is not asked again.
- A newer head seen while a step of an older one is in flight: the older head's gate never starts. Once its last step
  ended fanind reads the PR again and the newer head goes the whole way (hygiene, scope, gate), so files outside the
  scope still ask the owner and never merge. The head fanind's own base merge pushes in a step is no newer head.
- Source: owner task fanin-1646. Test: `internal/sched/head_carry_test.go`, `internal/sched/head_newer_test.go`. Mark: NEW.

**GH-105**
- Given: a run pushed a head and was then handed over (e.g. a cold gate red, AW-64), so the fresh run starts on a
  branch whose head nobody gated yet. The head trigger (GH-39, GH-40) sees that head while the fresh run works.
- Then: fanind reads the head origin has for the branch before the worker of a follow-up run starts and keeps it as `head`
  on the `run_state` event that sets the run working, so it survives a restart. A head equal to it is not the fresh
  run's push: the gate turn starts on it (hygiene and scope first, a widening included), the task goes to `gating`, and the
  run stays `working` with its timers and gets one `nudge-head-moved` naming the PR and the head. A merge of the base
  that fanind's hygiene pushes on the way counts as the same head.
- A red verdict on it nudges the run at work (working or stalled), never replacing it as a cold session; a green one merges as usual and ends
  the run `succeeded`. Any other head on a running task is the run's own push and reports it as in GH-39.
- A head the fresh run pushes while the task gates on the carried one, before or after its `done_pr`, gets its own hygiene
  and scope check: the task goes back to `running` (`PR head moved`) and the head takes the way of GH-39. A gate read or
  the re-read under the merge lock that meets such a head first gives no verdict and merges nothing. So files outside the
  scope ask the owner. A base merge fanind made itself keeps the task `gating` and is gated there, after the same hygiene
  and scope check (MG-56); one that cannot be proven goes the way of a push, and the run stays `working`.
- When origin cannot be read at the start, fanind logs a warning and every new head counts as the run's own push.
- Source: owner task fanin-1646 (live on 2026-12-24: run 2 was moved to `reported` by a head run 1 had pushed). Test:
  `internal/sched/head_carry_test.go`, `internal/sched/head_gating_test.go`. Mark: NEW.

**GH-106**
- Given: a scheduler step fails on a forge rate limit, also inside the gate target (verify statuses, required checks).
- Then: no owner question. The timer is `gate_retry` for a `gating` task, `head_retry` for a `running` task whose run
  reported `done_pr` or `blocked`, none for a run that has not reported. A `blocked` report is weighed after the reset,
  never twice. A scope the owner left as is gates the PR with `fanin/scope` red after the reset, with no new scope
  question and no widening. A widened scope is posted again before the gate reads. A store error while picking the timer is
  returned, not asked. The gate's spent resets still ask once (GH-94).
- Source: owner task fanin-1275. Test: `internal/sched/forge_defer_test.go`, `internal/sched/rate_limit_test.go`.
  Mark: NEW.

**GH-107**
- Given: the re-gate of a merge, or the PR read of a merge resumed after a restart, hits a rate limit.
- Then: no owner question. The merge is over: the stored phase is no longer `merging`, and after the reset the normal gate
  turn decides anew, after a restart during the wait too. Nothing merges without a new gate verdict of the current head, so
  a release branch, `oc_merge: manual`, `merge.policy: go`, a withdrawn go, a red gate, a hold or a new head applies. A go
  given for a head still merges on a green for that head. A cut-off merge whose PR is already merged ends through the merge
  path and runs the post-merge hook once, also after a second restart before the reset, for an analysis task too.
- Source: owner task fanin-1275. Test: `internal/sched/forge_defer_test.go`, `internal/sched/forge_defer_go_test.go`, `internal/sched/merge_queue_test.go`.
  Mark: NEW.

**GH-108**
- Given: the head lacks only fanin's review and the forge account is under a rate hold (GH-95).
- Then: no review starts (no lease) and one `gate_retry` is due at the end of the hold; after it exactly one review
  starts. A hold of another account stops nothing. A review that fails on a rate limit, or for any reason while the
  hold is active, counts no attempt, asks no question and sets no project hold, and runs again after the hold;
  failures after the hold ended count up to `ReviewAttempts` as before. A store error from the hold is returned. The
  `gate_retry` of a queued task whose fresh review waits for the hold (OC-64) stays armed until then, also when the
  dispatch ran before the events of the owner's resume were read, and through each reconcile pass.
- Source: owner task fanin-1310. Test: `internal/sched/review_hold_test.go`. Mark: NEW.

**GH-109**
- Given: a run that was started or sent back for a fix reports `done_pr`, or stops with its stored `done_pr` (AW-57), and
  the PR head is still the gated one, with a check of its red CI verdict still finished and red, or with fanind's newest
  review of it not ready.
- Then: the run does not end and no gate turn, base merge or scope check starts. The run and its task go back to work with
  one `nudge-no-push` that names the PR and head, the failed checks with the digest of the CI log, the open findings, and
  that a push is missing. It counts no fix round and no review nudge. Its `worker_nudged` event carries the `head`. A stop
  before that answer is sent is no second report. A restart
  between the red and the report changes nothing. An unreadable store is an error, never a verdict.
- Source: owner task fanin-1659 (2026-12-24: a worker reported `done_pr` without a push, the same head was gated again and
  the task waited as being fixed with nobody on it). Test: `internal/sched/unmoved_head_test.go`. Mark: NEW.

**GH-110**
- Given: the same run reports `done_pr` on the same head a second time after GH-109's answer, with a red still open.
- Then: no gate turn and no second answer. The task goes to `needs_owner` with one stuck question that names the PR and head,
  the failed checks or the open findings, and the worker's last output (120 characters). A CI red adds the failing step,
  tests and a failed diagnosis run, and picks its recommended answer as in GH-53 and GH-77; a review recommends `resume`.
  `retry gate` gates the same head once more. A new run or a new head starts the count over.
- Source: owner task fanin-1659. Test: `internal/sched/unmoved_head_test.go`. Mark: NEW.

**GH-111**
- Given: a `done_pr` where the gate can find something new.
- Then: it goes to the gate as before, without an answer. These are: a head that moved; a red check that runs again or went
  green on the same head; a PR title or body edited since the red verdict (its `description` fingerprint) or since the
  review (OC-30); a review newer than the last message to the worker; a fresh review asked for; a failed fact that passes
  now (OC-63); blockers the owner accepted (OC-50) or the worker disputes (OC-32); a red only on `fanin/scope`, which a
  widening turns green; a red a ci hold names (GH-49); a fresh run's repeat of a red the base has too, or whose base cannot
  be read (GH-32); the owner's `retry gate`; a red verdict stored without a fingerprint.
- Source: owner task fanin-1659. Test: `internal/sched/unmoved_head_test.go`, `internal/sched/repeat_red_test.go`.
  Mark: NEW.

**GH-112**
- Given: a review, a verify or the catch-up before them fails on a forge network failure that is no rate limit.
- Then: no attempt counts, nobody is asked or nudged and no hold is set. The task stays `gating` behind a `gate_retry`
  of 60 s, 120 s, 240 s, capped at `gate.NetworkBackoffMax`, and the gate goes on once the forge answers. Real failures
  after an outage count up to `ReviewAttempts` or `VerifyAttempts` as before. The comments of a finished headless review
  are read again after 10, 30 and 60 s before a new review is paid for; a permanent error is not read again. A verify that
  fails on a rate limit waits for the reset and counts nothing. An outage ends once its failures are no longer in a row:
  after a run without error or one that failed for another cause, after a successful catch-up with no review or verify
  behind it, on a green gate read, and on a new head; a later network failure waits 60 s again.
- Source: owner task fanin-1296. Test: `internal/sched/forge_outage_test.go`, `internal/review/comments_test.go`.
  Mark: NEW.

**GH-113**
- Given: the outage of GH-112 lasts longer than `gate.network_outage`.
- Then: one owner question whose detail starts `forge unreachable since <HH:MM UTC>: ` and names the error; no broken
  gate hold.
- Source: owner task fanin-1296. Test: `internal/sched/forge_outage_test.go`. Mark: NEW.

**GH-114**
- Given: a check run (a workflow job or an app) on the PR head whose name starts with `fanin/`, such as `fanin/review`,
  in any state.
- Then: it is no status of fanind: it neither replaces nor hides the status of that name, and the gate is a CI RED that
  names it as a check run to rename. A check run on a base-merge parent carries no review.
- Source: owner task fanin-1783 (finding A4). Test: `internal/gate/own_status_test.go`, `internal/forge/latest_kind_test.go`,
  `internal/sched/review_unmarked_test.go`, `internal/review/basemerge_test.go`. Mark: CHANGES (new).

**GH-118**
- Given: a GitHub project that lists the costly checks in `gate.full_checks`, and a PR head whose other checks are
  green with a ready review.
- Then: the head is quick green. While a listed check is skipped, neutral, absent or pending, the verdict is PENDING
  `full checks not green` with `Result.QuickGreen` true, `Result.AllGreen` false and the open names in
  `Result.FullMissing`. It is never a green verdict, also after the advisory wait. Once every listed check has the state
  success on that head, the verdict is GREEN with both fields true. A listed check that failed or was cancelled is RED
  like any other, and a check that cannot be read is an error. A name that several workflows post needs each of them.
- A head whose other checks are not green, whose review is not ready or that is RED is never quick green. The wait
  limits end a quick green head RED `timeout`, never `unposted` or `never_started`.
- Without the setting every verdict stays as it was and the new fields are empty. A project on Gitea with the setting is
  a config error, and so is a listed name that starts with `fanin/`.
- Source: owner task fanin-1859. Test: `internal/gate/full_test.go`, `internal/forge/github/read_test.go`,
  `internal/config/full_checks_test.go`, `cmd/fanind/required_test.go`. Mark: NEW.

**GH-119**
- Given: the project of GH-118 and a status `fanin/full` on the head, or a base branch that requires it.
- Then: the gate leaves it out: its success proves no listed check, its failure or absence holds nothing, it is no CI
  check, and it is never named as a required check that has not started. Without `gate.full_checks` the gate reads it
  like any other check.
- Source: owner task fanin-1859. Test: `internal/gate/full_test.go`. Mark: NEW.

**GH-120**
- Given: a gating task whose head is quick green and lacks a full check.
- Then: its phase is `ci_runs`, never `merging`, and the sentence names the missing checks: `Quick green on abc123d; e2e
  must still pass before it merges.` A hold or a queued merge turn comes first, and its sentence says `Quick green`
  instead of `Green`. The listed checks count neither as green nor as open while the other checks or the review are
  still to come, so the phase is the one of those.
- Source: owner task fanin-1859. Test: `internal/gate/full_phase_test.go`. Mark: NEW.

**GH-121**
- Given: `gate.github.cancel_rejected_ci` (default on), a PR head whose review is not ready with an open blocker that
  needs a commit, CI runs of that head still queued or running, and the nudge with that review delivered.
- Then: `ci_cancelled` is stored with the head, the run ids and their attempts, then exactly the unfinished
  `pull_request` runs of that head are cancelled, also one whose failed check is already in the nudge. A run that has
  ended is no error; any other failed cancel is logged with the run id, an unreadable run list or blocker ledger is
  logged and cancels nothing, and the worker goes on. A cancel that cannot be recorded is not sent. After the calls
  `ci_cancel_accepted` names the runs whose cancel the forge accepted.
- Source: owner task fanin-1407 (772 runner minutes in 12 hours ran on heads already sent back). Test:
  `internal/sched/ci_cancel_test.go`, `internal/sched/ci_cancel_faults_test.go`, `cmd/fanind/ci_cancel_test.go`,
  `internal/forge/github/workflows_test.go`. Mark: NEW.

**GH-122**
- Given: a gating PR with CI runs going, and one of: only `description` or `follow_up` blockers are open, the owner
  accepted the review, the arbiter rules, the PR moved to another head, the head was stopped before (also when another
  head was stopped since, or by a stop still under way), the task left its worker before the cancel, the setting is off,
  or the forge cannot cancel runs (Gitea).
- Then: nothing is cancelled and no `ci_cancelled` is stored; the nudge goes out as before. A run of another event than
  `pull_request` or on the base branch is never cancelled.
- Source: owner task fanin-1407. Test: `internal/sched/ci_cancel_test.go`, `internal/sched/ci_cancel_heads_test.go`,
  `internal/sched/ci_cancel_faults_test.go`, `cmd/fanind/ci_cancel_test.go`. Mark: NEW.

**GH-123**
- Given: a head whose runs fanind cancelled (GH-121), and a fresh review that finds the unchanged head ready.
- Then: the gate is PENDING, never red for a check the cancel ended and never green on skipped jobs. Once every recorded
  run has ended, those that only the cancel ended (also as `failure`, by a job that failed only since others were
  cancelled) are rerun once, `ci_rerun` is stored, and the gate waits for them: green merges, a failure after the rerun
  is red. A restart between cancel and rerun still reruns once; a failed rerun is tried again at the next gate read. A
  check that failed before the cancel stays red, and a review that is not ready is red without a rerun. The evidence of
  a review shows a check the cancel ended as pending. An unreadable `ci_cancelled`, `ci_cancel_accepted` or `ci_rerun`
  is an error, never an unstopped head.
- Once `ci_rerun` has answered a stop no second rerun starts for its head, and a head nothing stopped on starts no rerun
  at all; the try the first call of the stopped head counts is the one that answers it.
- A job that failed by itself, also after the stop was recorded and in a run GitHub concluded as `cancelled`, is a real
  red: its run is not rerun, the red is recorded and sticks to the head (GH-83).
- After the rerun a check of the stopped attempt counts as pending in every state, skipped and success included, required
  or not, and is never advisory, until its start is after the end of that attempt. An unknown start counts as old.
- A check run named like a status of fanind's own (`fanin/...`) is never held, before or after the rerun: it is a CI red.
- With `gate.full_checks` the head is not quick green (GH-118) before `ci_rerun`, and a full check the cancel left counts
  as missing, not as failed.
- Source: owner task fanin-1407. Test: `internal/sched/ci_cancel_test.go`, `internal/sched/ci_cancel_faults_test.go`,
  `internal/gate/stopped_test.go`, `internal/review/stopped_ci_test.go`, `cmd/fanind/ci_cancel_test.go`,
  `internal/forge/github/workflows_test.go`. Mark: NEW.

**GH-124**
- Given: a cancelled check that fanind did not cause: no `ci_cancel_accepted` for the head (every cancel failed, or
  fanind stopped before the answer was stored), a run that event does not name because its cancel failed or it had
  already ended, a later attempt of a stopped run or an unknown one, a run cancelled again after its rerun, or a job of
  a recorded run that ended cancelled before the stop (its own `timeout-minutes`, a manual cancel), at the same time or
  without an end time.
- Then: CI red as before, with the check in the nudge; nothing is rerun, also when a body edit replaces another red of
  the head (GH-91), and also for the run of a job that failed after such a timeout.
- A cancel whose acceptance is not known (it failed, its answer could not be stored, or fanind stopped in between) never
  counts as one that did not happen: the head is not green until every run of the `ci_cancelled` was read again. A run
  still going or unreadable is PENDING; one that ended by itself releases the head; one that ended cancelled is CI red
  without a rerun, also when its checks read success or skipped. An accepted run that ended cancelled and is not rerun
  is red the same way. An accept or a rerun of another head does not count.
- The stop belongs to the head. After h1 and then h2 were stopped, a push back to h1 with a ready review is held by the
  stop of h1, also after a restart and when h1 was sent back once more: whether its check reads skipped, success,
  cancelled or pending, nothing merges before the runs of h1 were read again and rerun.
- Source: owner task fanin-1407. Test: `internal/gate/stopped_test.go`, `internal/sched/ci_cancel_test.go`,
  `internal/sched/ci_cancel_heads_test.go`, `internal/sched/ci_cancel_faults_test.go`,
  `internal/forge/github/workflows_test.go`, `cmd/fanind/ci_cancel_test.go`. Mark: NEW.
