## Verify run

An opt-in fresh agent run per PR head ([spec](spec/verify.md), [ADR-0005](adr/0005-verify-fresh-run.md)). The block
is `verify_run`; the `verify` step list of AW-17 is separate.

**VF-1**
- Given: a project with and without `verify_run`.
- Then: without it the project is unchanged (no `VerifyRun`); with it, `required_for` defaults to `["**"]`, `host` to
  `local` and `timeout` to 30m, from the embedded schema.
- Source: issue #176. Test: `internal/config/verifyrun_test.go`. Mark: CHANGES (new).

**VF-2**
- Given: an unknown key, a missing `skill`, a bad skill name, timeout or glob, an empty `required_for`, or
  `verify_run` under `defaults`.
- Then: the load fails with the file, the pointer and the rule.
- Source: issue #176. Test: `internal/config/verifyrun_test.go`. Mark: CHANGES (new).

**VF-3**
- Given: `verify_run.host` names a remote host or an unknown one.
- Then: the load fails naming the key, the value and the fix (`host: local`).
- Source: issue #176. Test: `internal/config/verifyrun_test.go`. Mark: CHANGES (new).

**VF-4**
- `fanin config effective` prints `verify_run` with its defaults for a project that sets it, and nothing for one that
  does not.
- Source: issue #176. Test: `internal/config/verifyrun_test.go`. Mark: CHANGES (new).

**VF-5**
- `fanin doctor` row `verify-skill`: ok when `.claude/skills/<skill>` is on `origin/<base>`; FAIL when it is not or
  git cannot say. No row without `verify_run`.
- Source: issue #176. Test: `internal/doctor/verifyrun_test.go`. Mark: CHANGES (new).

**VF-6**
- `fanin doctor` row `verify-host`: ok when the host is `local` and the checkout is a directory; FAIL otherwise.
- Source: issue #176. Test: `internal/doctor/verifyrun_test.go`. Mark: CHANGES (new).

**VF-7**
- Given: a PR head with green checks in a project with `verify_run`.
- Then: a fresh agent runs the skill against that head and sets `fanin/verify`; a new head discards the old verdict.
- Source: issue #176. Test: `internal/verify/agent_test.go`. Mark: CHANGES (new). The `pending` status at run start is
  not posted yet (VF-10).

**VF-8**
- Feature selection: a PR needs a run when a changed file matches `required_for`; a docs-only diff is skipped with
  status success; an unclear diff runs every feature.
- Source: issue #176. Test: —. Mark: CHANGES (new), open in `scripts/scenario-open.txt`.

**VF-9**
- Given: a PR whose changed files all lie under `.claude/skills/verify-*/`.
- Then: it is exempt (bootstrap): `fanin/verify` success without a run.
- Source: issue #176. Test: `internal/verify/agent_test.go`. Mark: CHANGES (new).

**VF-10**
- Gate order: CI, then verify, then the review. No `fanin/verify` status (or a pending one) holds the gate with cause
  `no_verify`; a red one with cause `verify`; only a diff matching `required_for` needs one.
- Source: issue #176. Test: `internal/gate/verify_test.go`, `internal/sched/verify_test.go`, `cmd/fanind/required_test.go`. Mark: CHANGES (new).

**VF-11**
- Verdict `fail`: status failure, and the worker is nudged with the findings and the evidence path; it counts as a fix round.
- Source: issue #176. Test: `internal/sched/verify_test.go`. Mark: CHANGES (new).

**VF-12**
- Verdict `skill_broken`: no nudge to the worker; one maintenance task is queued and the owner is asked once. Status
  error is open: the runner posts no status yet, so the gate holds with `no_verify`. The maintenance task's prompt
  states what `featuremap.Load` accepts, with the path limit from `pathglob.MaxPaths`.
- Source: issue #176. Test: `internal/sched/verify_test.go`. Mark: CHANGES (new).

**VF-13**
- Evidence: `runs/<run>/evidence/` holds `evidence.json` (written last, atomically) and the files it lists; fanind
  serves exactly those, read-only (VF-37, VF-38).
- Source: issue #176. Test: `internal/api/evidence_route_test.go`. Mark: CHANGES (new).

