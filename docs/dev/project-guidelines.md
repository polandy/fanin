# Project guidelines: work that cheaper models can do well

Version 1, accepted by the owner on 2026-12-22. These are the rules for the projects fanin works on; fanin's
own coding rules are in [guidelines.md](guidelines.md). They are written for a project whose routine work is
done by coding agents on a model below the strongest tier. Each rule has: **what**, **why** (one line),
**check** (how it is enforced) and **cost**. `MUST` rules are the adoption bar; `OPT` rules pay off later. A rule
marked *assumption* has no measurement behind it yet.

The rules state the target. A check described as a script, a lint or a CI step is the project's to build when it
adopts the rule. A check or behaviour of the orchestrator that fanin does not have is marked **not built**, with who
checks it until then.

The one idea behind all of them: **a cheaper model is as good as what tells it "red" or "green"**. So a rule
a machine checks beats a rule in prose, a small task beats a careful one, and a decision taken before the
task starts beats one taken inside it.

## Terms

- **Orchestrator**: the system that queues tasks, starts workers, reads the gate and merges. **Worker**: one
  agent run on one task. **Planner**: a run on a strong model that writes task texts and opens no PR.
- **Gate**: the CI checks plus the review of a PR head. A **failed round** is a red gate verdict or a review
  that says "not ready" on a pushed head; a red local run is not a round.
- **Guard path**: a file that defines the gate (listed in G1). The orchestrator holds a PR that changes one
  until the owner agrees, unless the change only tightens (G1). fanin does so only for the files the project lists
  in `quality.guard_paths` (the default list is empty), and it recognises only some tightening changes; it holds
  the others too (G1).
- **Production file**: source code that ships; not a test, not generated, not vendored, not pure data
  (catalogues, fixtures).
- **Module**: one top-level folder of the code map (S3), or one package or crate.
- **Changed lines**: additions plus deletions of the whole PR, tests and docs included, lockfiles and
  generated files excluded.

## Evidence in one table

From 1,166 merged pull requests with a known diff size (27 days, two large projects and five small ones).
"Ready" is the share whose first review found no blocker. Limits: merged tasks only; the model was mostly
chosen by hand and the harder tasks went to the stronger one, so a comparison holds only within one size
class; the small tier has one measured case.

| Changed lines | Mid-tier model: ready, median tokens | Top-tier coding model: ready, median tokens |
|---|---|---|
| up to 50 | 83 % (n=171), 0.19M | too few cases (n=5) |
| 51 to 200 | 63 % (n=226), 0.43M | 84 % (n=32), 0.70M |
| 201 to 600 | 60 % (n=205), 0.79M | 84 % (n=83), 1.23M |
| over 600 | 56 % (n=118), 1.37M | 65 % (n=181), 2.83M |

- By files touched, mid-tier: 1 to 3 files 83 % ready, 4 to 8 files 68 %, 9 or more 55 %.
- By kind, up to 200 lines, mid-tier: tests 85 %, CI scripts 81 %, fixes 71 %, docs 69 %, features 50 %.
- 230 mid-tier tasks needed three or more fix rounds and used 42 % of that model's tokens.
- What reviews flagged most (422 reviewed tasks): docs or spec not in sync with the code (189 tasks), weak or
  missing failure-path tests (85), test-first order (57), a PR description that contradicts the diff (57),
  comment form (45), missing UI screenshots (33). Most of these are checkable by a script.

## 1. Project structure

