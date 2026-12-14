## 50. Explore

Scheduled exploration runs ([spec](../spec/explore.md), [ADR-0012](../adr/0012-explore-bombadil.md)). A scenario is active with the slice that tests it; until then it is in `scripts/scenario-open.txt` (see "Coverage gaps today" in the spec).

**EX-1**
- Config: the `explore` block validates. Given an `explore` block with `tool`, `specs`, `schedule`, `time_limit`, `launch`, `cleanup` the load succeeds and defaults fill `schedule`, `time_limit` and `specs`; an unknown key, an unknown `tool`, a bad cron or duration, a missing `launch` or `cleanup`, or `explore` under `defaults` fails the load naming the key, the value and the fix.
- Source: issue #179. Test: `internal/config/explore_test.go` `TestLoadExploreEX1`, `TestLoadExploreRefusedEX1`. Mark: CHANGES (explore).

**EX-2**
- `config effective` prints `explore` with its defaults. A project that sets the block prints it with the defaults filled in; one that does not prints nothing and has no timer.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-3**
- Launch must print exactly one base URL. No line, two lines, a non-URL, a non-zero exit or no answer within `launch_timeout` makes the run `errored`; nothing is fuzzed and cleanup runs.
- Source: issue #179. Test: `internal/explore/runner_test.go` `TestRunLaunchFailsEX3`. Mark: CHANGES (explore).

**EX-4**
- A URL matching production is refused. A launch URL that matches `deny_urls` or the project's production URLs, or cannot be parsed, is refused with the URL, the pattern and the fix; nothing is fuzzed, cleanup runs. An empty deny list does not disable the check.
- Source: issue #179. Test: `internal/explore/runner_test.go` `TestRunProductionURLNeverStartsToolEX4`. Mark: CHANGES (explore).

**EX-5**
- Cleanup always runs. After a finished run, a violation, a launch error, a tool error, a timeout and a cancel `cleanup` runs once with `FANIN_EXPLORE_URL`; a cleanup failure is shown in the run row and never changes the verdict.
- Source: issue #179. Test: `internal/explore/runner_test.go` `TestRunCleanRunEX5`, `TestRunToolFailureStillCleansUpEX5`, `TestRunCancelStillCleansUpEX5`, `TestRunCleanupFailureKeepsVerdictEX5`. Mark: CHANGES (explore).

**EX-6**
- Nightly grid on the injected Clock. The timer row `explore:<project>` fires at the `schedule` grid points of the manual clock; no wall-clock read is involved.
- Source: issue #179. Test: `internal/explore/sched_test.go` `TestSchedulerNightlyGridEX6`, `TestSchedulerRunLoopEX6`. Mark: CHANGES (explore).

**EX-7**
- A missed night fires once. A daemon down across several grid points fires one run on start and re-arms at the next grid point after now.
- Source: issue #179. Test: `internal/explore/sched_test.go` `TestSchedulerMissedNightsFireOnceEX7`. Mark: CHANGES (explore).

**EX-8**
- Run now, pause and resume. `fanin explore run <project>` sets the timer to now; `pause` stops firing and keeps findings, `resume` re-arms from the grid.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-9**
- One explore run per host. A second due run on the same host waits for the host lease and runs after the first; a lease whose TTL passed is taken over; runs on different hosts do not wait.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-10**
- Fingerprint is stable and property-specific. The same bug with different digits, ids or query strings has one fingerprint; two properties never share one.
- Source: issue #179. Test: `internal/explore/runner_test.go` `TestFingerprintEX10`. Mark: CHANGES (explore).

**EX-11**
- Dedupe by fingerprint. A violation with a known fingerprint updates `last_seen`, `seen_count` and `last_run_id`, creates no row and no task; an `ignored` fingerprint stays ignored.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-12**
- Owner can ignore a finding. `fanin explore ignore <id>` sets status `ignored`; the finding creates no task and is not reported again.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-13**
- One deterministic task per confirmed finding. A `confirmed` finding creates one intake task `<project>-explore-<fingerprint8>` with property, message, repro command and redacted screenshot paths; a repeat run creates no second one.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-14**
- Confirm by replay, or stay `new`. A successful `--reproduce` on a second fresh instance sets `confirmed`; a divergence or an unreadable answer leaves `new` and says why; it is never read as a pass.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-15**
- Tool error is not a finding. Exit `1` makes the run `errored`, creates no finding and counts an adapter error; three in a row pause the project's explore timer and report once. Exit `2` is a violation.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-16**
- Redaction. Property message, URL and repro command are redacted before a task, note, UI or log; header and cookie values are never stored, only their names; traces and screenshots are never uploaded to the forge.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-17**
- A run that died with the daemon is repaired. A run row still `running` after a restart runs `cleanup` for its instance first, is marked `errored` and the night's round is repeated once.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-18**
- Retention. Traces of a run without finding are deleted at its end; those of a finding after `keep_days` from `last_seen` and oldest first above `keep_bytes`; the row stays and says its files are gone; deletion is atomic per run directory.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-19**
- No PR gate. No PR head starts an explore run and no explore result is a gate cause, a status or a merge blocker.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-20**
- Doctor rows. `explore-launch` (script exists and is executable), `explore-tool` (pinned tool answers its version) and `explore-host` (host known, checkout path is a directory) are `FAIL` when unreadable, never `OK`.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-21**
- Specs resolve at the base head. A path in `specs` missing at the base head fails the run before launch with the path and the fix.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-22**
- `time_limit` is capped. A `time_limit` above `explore.max_time_limit` fails the load; the adapter passes the value to the tool's time-limit flag and a run past it plus a grace is killed and `errored`.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-23**
- Finding events and status. Each finding change writes an `explore_finding` event; `fanin status` shows per project the last run, its result and the open findings by status.
- Source: issue #179. Test: —. Mark: CHANGES (explore).

**EX-24**
- Pilot record of replay. Every confirm attempt records tool version, options and replay result in the run row, so the replay rate behind the PR-gate re-decision is computable.
- Source: issue #179. Test: —. Mark: CHANGES (explore).
