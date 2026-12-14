## 54. Failure triage

A run that fails its fix rounds gets one short read-only triage run before fanind rolls it over or asks the owner, so a
wrong brief or a broken environment is not paid for with fresh runs ([spec](spec/sched.md#failure-triage)). Idea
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
- Given: a triage run that answers `TRIAGE flaky: <diagnosis>` on a CI red.
- Then: fanind reruns the failed workflow runs of the red head once and reads the gate again; no fix round is
  counted. A green rerun on the same head is a flake mark of the CI run statistics, so `fanin_ci_flakes_total`
  counts it (CI-1). A red on the same head after the rerun is treated as `capability` (TR-4). A flaky answer on a
  verify red, which fanind cannot rerun, or a rerun the forge refuses, is also `capability`.
- Source: fanin-866. Test: `internal/sched/triage_test.go`. Mark: NEW.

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