| ID | Level | What | Why | Check | Cost |
|---|---|---|---|---|---|
| S1 | MUST | A production file has at most 400 lines (a new project starts at 300). Pure data files and vendored code are listed exceptions. | A model reads whole files; small files keep a task inside a few files. | A script in the CI command; the message names the file, its size and "split it along X". The exception list only shrinks. | A few splits at adoption; a chore now and then when a file reaches the limit. |
| S2 | MUST | Module boundaries are written down as import rules and a tool enforces them. Existing violations go into a baseline that only shrinks. | A wrong architecture guess is caught in seconds, not in review. | Import linter (dependency-cruiser, depguard, a crate graph check). The message names the allowed imports. | Half a day to write the rules; near zero afterwards. |
| S3 | MUST | One obvious place per kind of change: a **code map** (one line per top-level folder: what belongs there) and a **reference table** ("to add a route / a screen / a migration / a lint rule / a check script, copy this file and its test"). | Missing "pattern to copy" was a root cause in the PRs read; with a named reference, large changes merged with zero fix rounds. | A script checks that every top-level source folder is in the map and every path in the map exists. | One small task; the script keeps it from rotting. |
| S4 | MUST | Naming is predictable: the test of `x` sits next to it (`x.test`, `x_test`), one concept per file, the file name says the concept. No `util` or `common`. | A cheaper model guesses paths; wrong guesses cost tool calls and context. | Convention, plus the unused-export and boundary checks. | None. |
| S5 | OPT | Seams for everything nondeterministic or external (clock, randomness, processes, network, file writes) with one owner module each. | Makes S2 and the test rules checkable with a simple "forbidden call" lint. | Forbidden-call lint outside the owner module. | Low when the code already follows it. |
| S6 | OPT | A hot file that many tasks touch (a route table, a registry, a long spec) is split or generated. | Parallel tasks on one file caused repeated merge rounds. | Review; the count of conflict rounds in the stats. | One refactor per hot file. |

## 2. Agent instructions (CLAUDE.md / AGENTS.md)

| ID | Level | What | Why | Check | Cost |
|---|---|---|---|---|---|
| A1 | MUST | One instruction file at the root, at most 200 lines. `AGENTS.md` and `CLAUDE.md` are one file (a symlink), never two copies. | The vendor's guidance is "under 200 lines"; longer files lower adherence. Two copies drift. | A line-count check and "AGENTS.md is a symlink" in the CI command. | Minutes. |
| A2 | MUST | It contains, in this order: the commands (A3), the code map and reference table (S3) or a pointer to them, the non-negotiable rules (each with its check), where the docs are (D1), the guard rails (section 7). | The file is loaded into every session; it should hold what cannot be found by reading the code. | Review. | None. |
| A3 | MUST | It names exactly: the one command that mirrors CI (C1), the command for one test file, and the command that prints only the failures of a red CI run. | "Which command" was guessed and wrapped in shell one-liners that the harness refused. | Review; the commands exist as scripts. | None. |
| A4 | MUST | Leave out: anything a linter or formatter enforces, anything found by reading the code, history, long explanations, lists of every file. Put detail in a doc and keep a pointer. | Every line is paid for on every turn of every session. | Review; the line limit forces it. | None. |
| A5 | OPT | Rules for one part of the tree live in a nested instruction file or a path-scoped rule file there. | They load only when files in that part are touched. | Review. | Low. |
| A6 | OPT | Long procedures (review checklist, verify-in-browser, release) are skills, not instruction text. | A skill's body loads only when used. | Review. | Low. |
| A7 | OPT | A formatter runs as an edit hook. | Removes a whole class of red checks. | The hook config is in the repo. | Low. |

## 3. Docs and specs

| ID | Level | What | Why | Check | Cost |
|---|---|---|---|---|---|
| D1 | MUST | One index (`docs/dev/README.md`) lists every spec with one line. A spec is one file per feature or section, at most 12 KB. The task names the file and section. | A worker should open one doc, not the set. | A doc-size check; the index-covers-every-file check. | Splitting the largest docs once. |
| D2 | MUST | Acceptance criteria have stable IDs, and tests cite the ID. | Makes "which test proves this" and "is the spec in sync" checkable. | A script: every ID has a test, no test cites an unknown ID. | Moderate at adoption; low afterwards. |
| D3 | MUST | Docs duty by map: a file maps code paths to the docs that specify them; a PR that changes mapped code without its doc is red, unless the PR body carries the line `Docs-Exempt: <path prefix>: <reason>`. | "Docs not in sync" was the most frequent review finding. | The map script, locally and in CI. | Writing the map once; false positives need the exemption line. |
| D4 | MUST | Decisions live in specs and ADRs. A plan is deleted after the build. Only the current version of a document is kept. | A cheaper model treats every document it finds as current. | Review. | None. |
| D5 | OPT | A glossary; a check for banned synonyms in UI text and docs. | Stops wording drift that reviews otherwise catch. | Word-list script. | Low. |

## 4. Task texts

