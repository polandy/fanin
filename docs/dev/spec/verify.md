# Verify run

An opt-in, per-project check that a PR head works when it runs: a fresh agent follows the project's verify skill
against the head and leaves a verdict and evidence the gate and the owner read (SCENARIOS VF-1 to VF-20). The
`verify_run` block, the doctor rows and the runner (`internal/verify`, `Verifier`) are built; what is left is
tracked in `scripts/scenario-open.txt`. Decision: [ADR-0005](../adr/0005-verify-fresh-run.md).

Not to be confused with `verify`, the project's list of fast shell steps a worker runs with `fanin_verify`
([worker contract](worker-contract.md#verify), AW-17). `verify_run` never reads or changes that list.
How fanind cancels the `fanin_verify` of an ended run is the one section here about that list:
[The fast tier of an ended run](#the-fast-tier-of-an-ended-run).

## Config

```yaml
verify_run:
  skill: verify-web        # .claude/skills/verify-web/ on the base branch
  required_for: ["web/**"] # default ["**"]
  host: local              # default local; a remote host is a config error
  timeout: 30m             # default 30m
  model: opus              # default: the worker's model
```

| Key | Type | Default | Notes |
|---|---|---|---|
| `skill` | directory name | required | the skill dir under `.claude/skills/` the verify agent runs |
| `required_for` | list of globs, at least one | `["**"]` | a PR whose changed files match one of them needs a run; globs as `merge.auto_paths` (`scope.Validate`) |
| `host` | host name | `local` | must be `local`; anything else fails the load with the key, the value and the fix (rule `verify-host-local`, VF-3) |
| `timeout` | duration | `30m` | a run past it is killed and counts as `fail` |
| `model` | string | none | model of the verify agent |

An absent `verify_run` changes nothing: no status, no gate cause, no doctor row. The block is a project key only,
never under `defaults`; `unknown` keys inside it are an error (VF-2). `config effective` prints it with its defaults
filled in (VF-4). Go: `config.Project.VerifyRun` (`*config.VerifyRun`); the defaults come from `project.schema.json`.

## Doctor

| Check | Subject | How |
|---|---|---|
| `verify-skill` | project | `git ls-tree origin/<base> -- .claude/skills/<skill>` names the dir; an empty answer or an unreadable git is `FAIL` (VF-5) |
| `verify-host` | project | the host is `local` and the checkout `path` is a directory (VF-6); with worker hosts in the list this is the clone on the control host |

## The run

- **Fresh per head.** Each PR head gets its own agent in its own checkout of the head, started after CI is green
  (VF-7). A new head discards the old verdict; nothing carries over a push or a base merge.
- **Which PRs.** A PR needs a run when a changed file matches `required_for`. A diff that only touches docs
  (`docs/`, `*.md`) is skipped and gets `fanin/verify` success with the description `docs only`. When the diff
  cannot be read or the skill cannot map it to features, the agent runs every feature (VF-8).
  `internal/verify/featuremap` parses the skill's `features/*.md` (frontmatter `name` and `paths`, unknown keys are
  an error, VF-15) and selects by the `internal/scope` globs: docs-only skips, a skill-only diff is exempt, a code
  file no feature covers selects all (VF-16). `Unmapped` and `TouchedWithoutUpdate` serve the maintenance check
  (VF-17). The review carries the `TouchedWithoutUpdate` list as evidence for a project with `verify_run`: a feature
  whose paths changed without a feature-file change is named as a minor finding unless the change is clearly
  internal (VF-41 to VF-43, `docs/dev/spec/review.md`). `fanin doctor` row `feature-map` warns for a feature file
  whose paths match no file on `origin/<base>` (a stale map) and fails an unreadable one (VF-44).
- **Bootstrap exemption.** A PR whose changed files all lie under `.claude/skills/verify-*/` is not verified: the
  skill it changes is the one that would verify it. The status is success with the description `bootstrap` (VF-9).
- **Status.** The status context is `fanin/verify`, set by the verdict. A `pending` status at run start is not built yet (VF-10).
- **Gate.** `fanin/verify` is a required context for a PR of a project with `verify_run` whose diff matches
  `required_for` (`gate.Target.VerifyRequired`). The stage sits between CI and the review: CI first, then verify,
  then the review rule. A missing or pending status holds the gate with cause `no_verify`, a red one with cause `verify`
  (VF-10). `fanin/verify` never counts as a CI check. A project without `verify_run` gates as before (VF-31).
- **Scheduler.** A `no_verify` head that fanin has not verified starts the verify run in the background under a
  `verify` lease, outside the worker slots, one per task (VF-30). A run that fails to end is tried again after
  `gate.RetryInterval`; the third failure on one head asks the owner. Only a run that judged the head counts: an
  `ErrRunBusy` (another task's run holds `verify:<project>`) logs `VerifyBusy`, counts no attempt, sets no hold and
  waits; the end of the project's running verify re-gates the waiting tasks at once, the `gate_retry` armed before the
  run is the fallback (VF-51). A `verify` RED nudges the worker with
  `nudge-verify` (the findings and the evidence directory) and counts as a fix round (VF-11).
- **Result.** The agent writes `verify.json` with a verdict: `pass` (status success `pass`), `fail` (the head is
  broken: status failure `fail: see evidence in fanin`, the worker is nudged with the findings and the evidence path,
  VF-11) or `skill_broken` (the skill itself failed, not the head: no nudge; the owner is asked once and one maintenance task (PR shape, owner task, title naming the skill and the feature, `allowed_paths` the skill directory) is queued unless one is open, VF-12; the intended status is error, which the runner does not post yet). A
  run killed at `timeout` is `fail` with that reason. A run that ends with an unreadable `verify.json` or manifest is
  an error, never a verdict, and posts nothing.

### The run and worker hosts

A project with `verify_run` may list worker hosts; its implementation and return runs go to any of them
([placement](placement.md)). Decision: the verify run does not follow the task.

- **Where.** The verify run always starts on the control host, in a detached worktree of the project's clone there
  (`.claude/worktrees/fanin-verify-<pr>`), whichever host the task runs on and whatever `host_paths` says for that
  host (`verifyRuns.Verify` takes the project through `forges.control`). It fetches the PR's head and base branch
  from origin and checks out the sha the gate read; the worker's own worktree on its host is never read. A worker on a
  worker host delivers through `fanin_push`, so the head is on origin before the gate sees it.
- **Bound to the sha.** The status goes on the checked-out sha only. A fetch that fails, a sha that is not in the
  clone after the fetch and a head that moved since the gate read it are errors, never a verdict: no status, the gate
  holds and the failed-run rules apply (VF-61).
- **Why the control host.** The run needs the app's toolchain, the evidence directory under the state dir and the
  per-project verify lock, all on the control host; the doctor rows, the read views, the weekly maintain queue and
  `fanin verify init` read the skill from the same clone. Moving the run to the task's host would need the toolchain
  on every host, evidence copied back and a second checkout that can disagree with the first. Nothing is gained: one
  verify run per project runs at a time.
- **The load rule.** So `verify_run` needs a clone on the control host: with a worker host in the list, `local` must
  be the first host (rule `verify-run-home-local`, RH-34). A project whose first host is a worker host has only a bare
  mirror here, which the readers above cannot use; the error names the fix. `verify_run.host` stays `local` only.
- **A failed run.** The worker is nudged on its own host with the gate's reason and the findings, as on the control
  host. The evidence is on the control host; for a worker elsewhere the nudge says so beside the path.
- **Maintain tasks.** A `verify-maintain` task runs on the control host only: its `EVIDENCE_DIR` is a directory
  fanind makes locally, and it must see the app as the verify run does. The spread refuses every worker host for it
  with the reason `verify_maintain` (VF-62). A task already kept on a host stays there.
- A project with one host, or with `local` alone, is unchanged.

## The fast tier of an ended run

This section is about `fanin_verify` (the `verify` steps, AW-17), not `verify_run`. A worker's `fanin_verify` call
keeps running when its caller hangs up (AW-69), so the tier of a run that has ended would hold its host's lease and keep
the drain and `fanin deploy ready` waiting for a result nobody reads. fanind cancels it (SCENARIOS VF-64 to VF-66,
`internal/verify/ends.go`).

- **When.** A run is over for its verify when its state is final, or its task merged (`post_merge`) or ended (`done`,
  `failed`, `canceled`): `report.Service.RunEnded` reads it. The watch (`verify.Ends`, started by fanind with the
  `fanin_verify` service) reads each run that has a tier in flight or a kept lease place after every committed store
  transition (`store.Changed`) and when a tier starts; it never polls. `failed` counts although a failed task can be
  queued again: its next run has a new id and its own verify. The watch outlives fanind's stop signal and ends only
  when the drain is over (`verify.Deps.Stop`), because the scheduler keeps merging during the drain and a run that
  ends then must not hold the drain.
- **Which tiers.** Only those of the `fanin_verify` tool. The verify the push guard runs for `fanin_push` and the push
  hook is a push in progress: it is never cancelled. A live run keeps its tier. A gate or merge runs no fast tier.
- **What ends.** A tier waiting for the host lease gives up its place and the next waiting run gets the lease; a
  place kept after a `busy` answer (AW-67) is given up too. A running step is ended on its host, where it runs: each step
  of a watched tier runs under a wrapper that writes its process group id into a file of the worktree's git dir
  (`git rev-parse --git-path fanin-verify-<random>.pgid`) and exports `FANIN_VERIFY_STEP=fanin-verify-<random>`, which
  every process of the step inherits. The cancel runs a kill script there through the host's runner. Its processes of
  the step are those in that group, those that carry the variable (also one in a group or session of its own, such as
  `timeout`, `setsid` or job control make, or one whose parent is gone), and every descendant of either; nothing is
  matched by name. It stops them with `SIGSTOP` until a fresh listing names no new one, so none forks or moves away
  unseen, then kills them with `SIGKILL` and lists again: it succeeds only once none is left, and fails while one is or
  when the processes cannot be listed. A cancel before the wrapper wrote
  the file leaves a marker, and the wrapper then exits without starting the step. A step that has not started yet does not
  start. The lease is released and the drain's count ends only when the step's command has returned and a kill found no
  process of the step left, so the next heavy step never overlaps any process of it. A kill that failed is repeated every
  30 s (`killRetry`), also after the command returned, until one succeeds or fanind stops. The drain's cut at
  `self_deploy.verify_hold_max` (RP-59) ends a step the same way: every
  tier the drain can cut runs under the wrapper, also a push's, and the cut never cancels the step's own context. The
  wrapper reads its group from `/proc/$$/stat` and falls back to `ps` where there is no `/proc`; the kill lists processes
  from `/proc` (`stat`, `environ`) and falls back to `ps -A` and `ps -A -E` where there is none. A process that clears
  its environment and leaves the group and its parent is not found. A step stopped by its `verify_timeout` or fanind's stop, which
  its wrapper cannot clean up after, has its group file and marker removed by a separate call; a failed removal is
  logged (`verify: cannot remove the group file of a stopped step`) and changes no answer.
- **The record.** A cancelled tier ends with `verify.ErrRunEnded` naming the reason (`run succeeded`, `task
  post_merge`) and fanind logs `verify: canceled` with the reason. It has no outcome: no progress event (the run is
  over), no pass stored, nothing booked for the head's statuses, so it causes no repair run, no fix round and no red
  verdict.
- **Failures.** An unreadable answer whether the run ended cancels nothing: it is logged (`verify: cannot read whether
  the run ended; its verify goes on`) and the tier finishes. A kill that fails (no `git` on the host, neither `/proc`
  nor `ps`, a refused signal, a process of the step still alive after it) is logged with its cause (`verify: cannot end
  the step of an ended run`); the step runs to its end or `verify_timeout`, then the kill is repeated until no process
  of it is left; its host lease is released only then, and the tier still ends cancelled. The hold's limit (RP-59) uses
  the same kill path: a cut asks the step's host to end it, and a failed kill is logged (`verify: cannot end the step
  the drain cut`, once per try); the step keeps its lease and its place in the drain until its command returned and a
  kill found nothing of it left, then the call answers `drain.ErrInterrupted`. The kill that succeeds removes the
  group file and the cancel marker; fanind's stop in between leaves them to the same separate call as after a timeout.

## Runner

`verify.Verifier.Verify(ctx, Request)` is shaped like `internal/review`:

1. Validate the request and the config (skill, model, a positive timeout), read the PR and refuse an unreadable
   head, a closed PR or a head other than `Request.Head`.
2. Take the store lock `verify:<project>` (lease: timeout plus `LockGrace`). A held lock is `ErrRunBusy` (also
   `store.ErrLockHeld`) and nothing runs.
3. `git fetch`, a detached worktree `<dir>/.claude/worktrees/fanin-verify-<n>` at the head, removed on every exit path
   including a cancelled context. Git runs only through `runtime.Runner`.
4. Provision `create-verify-skill`, load the feature map of `.claude/skills/<skill>/features`, read the PR files
   and call `featuremap.Select`. `Skip` and `Exempt` post success with the description `docs only` or `bootstrap`
   and start no agent (VF-9).
5. Run `claude -p` headless in the worktree with the skill, the selected features, `verify_run.timeout`,
   `--permission-mode acceptEdits`, the evidence directory as `--add-dir`, `verify.Tools` (`verify.AllowedTools`:
   reads, `Write`, the git read commands and the build and drive tools; plus the skill's helpers,
   `bash .claude/skills/<skill>/*` and the scripts run directly, relative and absolute) and `verify.DeniedTools` as
   `--disallowedTools` (no `rm`, `gh`, sudo, kill or git writes; VF-45). A sudo password prompt is `ErrSudoPassword`.
   A run that ends `skill_broken` or without a verdict while a call was denied (the answer's `permission_denials`, or
   "requires approval" in the answer or the reasons) is `ErrPermissionDenied`: fanin's config error, never
   `skill_broken`; the scheduler asks the owner at once through the broken-gate path, without retries (VF-46). Never
   the implementing run.
6. Parse `verify.json` and `evidence.json` strictly (unknown fields, trailing data, an unknown verdict or kind, a
   manifest for another head, a path that leaves the directory, a size or sha256 that differs, a feature that was
   not selected, a pass without evidence are all `ErrUnreadable`). A manifest entry that names `verify.json`,
   `evidence.json` or `pids.txt` is skipped (debug log), never an error (VF-52).
7. Post `fanin/verify` (`gate.VerifyContext`) on the head with `Request.EvidenceURL` as the link. The description is
   generic and goes through `forge.Redact` and the default scrubber. A post failure is an error.
8. Book the tokens as a `verify` token usage (phase constant `verify.PhaseVerify`).

Each attempt gets its own fresh directory, `runs/<run>/evidence/<n>/` (`verify.NewAttempt`, n = 1, 2, ... claimed
with an exclusive mkdir), so a retry after a failure, a `skill_broken` question or the owner's "retry gate" never
meets an earlier verdict (VF-49). A `verify.json` or `evidence.json` already in the directory is `ErrStale`, a guard
against a fanin bug: the scheduler logs `VerifyStale`, counts no attempt, asks nobody, sets no hold and runs a fresh
attempt on the next gate tick (VF-50).

## Per-feature results and the run record

`verify.json` may carry a `features` list, one entry per selected feature:
`{"name", "verdict": "pass|fail|skipped", "reasons": [...]}` (VU-1). The strict parser rejects, as `ErrUnreadable`, a
feature outside the selected set, a feature listed twice, an unknown verdict or field, a failed feature without reasons
and a run verdict that disagrees with the list: `pass` with a failed feature, `fail` with none (VU-2, VU-3).
`skill_broken` takes any list. A `verify.json` without the list is valid and records no features.

The Verifier stores one `verify_runs` row per run (`store.RecordVerifyRun`, [store](store.md)) with the project, task,
run, PR, head, the base branch's head it fetched (`git rev-parse --verify origin/<base>`), verdict, feature results and
evidence directory. It writes the row before the `fanin/verify` post, so a run that cannot store its row returns the
error and posts nothing (VU-7); a failed post leaves the row, a record of what the run found. A `skill_broken` run is
stored too; a docs-only or bootstrap head is stored as a `pass` without features or evidence dir (VU-9). An unreadable
`verify.json` or manifest stores nothing. The row is a record only: the feature map never reads it.

## Read views

The read API shows the feature map and the runs of the record ([api](api.md#verify-read-views-scenarios-vu-10-to-vu-18)).
`internal/verifyview` builds the views; git runs through `runtime.Runner` in the project's checkout, never in a worker
worktree.

- **Map.** The feature files are `.claude/skills/<verify_run.skill>/features/*.md` at `origin/<base>`, read with
  `git ls-tree` and `git show` into `featuremap.Load`. No feature file, or an invalid one, is an error (the API
  answers 500), never an empty map. A feature's detail comes from the `## User path` (text), `## Gotchas` and
  `## Sub-features` (`- ` bullets) sections of its body, matched case-insensitively; a missing section is empty.
- **Last result.** A feature's result is the newest pass or fail among the project's last 200 runs; a skipped result
  was not driven and does not count. A feature without one is in `gaps.never_verified`.
- **Gaps.** `gaps.unmapped` is `featuremap.Unmapped` over `git ls-tree -r --name-only` of the base commit (docs and
  `verify-*` skill files never count), cut at 200 files with `unmapped_total` counting all. The tree is cached per
  project by base commit (VU-18).
- **Task view.** Of the task's newest row: the diff is `git diff --name-only <base_sha>...<head>`; `featuremap.Select`
  gives the mode (`run`, `docs_only`, `bootstrap`) and the touched features. The map is the head's when the diff
  changes a feature file (`map_source` `head`), else the base's. Reasons and manifest entries come from the evidence
  directory; a removed one is `evidence.swept`. A task without a row is `never_verified`.
- **History and regression.** A run is a regression when the feature failed in it and the next older driven result
  of the feature passed. A skipped result is never one and is passed over when looking for the older result.
- **Not configured.** A project without `verify_run` answers `configured: false` with a message, not an empty view.
- **Failures.** An unreadable git, skill, store or evidence file is an error and a 5xx, never a verdict or an empty
  list (VU-16).
- **Evidence files.** Served only from the run's manifest by exact name: no path outside the attempt directory (read
  through `os.Root`), size and sha256 checked against the manifest (a mismatch is 500). The type comes from the kind:
  `text/plain` for a terminal capture, else png, jpg, txt, log and json by extension; the answer carries
  `nosniff`, a sandbox CSP and `no-store` (VU-14, VU-15).

## Evidence

Each attempt writes below `runs/<run>/evidence/<n>/`; earlier attempts stay as they are:

```
runs/<run>/evidence/<n>/
  verify.json        {"verdict": "pass|fail|skill_broken", "reasons": [...]}
  evidence.json      manifest: {"head", "files": [one entry per file: name, kind screenshot|terminal|side-effect,
                     feature, bytes, sha256]}
  pids.txt           the PIDs the run started, one per line
  <feature>/…        screenshots, logs, transcripts the skill saves
```

The manifest is written last and atomically, so a half-written directory has none. fanind serves every attempt's
directory read-only under the run's page (VF-13, VF-49); evidence written straight into `runs/<run>/evidence/` before
attempts existed is served as attempt 0. The `fanin/verify` status links `Request.EvidenceURL`, which fanind leaves
empty while it knows no public address. Files outside the directory or
absent from the manifest are not served. The reaper removes it with the run directory (SW-4).

## Cleanup

The verify agent starts dev servers and browsers and appends each PID to `pids.txt`. When the run ends, whatever the
outcome (verdict, timeout, error or cancelled context), the runner kills the process group of each reported PID with
`kill -TERM -- -<pid>`; a group already gone is fine. A line that is no PID above 1, or is fanind's own, is
`ErrBadPID`: the other PIDs are still killed and nothing is killed by name. Killing again at fanind start for a dead
run (VF-14) is not built yet. The runner never deletes evidence.

## Skill provisioning

fanin embeds `create-verify-skill` (`internal/skills/create-verify-skill/SKILL.md`, `go:embed`) and
provisions it beside a run's worktree with `skills.Provision(worktree, names...)`. The setup run (the run
that writes a project's verify skill) and the verify run call it before the agent starts.

- **Mechanism, tested 2026-12-03 with `claude -p` 2.1.310 and again for `--add-dir` on 2026-12-10.** The `Skill` tool
  finds a skill under `.claude/skills/<name>/SKILL.md` in the worktree, in a `--plugin-dir` plugin and in the
  `.claude/skills/` of a `--add-dir` directory. fanin uses the last: `Provision` writes
  `<worktree>-skills/.claude/skills/<name>/SKILL.md` (`skills.Dir(worktree)`) and returns that directory, and the run
  gets it as `--add-dir` (`runtime.RunSpec.SkillDir` for herdr and hc, `headless.Spec.AddDirs` for the verify run). A
  worker of an endpoint kind gets it as `--plugin-dir` too (MC-22) and sees `.claude:<name>`. Otherwise the
  skill names stay the same and no plugin manifest is needed.
- **Never in the worktree.** Nothing is written into the worktree or the repository's `info/exclude`, so no project
  tool that globs the tree (markdownlint `**/*.md`, a line-length check) can see a provisioned skill, and it never
  lands in a PR (VF-19). The verify run removes its directory with its worktree; a task run's directory stays
  beside its worktree (a few kilobytes) and is rewritten by the next run. A project's own `verify_run.skill` still lives in the worktree.
- **Legacy copies (VF-58).** Worktrees provisioned before #542 hold `.claude/skills/<name>/` (git-excluded). Before each
  start of a run with a worktree the scheduler calls `skills.RemoveLegacy`: for each embedded skill name it removes the
  directory only when git does not track it and it holds just the embedded `SKILL.md`; a tracked or edited one is kept
  and logged. It then drops fanin's `/.claude/skills/<name>/` lines from the repository's `info/exclude` (found with
  `git rev-parse --git-path info/exclude`), keeping the line of an edited untracked copy. A failure is logged and the
  run starts anyway.
- **Writes.** The skill file is written atomically (`internal/atomicfile`).
- **Failure.** Any failure is an error matching `skills.ErrProvision`, naming the path and the cause, and the run
  does not start (VF-20).

### Setup run

`fanin verify init <project> [--app NAME]` (`internal/verifyinit`, route `POST /api/v1/projects/{p}/verify/init`)
queues the setup task through intake: a PR-shape owner task labelled `verify-init` (`model.LabelVerifyInit`) with
`allowed_paths` `.claude/skills/verify-*/**` and a generated prompt that tells the worker to run the provisioned
skill, write `.claude/skills/verify-<app>/`, prove it with one real end-to-end run, attach the evidence summary to the
PR body and leave app code alone (VF-21). It refuses, naming the fix, a project without `verify_run`, an `--app` that
differs from `verify_run.skill`, a skill dir already on `origin/<base>`, a paused project and an unreadable git
(VF-22). The scheduler provisions `create-verify-skill` into the worktree of each run of a `verify-init` task
after the worktree is prepared (`sched.Deps.Skills`); a failed or missing provisioner fails the spawn (VF-24).

### The skill

The embedded skill tells the agent to generate `.claude/skills/verify-<app>/` with a `SKILL.md` of six sections,
Launch, Doctor, Drive, Evidence, Cleanup and Helpers, and `features/<name>.md` files (frontmatter `name` and `paths`,
read by `internal/verify/featuremap`). It bakes in these rules (VF-18):

- Drive only the real user path: no internal setters or test endpoints; mocks only at a boundary that already exists
  in production code.
- Capture, per action, the action, the resulting state and the side effects.
- "Ready" means usable from an empty data dir.
- Cleanup kills only the PIDs the run started and never deletes evidence.
- The skill proves itself: one real end-to-end run, its evidence attached to the PR that adds the skill.

### The maintain skill

`maintain-verify-skill` (embedded like the create skill) keeps a skill and its map honest. A task labelled
`verify-maintain` (`model.LabelVerifyMaintain`) gets it provisioned into its worktree (VF-27). The skill edits only
`.claude/skills/verify-*/`, drives every feature live and ends `clean` (no PR), `changed` (one PR, at most one open on
the skill directory) or `blocked`. A product gap is a fix task through `fanin_task_add`, never a report or an edit of
the map that hides it (VF-26).

#### The maintain run's environment

A maintain run gets the run environment of a verify run before its worker starts (VF-59):

- **Evidence.** fanind creates a fresh attempt directory `<runs dir>/<run id>/evidence/<n>` (`verify.NewAttempt`, the
  layout of a verify run's evidence, VF-49) and puts `EVIDENCE_DIR` into the `env` of the run's Claude settings, so
  every Bash call of the session has it and the skill's helpers need no `VAR=value` prefix or export. It lives in the
  run directory and is swept with it, by the same rules as a verify run's evidence (SW-4, SW-6). Opencode workers
  read no Claude settings and get none; the maintain skill is a Claude skill.
- **Dependencies.** A verify run installs nothing itself; its skill may run the build tools it is allowed. A maintain
  worker works in a fresh worktree without the project's dependency directories, so fanind runs the project's
  `verify_run.maintain.setup` (a shell command such as `npm ci`, through `sh -c` in the worktree, bounded by
  `setup_timeout`, default `10m`) after the skill is provisioned and before the worker starts. No `setup` runs
  nothing; a `setup` with no installer wired fails closed.
- **Failure.** A directory that cannot be created or a failed or timed-out setup is `sched.ErrRunEnv`: no worker
  starts, and fanind applies the policy of a worker's `blocked` report with reason `env_broken` and the cause as its
  text: the task pauses for the owner, a restart and a repeated cause as in BR-7 and BR-14.
- The maintain task's prompt says that `EVIDENCE_DIR` is set and the setup ran, and to call the helpers with no
  prefix and no export.

### Queueing the maintain task

fanind queues the task itself (`internal/verifymaintain`, loop `verify-maintain`, SCENARIOS VF-29) for every project
with `verify_run`, configured by `verify_run.maintain`:

- **Weekly.** `schedule` is a weekly cron `M H * * D` in fanind's local time (D 0-7, 0 and 7 Sunday; default
  `0 3 * * 1`) or `off`. Each project with a schedule keeps one timer row of kind `verify-maintain` on the injected
  clock; a timer that no longer falls on the schedule is re-armed on the new time, one of a project without a schedule
  is disarmed. A due timer queues the task and arms the next date after now, so missed dates fire once.
- **After a mapped merge.** With `on_mapped_merge` (default `true`) the loop reads the project's `merged` events after
  its own event cursor (row `verify-maintain:<project>` of `event_cursors`; a project without one starts at the newest
  event, so no history is replayed). The `merged` event carries the PR number (attr `pr`); the loop reads the PR's
  changed files from the forge and the feature map of the skill from `origin/<base>` (`git ls-tree`, `git show`) and
  queues the task when `featuremap.TouchedWithoutUpdate` names a feature: a changed file a feature's paths match while
  no file of the map changed. A merge without a map on the base maps nothing and is passed over silently; an invalid
  map, or an event without a PR number, is logged and passed over (the weekly task covers both). The cursor moves past
  each event checked.
- **The task.** A PR task through intake, labelled `verify-maintain`, `allowed_paths` `.claude/skills/<skill>/**`, its
  prompt naming `maintain-verify-skill` and why it was queued. Its ID names the trigger
  (`<project>-verify-maintain-<due unix>`, `<project>-verify-maintain-m<event seq>`), so a replay after a crash queues
  nothing more.
- **The limits of a feature file.** The prompt of this task, and of the repair task of a `skill_broken` run (VF-12),
  states what `featuremap.Load` accepts (`featuremap.Rules`): only the frontmatter keys `name` and `paths`, a unique
  name, valid repo-relative globs, at least one and at most `pathglob.MaxPaths` of them (the number comes from the
  constant), and wider globs or a second feature file at the limit. No command checks the feature files of a worktree
  (`fanin doctor` reads those of `origin/<base>`), so the prompt has the worker check them itself before the push.
- **Dedupe.** No task is queued while a `verify-maintain` task of the project is not in a terminal state (queued,
  running, gating on its open PR, needs owner); this includes the repair task of a `skill_broken` verify run (VF-12).
- **Skill dir missing.** A weekly trigger whose skill dir is not on `origin/<base>` queues nothing and records one
  project event `verify_maintain_skipped` (in `owner.AttentionEvents`) whose detail names `fanin verify init` and
  `schedule: off`.
- **Failures.** An unreadable git, forge or store is an error, never a verdict: the pass is logged, the due timer and
  the cursor stay, and the loop tries again after a minute.

### Intake of the originals

Both skills are rewrites of the cursor/plugins pstack skills `create-verification-skill` and
`maintain-verification-skill` at commit `49bee94fc8ff73daa26479d9e228131f4ade5d49` (MIT). The originals sit unchanged
in `third_party/skills/cursor-plugins/<sha>/` with the licence; each shipped `SKILL.md` has the provenance section
and lists its deviations ([skill intake](skill-intake.md), VF-28).
