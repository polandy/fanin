# ADR-0011: Input modules observe, the scheduler admits; the forge merges bot PRs

Status: accepted

## Context

fanin gets work from the owner (CLI, API, plan approval) and from three triggers (webhook, cron, release). Bot PRs
(Dependabot, Renovate) wait 8 to 130 hours for a hand merge; most red bot PRs are red for CI infrastructure, not for
the bump. A source that creates work on its own must not become a second scheduler: admission, slots, PR limits,
budgets, gate and merge lock stay where they are ([ADR-0004](0004-active-and-parked-pr-limits.md)). Every source
already ends in `intake.Enqueue` with a deterministic task ID as its dedup.

## Options

- **A.** Input modules: an observer per source that reads the full state, decides in a pure function and acts only
  through existing seams (intake, forge, notify). State in the store. Costs one loop kind, a timer row per module
  and project and a small items table.
- **B.** One workflow per repo (the JIT-Pack `dependabot-merge` pattern). No fanind code, but a second merge policy
  per repo, no red path and no limits.
- **C.** Let the scheduler own each source. Couples admission to forge reads and grows the scheduler per source.

## Decision

Option A. Modules never start a run and never merge by themselves; they enqueue tasks, call the forge's auto-merge,
comment and notify. Owner decisions on the design (2026-12-03, they override the original concept where they differ):

1. **Forge auto-merge is the default for green GitHub bot PRs.** The module calls `EnableAutoMerge` with the head
   SHA; the repo's required checks are the gate. fanind waits for MERGED. A repo without `allow_auto_merge` or a
   required check merges nothing and `fanin doctor` says so; the module never falls back to `self` silently. On
   Gitea fanind merges itself (`green: self`), after its own gate.
2. **Majors become their own narrow task.** A major, a group containing one, and an unparsable (unknown) bump get a
   `deps-major` task: changelog review, no auto-merge, merge only with the owner's go, at most one per project.
3. **A project with a post-merge hook (a deploy repo) uses `green: self` for bot PRs**, so the hook runs under the
   project lock.
4. **Fix-agent budget: 150k tokens and one run per PR head.** Exhausted means `needs_owner` with the finding; the
   same head is never tried twice.
5. **`fanin/review` where it is required:** for a pure bump the module posts the status itself. Once a fix agent has
   committed to the bot branch, the PR goes through the real headless review like any worker PR.
6. Scenario prefixes `IM-` (input modules) and `VB-` (deps module).

Further rules that the spec holds as contract: a red bot PR gets cheap steps before an agent (wait for checks, read
the base, one rebase comment, classify) and only the class "bump breaks code" spawns; no module and no agent
re-runs CI; fanind never pushes to a bot branch; modules have their own limits on top of the scheduler's; state is
timer rows plus a `module_items` table, never memory or files.

## Consequences

- A module can never start more agents than the scheduler admits, and an item is in work once across restarts.
- Bot PRs merge without the owner and without a second gate implementation on GitHub; repos need
  `allow_auto_merge` and a required check first.
- Bot merges by the forge run no post-merge hook, hence decision 3.
- Owner-only stays: release PRs of deploy repos, major merges, loosening a guard path, the dependency policy
  (`dependabot.yml`, `renovate.json`), workflow and secret files (unless the bump is an Actions bump), enabling a
  module and raising its limits.
- Revisit if the forge's auto-merge proves unreliable on GitHub, or if a module needs to act on a webhook body.

Spec: [`spec/modules.md`](../spec/modules.md). Scenarios: [IM](../scenarios/IM-input-modules.md), [VB](../scenarios/VB-deps-module.md).