| ID | Level | What | Why | Check | Cost |
|---|---|---|---|---|---|
| T1 | MUST | A task for a cheaper model is **settled**: goal in one sentence; files to change (or path globs); the reference to copy (file path); acceptance checks as test names or criterion IDs, failure paths included; which docs change; every design decision taken ("design fixed"); recommended model with a reason. Template below. | The PRs that merged without a fix round had exactly this; the bad ones had "find the cause", "seems to", or a dependency on another open task. | Intake check of the orchestrator: a missing part refuses the task for a cheaper model. **Partly built:** fanin's [thin-task check](spec/intake.md#thin-task-check-scenarios-in-14-to-in-18) finds missing `allowed_paths`, a short text and no mention of tests, docs or "Recommended model", for every model; the caller can accept the findings unless `intake.strict` is set, and tasks from webhooks, cron and approved plans are not checked. It does not check the goal, the reference or the fixed design: until then the planner does, before queueing. | Planning time, on a stronger model. This is where the strong model's tokens go. |
| T2 | MUST | Size limit: planned for at most 8 files and 400 changed lines, and one concern (its title needs no "and"). Larger work is cut into a chain by the planner. A worker whose diff passes 600 changed lines while work is still missing stops and reports `blocked` (reason `needs_decision`) with a proposed split; finished work with green checks is reported as `done_pr` with a `## Size` section in the PR description. | Smaller is better for the cheaper model: its first-review-ready share falls from 83 % (up to 50 lines) to 60 to 63 % (51 to 600) and 56 % (over 600), and from 83 % (1 to 3 files) to 55 % (9 or more). The stronger model holds 84 % up to 600 lines and drops to 65 % above. Tokens per PR rise with every size class. | Intake check on the path list; the stats by diff size. **Not built:** fanin checks no size at intake, its plan prompt asks for at most 400 lines but 15 files (a soft cap, [PL-5](spec/plan.md#soft-size-cap-pl-5)), and its stats split by the task's size label (S, M, L), not by diff size. Until then the planner checks the limit, and the task text or the project's `instructions` tell the worker about the 600-line stop. | More, smaller PRs. |
| T3 | MUST | A task is **unfit for a cheaper model** when any of these holds: the cause is unknown (flaky test, "red outside the diff", a bug nobody reproduced); it needs a design or UI decision; it changes concurrency, a scheduler, a data migration, security or a public contract; it loosens or rewrites a guard (section 7); it depends on another open PR; its only proof is a check the worker cannot run. | These are the cases where the cheaper model burned the most rounds. | The routing table (section 6) and the intake check. **Not built:** intake does not recognise these cases; until then the planner checks them before queueing. | None. |
| T4 | MUST | Workers never ask about a routine choice and never widen their own scope ([ADR-0018](adr/0018-automatic-owner-answers-and-workers-never-ask.md)). A design, UI, wording or scope-detail choice the task left open is decided by the worker with its own recommendation, recorded with `fanin_decide` and named in the PR; a weighty one (it contradicts the task or its spec, or changes a public contract) is marked `important`. The worker asks with `fanin_ask` only for the owner-only classes (`secret`, `delete`, `release`, `deploy`, `irreversible`) and, as a scope question, for a file outside `allowed_paths`; that file is never a blocker. A blocker ends the run with a one-line reason in the worker's report: an owner-only question came back without an answer and the work cannot go on, a credential is missing, the environment is broken, a check is red for a cause outside the diff, or the size limit (T2) is passed with work still missing (reason `needs_decision`; `fanin_report` has none for size); finished, green work over the limit is a PR with a `## Size` note, not a blocker. | A question parks the task and loses the prompt cache. | `fanin_ask` refuses any other question; the review compares the recorded decisions with the PR's "Decisions (self)" section. The size stop is **not built** (T2). | Occasional re-plan. |
| T5 | OPT | UI work starts from an approved mockup that is in the repo and named in the task. | A binding mockup let a 900-line UI change merge with zero fix rounds. | Review against the mockup. | The mockup round. |

Task template:

```text
<type>(<area>): <what changes, as the PR title>

Goal: <one sentence, the observable result>
Files: <paths or globs the change may touch; tests and docs included>
Reference: <file to copy the pattern from, and its test>
Design (fixed): <every decision already taken; names, signatures, messages>
Acceptance:
- <test file>: <case name> (<criterion ID>)
- failure path: <case name>
- <the CI command> is green
Docs: <doc file and section to update, or "none: <reason>">
Out of scope: <what not to touch>
Recommended model: <haiku | sonnet | opus | fable>: <reason from section 6>
```

The `Files:` line does not set the task's scope. Pass the same paths with `fanin task add --allow` (once per path);
without them intake's thin-task check (T1) reports `no_allowed_paths`, unless the project sets `default_allowed_paths`.

## 5. The CI gate

| ID | Level | What | Why | Check | Cost |
|---|---|---|---|---|---|
| C1 | MUST | **One local command is the CI.** It is a script with a fixed name, needs no arguments, prints one `ok`/`FAIL` line per step, prints the output of a failing step in full and nothing else, exits non-zero on any failure, and lists what only CI runs. CI calls the same script. | Cheaper models read "green" from text, hide exit codes behind pipes and lose long runs to tool timeouts. | CI runs the script itself, so they cannot differ. | One script. |
| C2 | MUST | Order: fast first. Format, static checks (sizes, boundaries, docs duty, IDs), lint, typecheck, build, then unit tests; slow suites last or in CI only. | The most common red should show in seconds. | The script. | None. |
| C3 | MUST | Time budget: the local command at most 5 minutes; the whole PR gate at most 10 minutes wall clock. Every CI job has a timeout of about three times its slowest run. | Every fix round pays the whole loop. The project with a 12-minute end-to-end stage had 1.4 to 3.5 times the fix rounds of the one without, at the same diff size (one project against one; the gate is not their only difference). | A timing notice in the CI summary (never a failure, and not a lint warning in the sense of C5) when a step passes 75 % of its budget. | Sharding and caching work; the largest single cost in this list. |
| C4 | MUST | **Every failure message says how to fix it**: what is wrong, the right way, where the rule is explained. Custom lint messages are built by one helper that rejects an incomplete message. | A message that only states the problem starts a search. | A test of the helper; review of new check scripts. | A sentence per check. |
| C5 | MUST | Zero warnings. A rule is an error or it is off; existing findings go into a suppression baseline that only shrinks. | One real error was hidden among thousands of warnings. | The lint config; a baseline-size ratchet. | A baseline file. |
| C6 | MUST | A rule that reviews flagged in three or more tasks becomes a check. Usual candidates, where the project has the rule: test-first commit order, docs duty (D3), PR title and body form, comment length, a screenshot section for a PR that changes UI files. A rule that cannot be checked goes on a short "judgement" list for the reviewer. | The same findings came back hundreds of times as prose. | One script per rule in C1; the orchestrator proposes the next ones: with a `quality` block, fanin opens a check task for a review finding that a check can hold after `quality.promote_after` hits (default 2; set 3 to match this rule). | A small script each. |
| C7 | MUST | Tests are deterministic: no sleep, no wall clock, no network, fixed seeds; an absence assertion has a positive signal before it. A red check is never re-run to green; the cause is fixed. | A flake costs a cheaper model the most rounds of anything measured. | Forbidden-call lint in tests; an absence check; a stress script to prove a flake fix. | Seams (S5). |
| C8 | MUST | A UI or rendering change has a check the worker can run for one case (a browser test or one end-to-end case in the pinned image), or CI returns the failing assertion with a screenshot. Never a test that reads source text. | Without ground truth all models guessed, and wrote tests that pass for a wrong result. | A lint rule against reading source files in tests; the single-case command in A3. | The largest cost for UI projects. |
| C9 | OPT | Coverage of the diff: changed production lines are covered, reported per PR; per-package floors that only rise for safety-critical code. No global percentage. | Catches "wiring untested"; a global gate invites filler tests. | A diff-coverage step. | Minutes of CI. |
| C10 | OPT | Mutation tests: nightly or on demand, for safety-critical modules only. Not in the PR gate. | Measured at 6 to 12 minutes per run; too slow for a fix loop. | A scheduled job with a floor. | CI minutes. |
| C11 | OPT | A dependency and pin check; a private-data check; a workflow lint. | Cheap guards against classes of mistakes a cheaper model does not see. | Scripts in C1. | Low. |

## 6. Model choice

Decide by the **first** row that matches, top to bottom. "Settled" means the task text meets T1 and T2.
The planner applies the table and sets the model on the task. **Not built:** fanin does not route by it;
`model_rules` choose a model only by task shape, label, path or `--upgrade`.

| # | Task | Model |
|---|---|---|
| 1 | Loosens a guard (section 7) | nobody without the owner's go |
| 2 | Not settled, or planned above the size limit | not queued: back to the planner |
| 3 | Planning, cutting work into tasks, concepts, ADRs, architecture, analysis | fable (opt-in: only an explicit `--model fable` on the task selects it; config refuses it in `roles.planner.model`, `model_rules` and `worker_model`, MC-7) |
| 4 | Cause unknown: flaky test, red outside the diff, unreproduced bug | opus |
| 5 | Changes a data migration, security, concurrency, a scheduler core or a public contract; or rewrites the gate (a CI workflow, the structure of the CI command) | opus |
| 6 | Touches more than one module in production files, or is a feature that is not a slice of an approved spec or mockup | opus |
| 7 | Docs-only or text-only change, or a mechanical edit with a machine check: up to 3 files and 30 lines | haiku (*assumption*: one measured case; run as a trial) |
| 8 | Everything else that is settled: tests for existing behaviour, a new check script and its step in the CI command (fanin may hold the PR for the owner's go, G1), a fix with a known cause, docs, a mechanical refactor guarded by tests, a feature slice | sonnet, with escalation on (`model_rules.upgrade: opus`) |
| 9 | Read-only helper inside a run (search; run the CI command and report the failures) | haiku subagent |

Examples: a new check wired into the CI command is row 8: it tightens, but when the CI command is a guarded script or
Makefile, fanin still holds the PR for the owner's go (G1). A settled 250-line fix with a known cause in one module is
row 8. A settled 120-line runbook rewrite is row 8 (over the row 7 limit).

- **Escalation (target, not built).** After the second failed round on one task, the orchestrator continues the
  task on the next model up (haiku, sonnet, opus), never down, and records why. A task that was escalated to opus
  goes back to the planner after one failed round there. A task that starts on opus (rows 4 to 6) has no next model:
  it goes back to the planner after its second failed round. *Why:* of 393 mid-tier tasks that reached two fix
  rounds, 230 went on to three or more, and those used 42 % of the tokens.
- **Escalation today.** fanin has two separate paths, and neither returns a task to a planner:
  - *CI or conflict red:* after two fix rounds of a run, the next such red starts one diagnosis run on
    `model_rules.upgrade`, once per task; later runs take the task's stored model again, a step down
    ([AW-39](spec/sched-gate.md)). A CI red with the same cause twice in a row starts it earlier. There is no
    diagnosis run without an upgrade model, when it is the task's own model, for an opencode worker, or when
    `budgets.max_runs_per_task` is used up.
  - *Review not ready:* two review rounds without progress, or the sixth round with a blocker open, go to the
    arbiter: first a fresh worker (on the upgrade model where it fits), then a split or the owner
    ([OC-31 to OC-37](spec/review.md#the-arbiter-and-the-escalation-ladder-scenarios-oc-31-to-oc-37)).

  Until the target is built, set `model_rules.upgrade: opus`; whoever queued the task sends it back to the planner
  when it reaches the limit above.
- **Review.** A fresh agent that did not write the change reviews every green head. Its model is at least
  opus-class and never below the author's. A cheaper author gets the same checklist and the same bar.
  fanin's default breaks this rule: `review_model` is `sonnet`, so set `review_model: opus` (or
  `roles.reviewer.model`, which wins). Nothing compares the reviewer's model with the author's; for a PR
  written on fable the planner checks that by hand. fanin reviews GitHub projects only; it starts no review for a PR whose
  files all match `review_skip_paths` (default none), and it can carry a review over a pure base merge
  ([ADR-0002](adr/0002-carry-review-over-base-merge.md)). *Assumption* for the model level: reviewer quality by
  model was not measured. The cost is small: a review took about 50k billable tokens (6 measured), a median task
  0.6M.
- **Measure.** Per model and size class: tasks, first review ready, fix rounds, tokens per merge. fanin's stats
  split first review ready, runs per merge and tokens per merge by model or by size label; the combination, the
  diff-size classes and fix rounds per model are **not built**, so the evidence table is made by hand. Move a
  task class to a cheaper model only when, on at least 30 cases, its first-review-ready share is within 5
  points and its fix rounds within 0.3 of the stronger model's.
- Prices move; at the vendor's list prices on 2026-12-22 the mid tier costs half of opus per input and output
  token. For prompts up to 100k tokens the small tier costs a twentieth of the mid tier for input and output, and a
  tenth for cache reads.

## 7. Guard rails

A cheaper model (and any worker without the owner's explicit go) never decides or changes the following. The
planner settles G4 and G5 before the task is queued; a gap found during the run follows T4.

| ID | What | Check |
|---|---|---|
| G1 | The gate itself: CI workflows, the CI command, lint and type configs, coverage floors, size limits, baselines and suppression lists, branch protection. A task may **tighten**: add a check or a step, raise a severity, lower a limit, shrink a baseline. Anything that removes, weakens, skips or exempts is the owner's. | `quality.guard_paths` (default none: the project lists its files): a diff that loosens one needs the owner's go. Of the tightening changes fanin passes only those it recognises ([QL-6](spec/quality.md)): an added one-line workflow step (such as `- run: <command>`), a number moved the strict way, a rule set to `enabled: true`, a removed exception, a suppression list (`*suppressions.json`) that only loses entries or lowers counts. Any other change to a guarded file, comments aside, waits for the owner's go even when it tightens, such as a step added to a script or Makefile, or a raised severity; recognising those is **not built**. Not `gate.owner_paths_file`, which holds every change to its paths, a recognised tightening one too. Branch protection is a forge setting, not a file: only the owner has the rights. Ratchet scripts. |
| G2 | Secrets, credentials, tokens, anything that deploys or touches production data. | Path and command deny rules of the harness, set by the project: fanin's built-in deny list covers merges, force pushes, pushes to `main` or `master`, changelogs and lockfiles, not secrets or deploys. Write them as `permissions.deny` or `permissions.ask` in the repository's `.claude/settings.json`: they bind Claude workers and plan, pick and triage runs, those against another endpoint too ([MC-23](spec/config.md#launch-of-an-endpoint-kind-mc-18-mc-21-to-mc-25)), where a repository hook does not run. A worker asks with class `secret` or `deploy` (T4). |
| G3 | Data deletion, schema or file-format changes without a migration, releases, version bumps. | `gate.owner_paths_file` for the schema and version files (`quality.guard_paths` stops only a loosening); a migration check in the project's CI. fanin holds a release PR, told by its head branch, for the owner's go. A worker asks with class `delete` or `release` (T4). |
| G4 | New dependencies, new modules (a new top-level folder, package or crate; a new file is not one), new public contracts. | A dependency list with a rationale per entry; the boundary rules (S2). |
| G5 | Architecture and product decisions: anything that would need an ADR, a UI decision without a mockup, a change of what a documented rule requires (adding its check is not one). | The task says "design fixed". A decision the task left open does not end the run: the worker takes its own recommendation and records it, marked `important` when it is weighty (T4, ADR-0018). The owner reads it after the fact; nothing holds the PR for it. |
| G6 | Its own scope and its own verdict: no widening of allowed paths, no skipping, retrying or loosening a test to get green, no self-review. | Scope gate (`fanin/scope`); review by a fresh agent; C7. fanind, not the worker, may add up to 10 exact files per task by its own rule (`scope_auto_widen`, default on); anything else is the owner's scope question. |

## Adoption

1. Record the guideline version the project follows, and any waived rule with its reason, in
   `.fanin/guidelines.yaml` of the project (`version: 1`, `waived: [<rule ID>]` with a comment per entry).
   The text of this file is never copied into a project. **Not built:** nothing reads the file yet, so a new version
   does not show up by itself. Until then whoever changes this document compares the version in each project's file
   and queues the gaps.
2. Close the MUST gaps in this order: C1, C2, C4, C5 (feedback), then S1 to S3 and A1 to A4 (orientation),
   then D3 and C6 (review rules as checks), then C3 and C8 (speed and rendering).
3. Route by section 6 and measure before and after on the same task classes.
