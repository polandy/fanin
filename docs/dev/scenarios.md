# fanin acceptance scenarios

Today's behaviour of the bash orchestrator that fanin replaces (a private repo, frozen for bug fixes only), written
as the scenarios fanin must pass. Derived from `.claude/skills/orchestrate/{scripts,tests,prompts}`, `SKILL.md`,
`CLAUDE.md` and `.claude/settings.json`.

## How to read this

- **Source** uses `script:line` relative to `scripts/` of the bash orchestrator. Line numbers are from its frozen
  version and are approximate where a range is given.
- **CONCEPT §x** and **ADDENDUM §x** point to the original design drafts; their decisions are summarised in
  [`concept.md`](concept.md).
- **Test** names the fanin tests that cite the scenario ID (`make scenario-check` maps them) and `—` when none does.
  It never cites a test of the retired bash orchestrator (the Source field keeps the origin). fanin needs a test for
  every scenario, including the `—` ones; `scripts/scenario-open.txt` lists them and its length is ratcheted in
  `quality/baseline.json` (`scenario_open`).
- **Mark**:
  - `PARITY`: fanin must behave the same, as seen from the owner and the forge.
  - `CHANGES`: an owner decision of 2026-11-24 changes the behaviour. The line after it says what replaces it.
    The test is then the one that covers the new behaviour.
- Words used throughout:
  - **Worker statuses**: `DONE PR #n`, `PUSHED <branch>`, `COMMITTED <branch>`, `ISSUE #n`, `NOTHING: …`,
    `BLOCKED: …`.
  - **Loop results**: `idle`, `done`, `ready #n`, `blocked <agent>`, `paused #n`, `stopped`, `ERROR`.
  - **Gate verdicts**: `GREEN`, `PENDING`, `RED`, plus Gitea's `GREEN docs`, `GREEN code` and `NOCI`.

### Changes that run through many scenarios

These are stated once here; the scenarios point back to them.

| Tag | Today | fanin |
|---|---|---|
| C-REPORT | The worker's status is scraped from the pane (`await.sh`, `lib.sh status_line`) | The worker reports through the MCP tool `fanin_report`; `result.json` is the fallback. Pane reading stays only for dialog and stall detection |
| C-STORE | `state/<label>.md` is an append-only log, plus lock and hold files | SQLite is the source of truth; `state/*.md` is rendered from it |
| C-SLOTS | Named lanes `a`–`z`: the `lanes:` header, agent `<p>-<l>-<n>`, branch `lane-<l>-` | Anonymous slots per project/host. No lane names in agent or branch names, no per-lane lock or stop file |
| C-LOOP | The owner session is the event loop (`loop-all.sh`, `watch-agents.sh`, Stop hook) | fanin is the event loop from step 3 on. The owner session only answers through `fanin` MCP/CLI/UI |
| C-CONFIG | State header keys plus `projects.conf` | YAML + JSON Schema (`config/fanin.yaml`, `config/projects/*.yaml`, `worker-kinds.yaml`) |
| C-BUDGET | Per loop: 2 fix nudges, 3 review nudges, 3 stalls | Per run: `fix_rounds_per_run 2`, `rollover_pct 75`, `max_tokens_per_run 3M` (billable-weighted, AW-38). Per task: `max_runs_per_task 3`. A full budget gives a fresh run with a handover (ADDENDUM §2.10) |
| C-LOCK | `flock` on fds 8/9 and a watchdog that kills hung loops by PID | Store rows (`project_locks`, `timers`) with leases; there are no loop processes to kill |

## Areas

One file per area under `scenarios/`, `<PREFIX>-<area>.md`; IDs never change. Each file starts with its `## Title` heading.