**VF-14**
- Cleanup: the PIDs the run started are recorded and their process groups killed when it ends and, for a dead run,
  at fanind start; never by name.
- Source: issue #176. Test: —. Mark: CHANGES (new), open in `scripts/scenario-open.txt`.

**VF-15**
- Given: a skill's `features/` directory of Markdown files with YAML frontmatter (`name`, `paths`) and a body.
- Then: each parses into a feature; an unreadable directory, missing or unknown frontmatter, an empty name or paths, a
  bad glob or a repeated name is an error naming the file and the key.
- Source: issue #176. Test: `internal/verify/featuremap/featuremap_test.go`. Mark: CHANGES (new).

**VF-16**
- Given: a PR's changed files and the feature map.
- Then: a diff only under `.claude/skills/verify-*/` is exempt; a docs-only diff is skipped; otherwise the features
  whose paths match run, and a code file that matches none selects every feature.
- Source: issue #176. Test: `internal/verify/featuremap/featuremap_test.go`. Mark: CHANGES (new).

**VF-17**
- Given: changed files and the feature map.
- Then: `Unmapped` lists the code files no feature covers; `TouchedWithoutUpdate` lists the features whose paths
  changed while no feature file did.
- Source: issue #176. Test: `internal/verify/featuremap/featuremap_test.go`. Mark: CHANGES (new).

**VF-18**
- Given: the embedded `create-verify-skill`.
- Then: its text holds the sections Launch, Doctor, Drive, Evidence, Cleanup and Helpers and each evidence rule (real
  user path only, action/state/side effects, ready from an empty data dir, kill only own PIDs, never delete evidence,
  self-proof attached to the PR).
- Source: issue #176. Test: `internal/skills/skills_test.go`. Mark: CHANGES (new).

**VF-19**
- Given: a run's worktree.
- Then: `skills.Provision` writes the skill atomically under `<worktree>-skills/.claude/skills/`, a sibling of the
  worktree, and returns that directory; nothing is written into the worktree, so no project tool that globs it (a
  markdownlint `**/*.md`) sees the skill and `git status` stays clean. The run's claude gets the directory as
  `--add-dir` (herdr, hc, the headless verify run).
- Source: issue #176, owner task fanin-841. Test: `internal/skills/skills_test.go`,
  `internal/skills/skills_integration_test.go`, `internal/runtime/herdr/start_test.go`,
  `internal/runtime/hc/start_test.go`, `internal/verify/agent_test.go`. Mark: CHANGES (new).

**VF-20**
- Given: the skills directory cannot be written, or the skill is unknown.
- Then: `Provision` returns an error matching `ErrProvision` that names the path and the cause.
- Source: issue #176. Test: `internal/skills/skills_test.go`. Mark: CHANGES (new).

**VF-21**
- Given: `fanin verify init <project> [--app NAME]` for a project with `verify_run`, its skill dir not on `origin/<base>`
  and no pause.
- Then: a normal queued PR-shape owner task is created through intake with label `verify-init`, `allowed_paths`
  `.claude/skills/verify-*/**` and a generated prompt: run the provisioned `create-verify-skill`, write
  `.claude/skills/verify-<app>/`, prove it with one real end-to-end run, attach the evidence summary to the PR body, and
  never touch app code. `--app` defaults to the skill name without `verify-`.
- Source: issue #176. Test: `internal/verifyinit/verifyinit_test.go`. Mark: CHANGES (new).

**VF-22**
- Given: `verify init` for a project without `verify_run`, with `--app` naming another dir than `verify_run.skill`,
  whose skill dir is already on `origin/<base>`, that is paused, or whose git cannot answer.
- Then: it is refused, nothing is queued, and the error names the fix (add the block, set `verify_run.skill`, edit or
  delete the existing skill dir, `fanin resume`, fix git). An unreadable git is never "the dir is absent".
- Source: issue #176. Test: `internal/verifyinit/verifyinit_test.go`. Mark: CHANGES (new).

**VF-23**
- Given: `POST /api/v1/projects/{p}/verify/init` and the CLI `fanin verify init`.
- Then: the route answers 201 with the task, 409 `conflict` for a refusal of VF-22, 404 for an unknown project; the CLI
  prints the task ID and wraps the daemon's answer.
