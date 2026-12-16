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

One file per area under `scenarios/`, named by the ID prefix. Each file starts with its numbered heading.

- [`PK`](scenarios/PK.md): 1. Pick
- [`SP`](scenarios/SP.md): 2. Spawn
- [`AW`](scenarios/AW.md): 3. Await, stall, nudge budgets
- [`GH`](scenarios/GH.md): 4. GitHub gate
- [`GT`](scenarios/GT.md): 5. Gitea gate + dry-activate (NixOS config repo)
- [`CF`](scenarios/CF.md): 6. Conflicts
- [`MG`](scenarios/MG.md): 7. Merge lock, post-merge hook, merge hold
- [`LN`](scenarios/LN.md): 8. Lanes
- [`CH`](scenarios/CH.md): 40. Chain
- [`WA`](scenarios/WA.md): 10. watch-agents, arm/park/check, Stop hook
- [`WD`](scenarios/WD.md): 18. Watchdog
- [`OC`](scenarios/OC.md): 12. Opencode path + review
- [`DR`](scenarios/DR.md): 13. deploy-release
- [`ST`](scenarios/ST.md): 14. status / overview / agents
- [`RS`](scenarios/RS.md): 15. rotate-state
- [`OA`](scenarios/OA.md): 16. Owner answers, dialogs, loop-all `next:`
- [`FP`](scenarios/FP.md): 17. Failure paths
- [`SH`](scenarios/SH.md): 18. Shadow import
- [`IN`](scenarios/IN.md): 19. Intake sources
- [`OB`](scenarios/OB.md): 23. Observability
- [`SC`](scenarios/SC.md): 21. Task scope
- [`PL`](scenarios/PL.md): 22. Plan tasks
- [`RL`](scenarios/RL.md): 23. Worker roles
- [`FG`](scenarios/FG.md): 24. Forge redaction
- [`WI`](scenarios/WI.md): 25. Project worker instructions
- [`HL`](scenarios/HL.md): 26. Health
- [`UI`](scenarios/UI.md): 30. Web UI render check
- [`UP`](scenarios/UP.md): 28. Upgrade and build version
- [`BR`](scenarios/BR.md): 30. Blocked reasons
- [`PH`](scenarios/PH.md): 30. PR hygiene
- [`HC`](scenarios/HC.md): 31. hc runtime
- [`SQ`](scenarios/SQ.md): 32. Store
- [`MC`](scenarios/MC.md): 33. Model choice per task
- [`GD`](scenarios/GD.md): 34. Worker hooks
- [`SW`](scenarios/SW.md): 35. Worktree and log sweep
- [`VF`](scenarios/VF.md): 36. Verify run
- [`QL`](scenarios/QL.md): 37. Quality ladder
- [`PM`](scenarios/PM.md): 38. Permission allowlist
- [`AC`](scenarios/AC.md): 39. API contract
- [`PA`](scenarios/PA.md): 40. Proxy auth
- [`RP`](scenarios/RP.md): 41. Restart safety
- [`CR`](scenarios/CR.md): 42. Config reload
- [`TU`](scenarios/TU.md): 43. TUI
- [`EA`](scenarios/EA.md): 44. Event attrs
- [`CI`](scenarios/CI.md): 45. CI run statistics
- [`SF`](scenarios/SF.md): 44. Stats facts
- [`MS`](scenarios/MS.md): 47. Milestones
- [`IM`](scenarios/IM.md): 48. Input modules
- [`VB`](scenarios/VB.md): 49. deps module
- [`EX`](scenarios/EX.md): 50. Explore
- [`AF`](scenarios/AF.md): 51. Analysis file result
- [`FV`](scenarios/FV.md): 52. Formal verification
- [`VU`](scenarios/VU.md): 53. Verify run record
- [`TR`](scenarios/TR.md): 56. Failure triage
- [`QD`](scenarios/QD.md): 55. Quota-aware dispatch
- [`RC`](scenarios/RC.md): 56. Red-cause lessons
- [`FX`](scenarios/FX.md): 57. Fix admission
- [`LR`](scenarios/LR.md): 57. Learning loop

## Adding a scenario

- A new scenario goes into the file of its area, with the next free number of that prefix. Never renumber or reuse an ID.
- A new area gets a new file `scenarios/<PREFIX>.md` that starts with a `## N. Title` heading, and one line in the list above.
- Every ID is defined once across all files (`make scenario-check` fails on a duplicate) and needs a test that cites it.
