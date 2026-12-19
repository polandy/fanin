# Input modules

Status: designed, nothing built yet. Slice 0 (this document, [ADR-0011](../adr/0011-input-modules.md) and the
scenarios [IM](../scenarios/IM-input-modules.md) and [VB](../scenarios/VB-deps-module.md)) is docs only. The slices of the
[slice plan](#slice-plan) ship the code; a scenario becomes active with the slice that tests it.

## Idea

A module is an observer, not a second scheduler. It reads a source (open PRs, workflow runs, advisories), decides in a
pure function what each item becomes and hands the result to seams that exist: `intake.Enqueue(TaskRequest)` for
tasks, `forge.EnableAutoMerge` for merges, notify for the owner. Admission, slots, PR limits, budgets, gate and merge
lock stay with the scheduler, so a module never starts more agents than the scheduler admits. Every item is in work
once across restarts by deterministic IDs.

## Interface

A module has four parts; only one reads the outside, only one writes it.

- **Source:** what is observed. Always the full current state, never a delta, so a missed round or a restart is
  harmless.
- **Observe:** `Observe(ctx, project, forge) ([]Item, error)`. An item has a stable `Key` (`pr:464`,
  `run:nightly:2026-12-03`), a `Version` (head SHA, run ID; a new version is a new evaluation) and `Facts` (author,
  title, checks, mergeable, base state, semver class). An unreadable source is an error, never an empty list.
- **Decide:** `Decide(item, prev, ok, policy, now) Action`. Pure: same input, same output, no clock, no I/O. `prev` is
  the stored `ItemState` (`ok=false`: never seen).
- **Action:** one of `None`, `Task(TaskRequest)`, `AutoMerge`, `Comment`, `Collect(bucket)`, `Owner(question)`. The
  module runner executes it, not the module. `Reason` becomes the event detail.

The runner (one per module and project) lives in the intake loop list of `cmd/fanind`, under `loops.Go` (a panic stops fanind, FP-17) with the
injected clock: timer `module:<name>` due → Observe → per item Decide → execute the action → write `module_items` →
re-arm the timer.

Poll and webhook are not alternatives. The poll is the guarantee; a webhook event (`pull_request`, `check_suite`)
only sets the module's timer to now. No second code path derives items from a webhook body, so a module also works
without incoming webhooks.

## Configuration

Modules are declared in `triggers.yaml` next to `webhooks`, `cron` and `release` (same schema file, same reference
checks, an example under `config/examples`):

```yaml
modules:
  deps:
    kind: deps
    every: 10m
```

Policy lives in the project file under `modules.<name>` with defaults in the schema and in `defaults:` of
`fanin.yaml`. Unknown keys are an error as everywhere. A module without `enabled: true` in the project does nothing;
nothing switches on implicitly.

```yaml
defaults:
  modules:
    deps:
      enabled: false
      authors: {github: [app/dependabot], gitea: [renovate]}
      semver_auto: [patch, minor]
      majors: task                # task | owner | ignore
      green: forge                # forge | self (Gitea: self)
      max_open: 5
      max_fix_open: 1
      max_tasks_per_day: 3
      infra_checks: []            # job globs whose cancel/timeout is always infra
      post_merge_hook: skip       # skip | run (run forces green: self)
      budget: {max_runs_per_task: 1, fix_rounds_per_run: 1, max_tokens_per_run: 150000}
      model_rules:
        labels: {deps-fix: <cheap model>, deps-major: <strong model>}
```

A project overrides per key (for example `enabled: true`, `infra_checks: ["e2e (*)"]`, `semver_auto: [patch]`).

## Limits and the scheduler

- Modules only enqueue. Whether and when a task runs stays with dispatch: `max_parallel`,
  `max_active_prs`/`max_parked_prs`, the fix lane, dispatch holds, pauses. A module task with branch and PR counts as
  that PR and takes no second slot (CH-7).
- Per module and project on top: `max_tasks_open` (default 1 for fix agents), `max_tasks_per_day` (default 3), one
  attempt per item version. At its limit the module collects and reports once instead of waiting.
- Module tasks are priority normal, never high. The exception is a fix that resolves a CI hold: it runs in the
  existing fix lane.
- Module tasks carry labels (`deps`, `deps-fix`, `deps-major`, `nightly`) that `model_rules.labels` evaluates. The
  default for fix agents is the project's cheap model; a strong model only by rule (majors).
- Every action writes a `module_action` event with module, item, version and reason. `fanin status` shows per module
  the last round, open items and the day's budget. `fanin module pause|resume <name> [--project P]` is the kill
  switch; a pause stops actions and keeps items.

## State over restarts

- **Timer `module:<name>`:** one row per module and project, the cron pattern: armed at start and after each round,
  disarm and re-arm in one transaction. A round that died with the daemon is repeated; Observe reads in full and
  Decide is pure, so the repeat is idempotent. A read error arms a retry in one minute and counts an adapter error;
  three in a row pause the module for the project and report once (fail closed).
- **Table `module_items`** (next free migration at slice 1): `project, module, key, version, state, task_id,
  attempts, bucket, first_seen, updated_at`, primary key `(project, module, key)`. It records which version of an
  item was evaluated, which task hangs on it and how often it was tried. An item that leaves the source (PR merged or
  closed) becomes `gone` and is purged after 30 days. Needed for items without a task (green, forge merges).
- **Task dedup** stays the deterministic ID: `<project>-deps-<pr>` (fix agent), `<project>-deps-major-<pr>` (major),
  `<project>-deps-infra-<job>-<week>` (collect task). A second attempt on a new head is a new revision of the same
  task, not a new task.

## Module `deps`: bot PRs

### Detection

Observe lists the open PRs of the project repo (`forge.ListOpen` extended by author, labels, draft, mergeable status
and body) and keeps those a bot opened: author `app/dependabot` or branch prefix `dependabot/` on GitHub; author
`renovate` or prefix `renovate/` on Gitea. The lists are configurable per forge kind (`authors`). Everything else is
no item of this module.

The semver class comes from title and body: Dependabot writes "Bumps x from a to b" per package, also in group PRs. A
group with a major is major. Unparsable is `unknown` and treated as major (fail closed). Patch and minor are
auto-eligible; a project may narrow that (`semver_auto: [patch]`).

### Green path

- **GitHub (default `green: forge`):** on a green or still running patch/minor PR the module calls `EnableAutoMerge`
  with the head SHA (`--match-head-commit`); the item is `armed` until MERGED, and fanind only observes. If the bot
  rebases the PR the auto-merge lapses and the next round sets it again. No task, no agent, no merge lock.
- **Prerequisites:** `allow_auto_merge` on, a ruleset with a required check. The module checks them and `fanin
  doctor` reports "repo allows no auto-merge" or "ruleset has no required check". Missing means no action; the module
  never falls back to `self` silently, because that would be a second policy. The owner chooses `green: self`
  explicitly, and then the existing merge path runs (`Merger.Merge`, lock, `--match-head-commit`).
- **`fanin/review`:** where the status is required, the module posts it for a pure bump with a policy verdict. After
  a fix agent has committed to the bot branch the PR gets the real headless review (ADR-0011, decision 5).
- **Post-merge hook:** a project with one uses `green: self` (`post_merge_hook: run` forces it), so the hook runs
  under the project lock. Forge merges run no hook.
- **Gitea (default `green: self`):** Gitea's merge-when-checks-succeed did not merge in practice. fanind merges after
  its own gate: the CI mirror (verify stage) on the PR head, then squash under the project lock. This needs a
  merge-only path: an item without a worker run that lands directly in `gating` (slice 8). Rebase goes through
  Renovate's checkbox in the PR body or the update-branch API. The NixOS config repo stays owner-only: a finding, no
  bot merge.
- **Squash title:** Dependabot titles start with `build(deps):` or "Bump"; `build` is not in `forge.CommitTypes` and
  stays out. Forge auto-merge uses the repo's squash default (PR title); a self-merge normalises to
  `chore(deps): <title without prefix>`.

### Red path: cheap before expensive

1. Wait until all required checks are complete. Pending is no verdict. Non-required checks that hang are bounded by
   the advisory wait of fanin-288; the module takes the same rule.
2. Read the base state (BaseCI, as for MG-8). A red base head means the PR is not the problem: no agent, the item
   waits; the CI hold and fanin-256/212 heal main.
3. Behind the base or DIRTY: exactly one `@dependabot rebase` comment (Renovate: the checkbox, or update-branch).
   fanind never pushes to a bot branch, because the bot stops maintaining the PR afterwards. The new head is a new
   item version; the comment counts as the attempt.
4. Classify the cause from check states and the log digest (`internal/digest`):
   - `cancelled` or `timed_out` on a job: **infra**. The item joins bucket `infra:<job>`; per bucket and week one
     analysis task ("job X was cancelled in N PRs; find the cause, do not just raise the timeout"), and one comment on
     the PR. An existing task with the same bucket takes the item instead of a new task.
   - The same job is red on the base head: **stale**, not the bump. No agent.
   - A required check never started: **missing** (flake.lock PRs without CI). No agent; one repo-fix task per
     workflow and week, collected like infra.
   - A job `failure` that is green on the base: **bump breaks code**. Only here an agent spawns.
5. One fix agent per PR, patch/minor only.

No step re-runs CI. A flake shows as the same job red in several PRs or on the base and lands in the infra bucket.

### Fix agent

- `TaskRequest{ID: <project>-deps-<pr>, Task: <prompt>, Branch: <bot branch>, PR: n, Labels: [deps, deps-fix],
  Priority: normal}`. With branch and PR the worker adopts the branch (SP-17), opens no second PR and reports
  `done_pr` with the same number.
- **Prompt:** package, old and new version, the failing job, the log digest, the diff of the bump; do not revert the
  version, do not re-run CI, stop with `blocked` (class, package, what is needed, whether an ignore rule is
  advisable) for a design decision or more than a handful of files. Template below.
- **Budget:** `max_runs_per_task: 1`, `fix_rounds_per_run: 1`, `max_tokens_per_run: 150000` through a module budget
  profile that overrides the project budget for these tasks. An agent that exhausts it ends with a finding, not a
  second run.
- **Scope:** no hard `allowed_paths` (a fix can lie anywhere), but as prompt rule and gate rule: no change to
  `dependabot.yml` or `renovate.json`, none to secrets; workflow files only when the bump is an Actions bump.
- **Model:** `deps-fix` through `model_rules.labels`, the cheap model by default.
- **Outcome:** fix pushed → PR hygiene (no push onto the base, see below) → scope → gate → green → forge merges. No fix
  → task `needs_owner` with the finding; the PR stays open; the item is `exhausted` and is evaluated again only on a
  new head. The owner sees it in the daily digest, not as a single question.

After the agent's push Dependabot stops rebasing the PR; from then on the task owns it and normal PR hygiene keeps it
current. If a group PR disappears (Dependabot re-cut it), the item is `gone` and the task is cancelled (the existing
"closed outside" logic).

PR hygiene treats module tasks (label `deps`) differently: `@dependabot rebase` comment instead of a push of the base,
and squash title `chore(deps): …`.

```text
This task continues branch `{{BRANCH}}`, whose PR is #{{PR}}, opened by a dependency bot.
The bump: {{PACKAGE}} {{FROM}} -> {{TO}} ({{ECOSYSTEM}}, {{SEMVER}}).
The failing required job: {{JOB}}. The same job is green on `{{BASE}}` at {{BASE_SHA}}.
Failure digest:
{{DIGEST}}

Find out why this bump breaks that job and fix the cause in code, tests or build config.
Rules:
- Do not revert or pin the version back. Do not edit dependabot.yml, renovate.json, secrets or
  workflow files (unless the bump itself is a workflow action bump).
- Never re-run CI to see whether it passes; a fix is a commit.
- If the fix needs a design decision, or more than a handful of files, stop and report
  `blocked` with: cause class, package, what would be needed, and whether an ignore rule is advisable.
- Open no second PR; push to this branch and report `done_pr` with #{{PR}}.
```

### Majors

A major, a group with a major, or `unknown` is never auto-merged and never gets the small fix agent. The module
queues `<project>-deps-major-<pr>` with label `deps-major`: read the changelog and breaking changes, migrate, adapt
the tests, finish the PR on the bot branch. Policy `majors: task` (default), `owner` (a digest question only) or
`ignore`. The merge needs the owner's go: no auto-merge is set, and `merge.policy` evaluates a task with label
`deps-major` as `go` (extends MG-12). At most one major task per project at a time. Dependabot ignores for majors the
owner does not want stay repo configuration; the module may suggest one in its finding after repeated failures but
never changes it.

### Limits per project

| Limit | Default | Why |
|---|---|---|
| `max_open` bot PRs evaluated | 5 | Dependabot's `open-pull-requests-limit`; above it the module reports "check repo config" |
| `max_fix_open` fix agents at once | 1 | two bump fixes in one repo fight over the lock files |
| `max_tasks_per_day` (fix + major) | 3 | day budget against a bump wave |
| attempts per item version | 1 | a new head is a new chance, the same head never twice |
| rebase comments per item | 1 | else ping-pong with the bot |
| poll interval | 10 min | latency is not critical with forge auto-merge; a webhook shortens it |

### Relation to existing tasks

- fanin-274 and its clones stay, repo side (groups, ecosystems, `allow_auto_merge`, a required check). The module is
  fanind's side of the same rule. JIT-Pack's merge workflow may stay until the module runs there.
- fanin-189 (auto-merge as default for all fanin PRs) is anticipated for bot PRs, not replaced. Slice 4 closes AP-32b
  (forge auto-merge and waiting for MERGED), which fanin-189 reuses.
- fanin-256 and fanin-212 (red main heals, no re-hold of the same head) are the prerequisite and neighbour. The
  module spawns nothing on a red base.
- fanin-261 (liveness invariant) is untouched; skip reasons get the class `module-limit`.
- fanin-288 (advisory wait) is a prerequisite: a hung non-required check would otherwise hold every bot PR pending.
- glissando-40 (aggregator job "CI gate") is the repo prerequisite for forge auto-merge in repos with a shard matrix.

## Other module candidates

Ranked by value (waiting time saved, owner answers, risk) and effort; all use the same interface and need no new
scheduler logic.

| Rank | Module | Source → action | Value | Effort |
|---|---|---|---|---|
| 1 | `deps` | bot PRs → auto-merge / fix agent / major task / collect | high | medium |
| 2 | `release` | release-please PRs → daily merge window; owner go only for deploy repos | high | small, uses slices 4 and 8 |
| 3 | `base-ci` | red base head → one fix task and hold, dedup per head SHA | high | small: exists as MG-8, moves onto items and buckets |
| 4 | `nightly` | red workflow runs on the base → one analysis task per workflow and day, with digest | medium | small |
| 5 | `advisories` | open alerts (Dependabot, govulncheck, CodeQL) → one collect task per project and week; high/critical at once | medium | medium, noisy |
| 6 | `issues` | labelled issues → poll variant of IN-2 | low | small |
| 7 | `stale` | open PRs without a task for N days → digest line, no agent | low | small |

Order: deps → release → base-ci → nightly. Advisories only when deps runs; issues and stale on demand.

## Risks and guard rails

- **Runaway spawning:** a red base never spawns; one fix per project at a time; three tasks per day; one attempt per
  head; scheduler limits on top. At the limit the module collects and reports once. `fanin module pause` stops all.
- **Cost:** 150k tokens and a cheap model per fix agent; majors on a strong model, one per project. The day limit
  bounds the worst case at three tasks per project and day; metrics `fanin_module_tokens_total`.
- **Noisy sources:** classify before acting, buckets instead of single tasks, compare with the base. Three failed
  reads in a row pause the module and report.
- **Owner load:** no question per item; a daily digest per project (merged, fixed, collected, exhausted, blocked) via
  notify. Questions only for a major merge, exhausted fix attempts and a missing repo prerequisite.
- **False green:** patch/minor only; a group with a major is major; unknown is major; Dependabot ignores stay in
  force; the post-merge hook stays active where a project has one; forge auto-merge only with a required check.
- **Bot-branch semantics:** a push onto a bot branch ends bot maintenance and `build` is no squash type. Both are
  tested in slices 5 and 6.
- **Owner-only:** release PRs of deploy repos and the NixOS config repo; major merges; loosening guard paths, quality
  blocks or rulesets; the dependency policy; workflow and secret files (unless an Actions bump); enabling a module and
  raising its limits.

## Slice plan

Each slice is its own fanind task and PR, test first, scenario IDs in the test names, no access to a real forge (the
`gh` fake and the Gitea fake server). Every slice is inert behind `enabled: false`. A scenario leaves
`scripts/scenario-open.txt` in the slice that tests it.

| # | Slice | Goal | Tests |
|---|---|---|---|
| 0 | Docs | ADR-0011, this spec, scenarios IM and VB as text, decisions recorded | `make ci` only |
| 1 | Module core | `internal/module` interface, runner in the `cmd/fanind` intake loops, timer `module:<name>`, migration `module_items`, config `modules.<name>` in the schema, pause switch, event `module_action` | IM-1 timer survives restart, fires once; IM-2 observe error → retry, 3× pause and report; IM-3 action runs exactly once (crash between action and write); IM-4 unknown config key is an error; IM-5 pause stops actions, items stay |
| 2 | Forge reads | `ListOpen` returns author, labels, draft, mergeable, body (gh fields, Gitea REST); `PostComment` in the interface; redaction covers comments | table tests of both clients; unreadable → `ErrUnreadable`, never an empty list |
| 3 | deps: detect and classify, dry run | bot detection, semver class, cause classification (infra/stale/missing/code) as pure functions; `dry_run: true` writes only items and events; `fanin module status` | VB-1 semver class from real Dependabot bodies; VB-2 cancelled/timed_out → infra; VB-3 job red on base → stale; VB-4 required check missing → missing; VB-5 dry run acts on nothing |
| 4 | Green path GitHub | auto-merge with head SHA, item `armed`, wait for MERGED, policy status `fanin/review` for bot PRs where required, doctor checks `allow_auto_merge` and required check | VB-6 auto-merge set and set again after a head change; VB-7 repo without auto-merge → doctor finding, no action; e2e with the `gh` fake: green → MERGED → item gone |
| 5 | Red path, cheap steps | red base → wait; behind/DIRTY → one rebase comment; infra/missing → bucket with one collect task per week, attach to an existing task of the same bucket; hygiene never pushes onto bot branches | VB-8 red base → no task, event names the reason; VB-9 exactly one rebase comment per head; VB-10 three PRs with the same cancelled job → one collect task; PH-5 hygiene on label `deps`: no push |
| 6 | Fix agent | class "bump breaks code" → one task with branch and PR, prompt template `deps-fix`, module budget profile, label `deps-fix`; squash title `chore(deps): …`; no CI re-run (a push without a diff against the head is a fail) | VB-11 one fix per project, a second PR waits; VB-12 exhausted → `needs_owner` with the finding, the same head never twice; SP-21 worker adopts a bot branch and reports the same PR number |
| 7 | Majors | major/unknown → task `deps-major`, no auto-merge, merge only on go, at most one per project | VB-13 group with a major is major; VB-14 merge waits for go despite `merge.policy: auto`; VB-15 second major waits |
| 8 | Gitea and merge-only | Renovate detection, update-branch instead of comment, `green: self`: an item without a run lands in `gating` with CI mirror on the PR head and squash under the lock | GT-11 green Gitea bot PR → fanind merges after verify; GT-12 no CI and red verify → no merge, finding |
| 9 | Digest and metrics | daily digest per project via notify; `fanin_module_actions_total`, `fanin_module_tokens_total`; a UI row per module | OB-12 metrics per module; IM-6 digest once a day, empty is not sent |
| 10 | `release` module | release-please PRs in the daily window by forge auto-merge; deploy repos only on go | RL-4 window; RL-5 deploy repo → owner question instead of merge |
| 11 | `base-ci` as module | MG-8 mechanics onto items and buckets: one fix per base head, hold lifecycle unchanged | existing MG-8 tests stay green; IM-7 no re-hold for the same head |
| 12 | `nightly` module | red runs on the base → one analysis task per workflow and day, with log digest | IM-8 two red runs on one day → one task |

Order: 0 → 1 → 2 → 3 → 4 → 5 → 6 → 7; 8 after 4; 9 after 6; 10, 11, 12 independent after 9. After slice 4 the main
benefit (green bot PRs merge without the owner) is in. Repo-side prerequisites run in parallel through the fanin-274
clones: `allow_auto_merge` on (glissando, JIT-Pack), a required check per ruleset, a Dependabot config in the fanin repo
itself, flake.lock workflows with a token that triggers CI.

Glossary: **item** is an observed thing with a stable key and version; **bucket** is a collection key for items with
one cause, from which at most one task per period arises; **advisory wait** is the bounded wait for non-required
checks (fanin-288); **merge-only path** is a task without a worker run that lands directly in `gating`; **fail
closed**: an unreadable forge, gate or store answer is an error, never a verdict.