- Source: issue #176. Test: `internal/api/verifyinit_route_test.go`, `cmd/fanin/cmd_verify_test.go`. Mark: CHANGES (new).

**VF-24**
- Given: a run of a task labelled `verify-init`.
- Then: after its worktree is prepared, the scheduler provisions `create-verify-skill` into it before the worker
  starts; a failed provision fails the spawn closed, and a daemon without a provisioner fails it too.
- Source: issue #176. Test: `internal/sched/verifyinit_test.go`. Mark: CHANGES (new).

**VF-25**
- Given: the embedded `create-verify-skill`.
- Then: it runs as a fanind task, not an interview (answers from the repo and the `quality` block), and names the recipe
  per surface (Playwright in the pinned container, the built Go binary, `nix flake check` plus host evaluation), the
  feature files with `name` and `paths` frontmatter, waiting on observable state only, cleanup by exact PID, a
  non-building tree as a separate fix task (`fanin_task_add`) and the one end-to-end proof.
- Source: issue #190 (Q-16). Test: `internal/skills/skills_test.go`. Mark: CHANGES (new).

**VF-26**
- Given: the embedded `maintain-verify-skill`.
- Then: it edits only the skill directory, ships at most one PR on it, ends `clean`, `changed` or `blocked`, drives
  every feature live, and turns a product gap into a fix task, never a report.
- Source: issue #190 (Q-16). Test: `internal/skills/skills_test.go`. Mark: CHANGES (new).

**VF-27**
- Given: a run of a task labelled `verify-maintain`, and `Provision` of `maintain-verify-skill`.
- Then: the scheduler provisions `maintain-verify-skill` into its worktree before the worker starts; `Provision` writes
  it atomically and excludes it like the create skill.
- Source: issue #190 (Q-16). Test: `internal/sched/verifyinit_test.go`, `internal/skills/skills_test.go`. Mark: CHANGES (new).

**VF-28**
- Given: the two upstream skills of cursor/plugins pstack at commit `49bee94fc8ff73daa26479d9e228131f4ade5d49`.
- Then: the originals are vendored unchanged with the MIT licence under `third_party/skills/cursor-plugins/<sha>/`, and
  each shipped skill's provenance names that commit and licence ([skill intake](../skill-intake.md)).
- Source: issue #190 (Q-16). Test: `internal/skills/skills_test.go`. Mark: CHANGES (new).

**VF-29**
- Given: a project with `verify_run` (its `maintain` block defaults to `schedule: "0 3 * * 1"` and
  `on_mapped_merge: true`), and on the injected clock a week passing, or a merge whose PR (read from the forge) changes
  a file that a feature of the skill's map on `origin/<base>` covers while no file of the map changed.
- Then: fanind queues one PR task labelled `verify-maintain` with `allowed_paths` `.claude/skills/<skill>/**`, unless
  a `verify-maintain` task of the project is not yet done (queued, running, or gating on its open PR). Missed weekly
  dates fire once; a replayed trigger queues nothing more. `schedule: off` arms no weekly timer, `on_mapped_merge:
  false` checks no merge, and a changed schedule re-arms on the new time. A skill dir missing on `origin/<base>` queues
  no weekly task and records one `verify_maintain_skipped` event (owner attention) naming `fanin verify init`; a merge
  then maps nothing and records none. An unreadable git, forge or store is an error, never a verdict: the due timer
  and the merge stay and are tried again. The task's prompt states what `featuremap.Load` accepts, with the path limit
  from `pathglob.MaxPaths`.
- Source: issue #190 (Q-16), owner task fanin-792. Test: `internal/verifymaintain/verifymaintain_test.go`,
  `internal/config/verifyrun_test.go`, `internal/sched/merge_retry_test.go`, `internal/sched/ci_stop_test.go`.
  Mark: CHANGES (new).

**VF-30**
- Given: a head with cause `no_verify` and a verify run in a project with `verify_run`.
- Then: the run goes in the background under a lease, outside the worker slots, one per task; a failed run is tried
  again, the third failure on one head asks the owner.
- Source: issue #176. Test: `internal/sched/verify_test.go`. Mark: CHANGES (new).

