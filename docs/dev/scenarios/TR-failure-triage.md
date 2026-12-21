## Failure triage

A run that fails its fix rounds gets one short read-only triage run before fanind rolls it over or asks the owner, so a
wrong brief or a broken environment is not paid for with fresh runs ([spec](../spec/sched-gate.md#failure-triage)). Idea
adopted from the triage skill of herdr-spec-kit.

**TR-1**
- Given: a PR run with a CI or verify red that would otherwise end in a failure handover: it used
  `DiagnosisAfterFixRounds` (2) fix rounds, its next fix round would spend `fix_rounds_per_run`, or the red cause
  repeats (GH-33); the scheduler has a triager and the run has not been triaged yet.
- Then: no fix nudge, no diagnosis run and no rollover yet. One headless triage run starts in the project directory
  on the picker model (`roles.picker.model`, else `picker.model`), read-only (`Read`, `Glob`, `Grep`), with
  `--max-turns` `triage.MaxTurns` and a `triage.DefaultTimeout` limit, under a `triage` lease. Its prompt carries the
  task text, the red and the failing step with its first error. A red while it runs waits for it. Its tokens are
  recorded as fix usage labelled `triage`. A run is triaged at most once.
- Source: fanin-866 (owner idea from herdr-spec-kit's triage skill). Test: `internal/sched/triage_test.go`,
  `internal/triage/triage_test.go`. Mark: NEW.

**TR-2**
- Given: a triage run whose last line is `TRIAGE brief: <diagnosis>` or `TRIAGE environment: <diagnosis>`.
- Then: no new run starts. The task moves to `needs_owner` with the detail `triage <class>: <diagnosis>; evidence:
  <failing step: first error>; recommended: <fix>, then resume`, and the stuck question recommends `resume`.
- Source: fanin-866. Test: `internal/sched/triage_test.go`. Mark: NEW.

**TR-3**
- Given: a triage run that answers `TRIAGE flaky: <diagnosis>` on a CI or verify red (a timeout, hang or crash that
  passes on main).
- Then: nothing is rerun and the task stays red; a red is never flaky and never rerun to green (GH-83). fanind queues
  one high-priority fix lane task `fix(test): red outside the diff: <suspect>` (the digest's first failing test,
  else the failed checks, else `fanin/verify`) whose text names the task, the run, the PR, the red head, the red
  cause, how many red reads that head had and the diagnosis, followed by the CI log digest with the `-test.shuffle`
  seeds of each failed step. An open task naming the suspect or a lane task fixing it is named instead of a second
  one (CH-39). The suspect is recorded for the run with that fix task. The `triaged` event's detail ends with
  `fix task <id> queued for <suspect>; the red stands on head <H> until a new head`, and the red path goes on as for
  `capability`: the worker's fix nudge carries `triage flaky: <that detail>` on every red of that head.
- Before it queues, a CI red whose digest names a test runs the suspect_test path's main check (GH-58) on that test.
  Passing on main: no fix task and no suspect row; the `triaged` event's detail ends with `no fix task queued:
  <suspect> passes on main at <sha>; the red belongs to the branch` and the worker's fix nudge carries it. Failing on
  main: the fix task queues as above and the detail names `<suspect> fails on main at <sha> as well`. An unreadable
  main result (warned) queues as above.
- Source: fanin-866, fanin-1015 (no rerun to classify), fanin-1042. Test: `internal/sched/sticky_red_test.go`,
  `internal/sched/triage_test.go`, `internal/digest/digest_test.go`. Mark: CHANGES.

**TR-4**
- Given: a triage run that answers `TRIAGE capability: <diagnosis>`.
- Then: today's path goes on (diagnosis run, breaker, fix nudge or `fix_budget` rollover); a handover of that run
  carries `Triage (capability): <diagnosis>` as an open item and its rollover reason starts with `triage capability`,
  so the model rules may raise the model as before (AW-39).
- Source: fanin-866. Test: `internal/sched/triage_test.go`. Mark: NEW.

**TR-5**
- Given: a triage run that fails, times out, or ends with no valid `TRIAGE <class>: <diagnosis>` last line.
- Then: the class is `failed` and today's path goes on unchanged; it never passes the red, never asks the owner on
  its own and never starts a run that today's path would not start (fail closed).
- Source: fanin-866. Test: `internal/sched/triage_test.go`, `internal/triage/triage_test.go`. Mark: NEW.

**TR-6**
- Given: a finished triage.
- Then: a `triaged` event of the run records the class in the `triage_class` attr (`brief`, `environment`, `flaky`,
  `capability`, `failed`) and the diagnosis in its detail; the task's status line (its state detail or rollover
  reason) names the class, and the snapshot's task carries the latest class as `triage`.
- Source: fanin-866. Test: `internal/sched/triage_test.go`, `internal/api/triage_test.go`. Mark: NEW.

**TR-7**
- Given: a red CI job whose log has nix fetch progress lines (`copying path … from https://cache.nixos.org`,
  `building '…'`, download sizes) before the failing step's own error, e.g. `check-coverage-stable: internal/sched
  covers 8908 statements …` followed by `make: *** [Makefile:104: coverage-stable] Error 1`.
- Then: the first error of the job (the red cause key and so the triage evidence) skips those progress lines; when the
  first error line is the terminator (`make: ***` or `##[error]`), it is the last non-progress line before it. A real
  fetch failure (`error: unable to download …`, an HTTP error, a non-zero fetch) stays the first error, so the triage
  can still name `environment` for it and only for it.
- Source: fanin-954 (fanin-943, PR #621, wrongly triaged `environment`). Test: `internal/digest/errors_test.go`.
  Mark: NEW.

**TR-8**
- Given: a red CI job of a Playwright run whose log holds a Fontconfig cache warning, then `1) [chromium] › tests/e2e/a.spec.ts:43:5 › …`
  with `Error: expect(locator).toBeVisible()`, while sibling jobs of the run still run (run-level `--log-failed` refuses).
- Then: the log is read per failed job; the job's first error is the `Error:` line, the spec file is a failing test
  file, and a red inside the task's own paths is triaged `capability` with the extracted failure, never `environment`.
- Source: fanin-1032 (triage of honeycomb-459). Test: `internal/sched/triage_test.go`, `internal/digest/errors_test.go`,
  `internal/forge/github/failed_jobs_test.go`. Mark: NEW.

**TR-9**
- Given: a CI red whose failed log cannot be read.
- Then: no triage run starts; the class is `failed` with the diagnosis `logs unreadable: <reason>`, never `environment`.
- Source: fanin-1032. Test: `internal/sched/triage_test.go`. Mark: NEW.

**TR-10**
- Given: a worker recorded decisions with `fanin_decide` (for example an accessible name, an `allowed_paths` widening)
  and its PR goes red into a triage.
- Then: the triage request lists those decisions and its prompt says a choice listed there is never owner-only, so the
  red is not class `brief` for it and goes to the worker as a fix nudge.
- Source: owner task fanin-1066 (honeycomb-527 #933). Test: `internal/triage/triage_test.go`,
  `internal/sched/triage_test.go`. Mark: NEW.

**TR-11**
- Given: a PR's CI red whose failed log names failing tests, a project with `source_paths`, and a PR whose changed
  files match none of them (a docs or CI-script diff), where each test passed on the base head (GH-58) or the PR
  had a green gate verdict on an earlier head.
- Then: the red is nondeterministic, not the branch's. Before any nudge, fanind queues (or names the open one for,
  CH-39) a fix lane task `fix(test): red outside the diff: <test>` that asks for the root cause and never a retry,
  longer timeout, skip or sleep, records the suspect with that fix task, appends a `suspect_test` event naming the
  evidence and the fix, and parks the PR's task paused on the test until the fix merges. The worker gets no fix
  nudge and no fix round. A diff that touches a `source_paths` file, a test that fails on main too or whose main
  result is unreadable, unreadable changed files or no `source_paths` leave today's red path (GH-58, TR-3).
- Source: owner task fanin-1045 (honeycomb PR #902: a CI-script diff, an e2e test that passed on its previous head).
  Test: `internal/sched/nondeterministic_red_test.go`. Mark: CHANGES (GH-58).