- [`PK`](scenarios/PK-pick.md): Pick
- [`SP`](scenarios/SP-spawn.md): Spawn
- [`AW`](scenarios/AW-await-stall.md): Await, stall, nudge budgets
- [`GH`](scenarios/GH-github-gate.md): GitHub gate
- [`GT`](scenarios/GT-gitea-gate.md): Gitea gate + dry-activate (NixOS config repo)
- [`CF`](scenarios/CF-conflicts.md): Conflicts
- [`MG`](scenarios/MG-merge-lock.md): Merge lock, post-merge hook, merge hold
- [`LN`](scenarios/LN-lanes.md): Lanes
- [`CH`](scenarios/CH-chain.md): Chain
- [`WA`](scenarios/WA-watch-agents.md): watch-agents, arm/park/check, Stop hook
- [`WD`](scenarios/WD-watchdog.md): Watchdog
- [`OC`](scenarios/OC-opencode.md): Opencode path + review
- [`DR`](scenarios/DR-deploy-release.md): deploy-release
- [`ST`](scenarios/ST-status.md): status / overview / agents
- [`RS`](scenarios/RS-rotate-state.md): rotate-state
- [`OA`](scenarios/OA-owner-answers.md): Owner answers, dialogs, loop-all `next:`
- [`FP`](scenarios/FP-failure-paths.md): Failure paths
- [`SH`](scenarios/SH-shadow-import.md): Shadow import
- [`IN`](scenarios/IN-intake-sources.md): Intake sources
- [`OB`](scenarios/OB-observability.md): Observability
- [`SC`](scenarios/SC-task-scope.md): Task scope
- [`PL`](scenarios/PL-plan-tasks.md): Plan tasks
- [`RL`](scenarios/RL-worker-roles.md): Worker roles
- [`FG`](scenarios/FG-forge-redaction.md): Forge redaction
- [`WI`](scenarios/WI-worker-instructions.md): Project worker instructions
- [`HL`](scenarios/HL-health.md): Health
- [`UI`](scenarios/UI-web-ui-render.md): Web UI render check
- [`UP`](scenarios/UP-upgrade.md): Upgrade
- [`DP`](scenarios/DP-deploy-self.md): Self-deploy
- [`BV`](scenarios/BV-build-version.md): Build version
- [`BR`](scenarios/BR-blocked-reasons.md): Blocked reasons
- [`PH`](scenarios/PH-pr-hygiene.md): PR hygiene
- [`HC`](scenarios/HC-hc-runtime.md): hc runtime
- [`SQ`](scenarios/SQ-store.md): Store
- [`MC`](scenarios/MC-model-choice.md): Model choice per task
- [`GD`](scenarios/GD-worker-hooks.md): Worker hooks
- [`PC`](scenarios/PC-pr-close.md): PR close of ended tasks
- [`SW`](scenarios/SW-sweep.md): Worktree and log sweep
- [`VF`](scenarios/VF-verify-run.md): Verify run
- [`QL`](scenarios/QL-quality-ladder.md): Quality ladder
- [`PM`](scenarios/PM-permission-allowlist.md): Permission allowlist
- [`AC`](scenarios/AC-api-contract.md): API contract
- [`AP`](scenarios/AP-openapi-contract.md): OpenAPI contract
- [`PA`](scenarios/PA-proxy-auth.md): Proxy auth
- [`RP`](scenarios/RP-restart-safety.md): Restart safety
- [`CR`](scenarios/CR-config-reload.md): Config reload
- [`TU`](scenarios/TU-tui.md): TUI
- [`EA`](scenarios/EA-event-attrs.md): Event attrs
- [`CI`](scenarios/CI-ci-run-stats.md): CI run statistics
- [`SF`](scenarios/SF-stats-facts.md): Stats facts
- [`MS`](scenarios/MS-milestones.md): Milestones
- [`IM`](scenarios/IM-input-modules.md): Input modules
- [`VB`](scenarios/VB-deps-module.md): deps module
- [`EX`](scenarios/EX-explore.md): Explore
- [`AF`](scenarios/AF-analysis-file.md): Analysis file result
- [`AU`](scenarios/AU-autopilot.md): Autopilot
- [`FV`](scenarios/FV-formal-verification.md): Formal verification
- [`VU`](scenarios/VU-verify-run-record.md): Verify run record
- [`TR`](scenarios/TR-failure-triage.md): Failure triage
- [`XP`](scenarios/XP-cross-project.md): Waits between projects
- [`QD`](scenarios/QD-quota-dispatch.md): Quota-aware dispatch
- [`RC`](scenarios/RC-red-cause-lessons.md): Red-cause lessons
- [`FX`](scenarios/FX-fix-admission.md): Fix admission
- [`LD`](scenarios/LD-kept-host.md): The kept host of a task
- [`LR`](scenarios/LR-learning-loop.md): Learning loop
- [`RH`](scenarios/RH-remote-hosts.md): Remote hosts
- [`LD`](scenarios/LD-load-placement.md): Load-aware placement

## Adding a scenario

- A new scenario goes into the file of its area, with the next free number of that prefix. Never renumber or reuse an ID.
- A new area gets a new file `scenarios/<PREFIX>-<area>.md` that starts with a `## Title` heading, and one line in the list above.
- Every ID is defined once across all files (`make scenario-check` fails on a duplicate) and needs a test that cites it.