**VF-31**
- Given: a project without `verify_run`, or a diff that matches no `required_for` glob.
- Then: the gate gives the same results as before the verify stage, and a `fanin/verify` status is ignored.
- Source: issue #176. Test: `internal/gate/verify_test.go`, `internal/sched/verify_test.go`, `cmd/fanind/required_test.go`. Mark: CHANGES (new).

**VF-37**
- Given: a task with verify runs under `runs/<run>/evidence/`.
- Then: `GET /api/v1/tasks/{id}/evidence` lists each run with head, verdict, reasons and files, newest first; a run
  whose head is not the task's current head is marked stale; a missing manifest is no evidence, an unreadable one says
  why, an unknown task is a 404; owner auth only.
- Source: issue #176. Test: `internal/api/evidence_route_test.go`. Mark: CHANGES (new).

**VF-38**
- Given: the evidence files of a run.
- Then: `GET /api/v1/tasks/{id}/evidence/{run}/{name}` serves a file only when the manifest lists it; traversal,
  unlisted names, symlinks and a manifest that escapes are refused, a disallowed type is a 415, a file over the cap a
  413; the answer is `nosniff`, `Content-Security-Policy: sandbox` and carries a `Content-Disposition`.
- Source: issue #176. Test: `internal/api/evidence_route_test.go`. Mark: CHANGES (new).

**VF-39**
- Given: a verify run with evidence and a verdict.
- Then: the forge receives only the generic `fanin/verify` status line and the link to fanin, never a reason, a file
  name or a feature.
- Source: issue #176. Test: `internal/verify/agent_test.go`. Mark: CHANGES (new).

**VF-40**
- Given: a task with verify evidence.
- Then: the task page shows an Evidence panel (verdict badge, features driven, screenshots inline, terminal captures as
  text, side effects, newest head first, a note when the verify is older than the head) and a verify stage in the
  stage bar.
- Source: issue #176. Test: `internal/api/web_routes_test.go`, `scripts/render/evidence.test.js`. Mark: CHANGES (new).

**VF-41**
- Given: a project with `verify_run` and a PR whose files match the `paths` of a feature while no `features/*.md` of the
  skill is in the diff.
- Then: fanind computes the list with `featuremap.TouchedWithoutUpdate` and puts it in the review prompt's evidence
  with the rule to name those features as a minor finding (OC-73) unless the change is clearly internal; a diff that
  also changes a feature file, or touches no feature, adds nothing.
- Source: issue #176. Test: `internal/review/featuremap_test.go`. Mark: CHANGES (new).

**VF-42**
- Given: a project without `verify_run`.
- Then: the review prompt is the same as before the feature map check; no feature map is read.
- Source: issue #176. Test: `internal/review/featuremap_test.go`. Mark: CHANGES (new).

**VF-43**
- Given: a project with `verify_run` whose feature map or PR file list cannot be read, or whose feature files are
  invalid or duplicate while the PR changes none of them.
- Then: the review fails with an error that names the file and the fix and posts no status; it is never an empty list.
  An invalid map the PR changes is VF-67, unless the PR's file list cannot be read: then it is `ErrEvidence` too.
- Source: issue #176. Test: `internal/review/featuremap_test.go`. Mark: CHANGES (new).

**VF-44**
- Given: `fanin doctor` on a project with `verify_run`.
- Then: a `feature-map` row warns for each feature file whose `paths` match no file on the base branch (a stale
  map); a map that cannot be read or parsed is a FAIL; a project without `verify_run` has no row.
- Source: issue #176. Test: `internal/doctor/verifyrun_test.go`. Mark: CHANGES (new).

**VF-45**
- Given: a verify run of a project whose skill drives the app through its own helper scripts.
- Then: the headless run gets the evidence directory as `--add-dir`, `--permission-mode acceptEdits`, allowed rules for
  `bash .claude/skills/<skill>/*` and for running those scripts directly (relative and absolute), and the bans as
  `--disallowedTools` (`rm`, `gh`, `sudo`, `kill`, git writes); the answer's `permission_denials` are read.
- Source: owner task fanin-793. Test: `internal/verify/agent_test.go`, `internal/runtime/headless/headless_test.go`. Mark: CHANGES (new).

**VF-46**
- Given: a verify run that ends `skill_broken` or without a verdict while a call was denied (a `permission_denials`
  entry or "requires approval" in the answer or the reasons).
- Then: it is `ErrPermissionDenied`, a fanin config error naming the denied call: no status, no maintenance task, no
  retry (except VF-56's one retry of a call outside the rules); the owner is asked once with a stop hold on the project. A run that still ended pass or fail keeps its verdict.
- Source: owner task fanin-793. Test: `internal/verify/agent_test.go`, `internal/sched/verify_test.go`,
  `internal/sched/verify_hint_test.go`. Mark: CHANGES (new).

**VF-47**
- Given: a verify run whose skill calls its helpers below `.claude/skills/<skill>/` (any depth), with or without a
  leading `cd <worktree> &&`, by relative or absolute path, through `bash` or directly.
- Then: claude's Bash rule check (compound commands split, `cd` into the worktree read-only, `*` across `/`) allows
  every such call and still refuses `cd <worktree> && git push` and the other bans. claude never allows a call past a
  `VAR=value` prefix or an `export`, so fanin sets `EVIDENCE_DIR` to the evidence directory in the run's environment,
  and the prompt says: the directory is already the worktree, helpers by relative path without cd, no assignment or
  export, absolute evidence paths in redirects.
- Source: owner task fanin-795. Test: `internal/verify/permissions_test.go`. Mark: CHANGES (new).

**VF-48**
- Given: a verify run refused a call.
- Then: the error, the stop hold's reason and the log keep each refused call whole up to 500 characters; a hold
  reason keeps up to 2000 characters (other free-text fields stay at 400).
- Source: owner task fanin-795. Test: `internal/verify/permissions_test.go`, `internal/store/hold_test.go`. Mark: CHANGES (new).

**VF-49**
- Given: a verify run whose first attempt wrote `verify.json` (a failure, a `skill_broken` question, the owner's
  "retry gate") and a retry on the same head.
- Then: each attempt writes `runs/<run>/evidence/<n>/` (n = 1, 2, ...), a fresh directory; an earlier attempt's
  evidence is never reused or deleted and stays listed and served (`?attempt=<n>` on the file URL).
- Source: owner task fanin-794. Test: `cmd/fanind/verifyrun_test.go`, `internal/api/evidence_route_test.go`. Mark: CHANGES (new).

**VF-50**
- Given: a verify run that ends `ErrStale` (its evidence directory already held a verdict or manifest).
- Then: it is fanin's fault, not the gate's: one error line, no count toward the VF-30 attempts, no owner question,
  no stop hold; the next gate tick runs a fresh attempt.
- Source: owner task fanin-794. Test: `internal/sched/verify_test.go`. Mark: CHANGES (new).

**VF-51**
- Given: two PRs of one project at the gate; the second one's verify finds the project's verify lock
  (`verify:<project>`) held by the first one's run, on every attempt.
- Then: `ErrRunBusy` is no verify result: one info line, no count toward the VF-30 attempts, no owner question, no
  stop hold. The task waits; the end of the project's running verify re-gates it at once, the `gate_retry` armed
  before the run (60 s) is the fallback for a lock held outside this scheduler.
- Source: owner task fanin-796. Test: `internal/sched/verify_test.go`. Mark: CHANGES (new).

**VF-52**
- Given: a verify run wrote a valid `pass` and an `evidence.json` that also lists `pids.txt`, `verify.json` or
  `evidence.json`; or one that lists a path outside the evidence directory (`../x`).
- Then: the fanin files are skipped (one debug line each), the rest is checked strictly and the verdict stands; the
  outside path is `ErrUnreadable` and the message says the path is outside the evidence directory. The prompt says to
  list only saved evidence files, never those three.
- Source: owner task fanin-798. Test: `internal/verify/agent_test.go`. Mark: CHANGES (new).

**VF-53**
- Given: the embedded `create-formal-verification-skill`, and a `verify-init` run.
- Then: its text holds the six rule groups (strongest target; the question picks the tool; verify once in the real
  repo; generate `formal-verify-<area>/` with SKILL.md and coverage.md in the format of `spec/formal.md`; prove it
  with a scratch break that is caught and dropped, evidence on the PR; findings stay findings, honest scope, every
  model element points to code). `Provision` writes it atomically and excludes it like the verify skills, a failure
  matches `ErrProvision`, and the scheduler provisions it next to `create-verify-skill` in a `verify-init` run.
- Source: issue #178. Test: `internal/skills/skills_test.go`, `internal/sched/verifyinit_test.go`. Mark: CHANGES (new).

**VF-54**
- Given: a project with a regression (newest run fail after a pass), a pass, a never-verified feature and gaps.
- Then: `fanin verify status [project]` prints one line per feature (verdict, short head, age, history strip like
  `..pp.f` oldest first, `REGRESSION` marker) and a gaps line; a project without `verify_run` prints its message;
  `--json` prints the project and the histories as the API's wire types.
- Source: issue #177. Test: `cmd/fanin/cmd_verify_view_test.go`. Mark: CHANGES (new).

**VF-55**
- Given: a task with a verify run, one never verified, one whose evidence directory was swept.
- Then: `fanin verify show <task>` prints touched, driven, verdict, reasons and the evidence list (kind, name, URL);
  a swept run says so; never verified says so; `--json` prints the `wire.VerifyTask`.
- Source: issue #177. Test: `cmd/fanin/cmd_verify_view_test.go`. Mark: CHANGES (new).

**VF-56**
- Given: a verify run refused a Bash call that no `verify.Tools` rule allows (a part such as `echo` or `| tail`), and
  that ended without a verdict or `skill_broken`.
- Then: fanin runs the verify once more, its prompt naming the call ("do not call X; it is refused"); a pass or fail
  then stands, with no hold. A second refusal, or a refused `AllowedTools` entry or skill helper, is VF-46's config
  error at once. The prompt lists the allowed calls from `verify.Tools` and says: one command per call, no pipe into a
  tool outside the list, Read instead of cat/head/tail, `EVIDENCE_DIR` is set, never echo it.
- Source: owner task fanin-839 (honeycomb#773). Test: `internal/verify/agent_test.go`. Mark: CHANGES (new).

**VF-57**
- Given: a worker reports `verify_red_outside_diff` naming a path that git does not track in its worktree (a file
  fanin or the machine put there, not a project test).
- Then: no suspect test and no `fix(test): red outside the diff` project task is recorded, however often the path is
  named; the path is named as fanin's own file, the worker is nudged once and a repeat pauses the task for the owner.
  `sched.GitBranchWork.Tracked` answers by `git ls-files -- <path>`; an unreadable git is an error, never a verdict.
- Source: owner task fanin-841 (honeycomb-342). Test: `internal/sched/blocked_test.go`,
  `internal/sched/branchwork_test.go`. Mark: CHANGES (new).

**VF-58**
- Given: a worktree provisioned before skills moved beside it, holding `.claude/skills/<name>/` of an embedded skill
  (untracked, git-excluded), and a run spawned or resumed in it.
- Then: before the start `skills.RemoveLegacy` removes the copy when git does not track it and its only file is the
  embedded `SKILL.md`; a tracked or edited same-name skill stays and is logged. fanin's `/.claude/skills/<name>/` lines
  leave the repository's `info/exclude` once (the line of an edited, untracked copy stays); a second run changes
  nothing. An unreadable git answer is an error; the scheduler logs it and starts the run anyway.
- Source: owner task fanin-844 (honeycomb-341). Test: `internal/skills/legacy_test.go`,
  `internal/sched/verifyinit_test.go`. Mark: CHANGES (new).

**VF-59**
- Given: a run of a task labelled `verify-maintain`, its project's `verify_run.maintain.setup` (e.g. `npm ci`) set or
  not.
- Then: before the worker starts fanind creates a fresh `<runs dir>/<run id>/evidence/<n>` and puts it as
  `EVIDENCE_DIR` into the `env` of the run's Claude settings; it runs the setup through `sh -c` in the worktree, bounded
  by `setup_timeout`. An ordinary run gets neither. A directory that cannot be created, a failed setup, or a setup with
  no installer wired starts no worker and pauses the task as a `blocked` `env_broken` report naming the cause. The
  maintain prompt says `EVIDENCE_DIR` is set and to use no `VAR=value` prefix.
- Source: owner task fanin-1067 (honeycomb-verify-maintain-m13223916). Test: `internal/sched/maintainenv_test.go`,
  `internal/config/verifyrun_test.go`, `internal/verifymaintain/verifymaintain_test.go`. Mark: CHANGES (new).

**VF-60**
- Given: a head whose fanin verify run ended with a verdict, while the gate still reads no `fanin/verify` status for
  that head (the status has not landed on the forge yet).
- Then: the gate waits: one info line, no owner question, no nudge. It re-reads after `gate.RetryInterval` and merges
  once the status shows. A head no verify run was started for (no verifier, or a head fanin never verified) is not
  waited on and goes to the owner as before.
- Source: owner task fanin-1090. Test: `internal/sched/verify_test.go`. Mark: CHANGES (new).

**VF-61**
- Given: a project with `verify_run` whose `hosts` list starts with `local` and names worker hosts, and a task of it
  that runs on a worker host with a green PR head.
- Then: the verify run starts on the control host, in a detached worktree of the project's clone there (also with
  `host_paths`), on the head sha the gate read, fetched from origin; its `fanin/verify` status goes on that sha only.
  A head that cannot be fetched, a sha that is not in the clone after the fetch and a PR whose head moved are errors:
  no agent runs for a missing checkout, no status is posted and the gate holds. A failed run nudges the worker on its
  host with the findings as before; the evidence path in the nudge is named as being on the control host. A task on
  the control host and a project on the control host alone get the run and the nudge as before.
- Source: —. Test: `cmd/fanind/verifyrun_test.go`, `internal/verify/agent_test.go`, `internal/sched/verify_test.go`,
  `internal/sched/verify_hint_test.go`.
  Mark: CHANGES (new).

**VF-62**
- Given: a project with `verify_run` and worker hosts, and a new `verify-maintain` task.
- Then: the spread leaves every worker host out for it with the reason `verify_maintain` and places it on the control
  host, where its evidence directory is made and the verify run runs; an ordinary task of the project still goes to
  the host with the fewest workers.
- Source: —. Test: `internal/sched/place_spread_test.go`. Mark: CHANGES (new).

**VF-63**
- Given: a worktree whose commits above `origin/<base>` break the test-first order, none of them pushed, in a project
  on a GitHub forge.
- Then: `fanin_verify` is `fail` at step `test-first` with the reason and the advice to reorder, before any
  configured step, also for a project without steps. A test commit before the source change, docs only, or no
  commit above the base passes and the steps run; a broken order on a pushed branch passes with a warning logged; a
  history that cannot be read is an error with no outcome recorded. A project that is not on a GitHub forge, and a
  change of `review_skip_paths` only, pass (GD-14). The push hook and `fanin_push` run the check of GD-13 instead, and a run a
  drain refuses reads no history. The review and the check give the same fact for the same history: the push guard's
  per-commit exemption of a proved pure move (GD-16) does not pass a history here, also with `review_skip_paths` set
  that do not cover every changed file.
- Source: `internal/review/commitorder.go`, `internal/verify/testfirst.go`, `cmd/fanind/verifier.go`.
  Test: `internal/verify/testfirst_test.go`, `cmd/fanind/testfirst_wiring_test.go`,
  `internal/review/testfirst_test.go`, `internal/review/skiponly_test.go`. Mark: CHANGES (new).

**VF-64**
- Given: a `fanin_verify` tier of a run waiting for its host's lease, one running a heavy step, and one whose run kept a
  place after a `busy` answer, when the run ends (a final run state, or its task `post_merge`, `done`, `failed` or
  `canceled`).
- Then: on the next store commit the tier is cancelled: the wait gives up its place, the running step's process group is
  killed on its host by the id its wrapper wrote (read from `/proc`, with `ps` only where there is none; a step
  cancelled before it started never runs), the kept place is given up, and the lease goes to the next waiting run,
  which starts. The drain and `fanin deploy ready` no longer name
  the run, and a drain waiting only for it is ready. The call ends with `verify.ErrRunEnded` naming the reason and
  fanind logs `verify: canceled`; no outcome, pass or booked status comes from it. The watch keeps running after
  fanind's stop signal until the drain is over, so a run that ends during the drain has its tier cancelled too.
- Source: owner task fanin-1779. Test: `internal/verify/ends_test.go`, `internal/report/runended_test.go`,
  `internal/verify/stepkill_integration_test.go`, `cmd/fanind/verifier_test.go`. Mark: CHANGES (new).

**VF-65**
- Given: a live run's `fanin_verify` tier next to one of an ended run; a verify of `fanin_push` or the push hook; a
  store answer that cannot be read.
- Then: the live run keeps its tier and gets its result; the push paths' verify is never cancelled; an unreadable
  answer cancels nothing, is logged, and the tier finishes.
- Source: owner task fanin-1779. Test: `internal/verify/ends_test.go`. Mark: CHANGES (new).

**VF-66**
- Given: an ended run's running step whose process group cannot be killed on its host (also a refused signal); a
  watched step stopped by its `verify_timeout`.
- Then: the cause is logged (`verify: cannot end the step of an ended run`); the step runs on and the host's lease
  stays held until its command has returned, then goes to the next waiting run; the tier still ends cancelled, and its
  cancel marker is removed. A kill whose signal is refused while the group file is there fails. The timed-out step's
  group file is removed afterwards; a removal that fails is logged (`verify: cannot remove the group
  file of a stopped step`) and the answer stays the timeout.
- Source: owner task fanin-1779. Test: `internal/verify/ends_test.go`. Mark: CHANGES (new).

**VF-67**
- Given: a project with `verify_run` and a PR that changes a file of the verify skill's `features/` directory, while
  the feature map on its head does not parse or is invalid (for example 22 entries under `paths`, the limit is 20,
  or a duplicate name).
- Then: the review runs and ends not ready with fanind's own open must-fix blocker `fanind-feature-map-<digest of
  every feature file>`, which the ledger never demotes in any round (its rule quote), and whose summary
  names the file, the reason and the limit, also when the reviewer's comment is ready; the reviewer's own blockers
  stay, and an entry of that ID the reviewer wrote is replaced by fanind's. A follow-up comment carries fanind's
  blockers and the review's other open ones, so the worker gets it like every other blocker. The gate is red, no
  broken gate is counted and no stop hold is set; a review that fails every attempt still sets one (GH-20). First
  raised in round 2 after the owner accepted an owner-decision blocker, it stays open and must-fix: no success is
  posted and nothing merges. An acceptance of it covers only that state of the map; a different invalid map on a
  later head is a new open blocker, also with the same load error (the same file plus a broken `zz.md`, 22 other
  entries, or other content of the same length). An entry of that ID (or of `fanind-decision-spec`) the reviewer
  wrote before fanind raised it, as a follow-up or an owner decision the owner accepted, is kept as `review-<12 hex
  digits of its SHA-256>`, an ID that fits the blocker schema in the next review, and never holds back fanind's later
  blocker, which stands open and must-fix; an owner acceptance of the blocker fanind itself raised stays for the same
  map. Two entries of one ID in a review are merged field by field, in either order, so a renamed done or follow-up
  entry never closes an open must-fix and an entry without `in_fix_diff` never demotes an admitted must-fix or owner
  decision. A reviewer cannot close `fanind-decision-spec` while fanind finds a decision without its spec. The arbiter
  treats it, and `fanind-decision-spec`, like a critical blocker: a split never moves it into a
  follow-up task, and `arbiter: decide` never downgrades it.
- And: the verify run before the review ends `fail` without an agent, its reason the load error and its status
  failure `fail: invalid feature map`, so the worker is nudged and no stop hold is set; an invalid map the PR does not
  change, or an unreadable file list beside it, stays an error.
- Source: task fanin-1769, [review spec](../spec/review.md#an-invalid-feature-map-the-pr-changes-scenarios-vf-67).
  Test: `internal/review/featuremap_test.go`, `internal/sched/broken_gate_test.go`,
  `internal/verify/featuremap_invalid_test.go`, `internal/arbiter/arbiter_test.go`, `internal/sched/arbiter_test.go`,
  `internal/ledger/ledger_test.go`, `internal/sched/own_blocker_test.go`, `internal/review/decisions_test.go`.
  Mark: CHANGES (new).
