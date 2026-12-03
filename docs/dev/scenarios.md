# fanin acceptance scenarios

Today's behaviour of the bash orchestrator that fanin replaces (a private repo, frozen for bug fixes only), written
as the scenarios fanin must pass. Derived from `.claude/skills/orchestrate/{scripts,tests,prompts}`, `SKILL.md`,
`CLAUDE.md` and `.claude/settings.json`.

## How to read this

- **Source** uses `script:line` relative to `scripts/` of the bash orchestrator. Line numbers are from its frozen
  version and are approximate where a range is given.
- **CONCEPT §x** and **ADDENDUM §x** point to the original design drafts; their decisions are summarised in
  [`concept.md`](concept.md).
- **Test** gives `tests/<file>#<case>` when a numbered case covers the scenario today, `tests/<file>` (unnumbered
  block) when the file covers it without a number, and `—` when nothing does. fanin needs a test for every
  scenario, including the `—` ones.
- **Mark**:
  - `PARITY`: fanin must behave the same, as seen from the owner and the forge.
  - `CHANGES`: an owner decision of 2026-11-24 changes the behaviour. The line after it says what replaces it.
    Today's test is then a reference, not a target.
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
- [`CH`](scenarios/CH.md): 9. Chain
- [`WA`](scenarios/WA.md): 10. watch-agents, arm/park/check, Stop hook
- [`WD`](scenarios/WD.md): 11. Watchdog
- [`OC`](scenarios/OC.md): 12. Opencode path + review
- [`DR`](scenarios/DR.md): 13. deploy-release
- [`ST`](scenarios/ST.md): 14. status / overview / agents
- [`RS`](scenarios/RS.md): 15. rotate-state
- [`OA`](scenarios/OA.md): 16. Owner answers, dialogs, loop-all `next:`
- [`FP`](scenarios/FP.md): 17. Failure paths
- [`SH`](scenarios/SH.md): 18. Shadow import
- [`IN`](scenarios/IN.md): 19. Intake sources
- [`OB`](scenarios/OB.md): 20. Observability
- [`SC`](scenarios/SC.md): 21. Task scope
- [`PL`](scenarios/PL.md): 22. Plan tasks
- [`RL`](scenarios/RL.md): 23. Worker roles
- [`FG`](scenarios/FG.md): 24. Forge redaction
- [`WI`](scenarios/WI.md): 25. Project worker instructions
- [`HL`](scenarios/HL.md): 26. Health
- [`UI`](scenarios/UI.md): 27. Web UI render check
- [`UP`](scenarios/UP.md): 28. Upgrade and build version
- [`BR`](scenarios/BR.md): 29. Blocked reasons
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

## Adding a scenario

- A new scenario goes into the file of its area, with the next free number of that prefix. Never renumber or reuse an ID.
- A new area gets a new file `scenarios/<PREFIX>.md` that starts with a `## N. Title` heading, and one line in the list above.
- Every ID is defined once across all files (`make scenario-check` fails on a duplicate) and needs a test that cites it.

## 40. Proxy auth

Behind a reverse proxy that authenticates the user, the web UI runs commands without the owner token
([spec](spec/api.md#trusted-proxy-scenarios-pa-1pa-5)).

**PA-1**
- Given: `fanin.yaml` with or without `trusted_proxy`.
- Then: without the block proxy auth is off. A block with an empty or missing `cidrs`, an entry that is no CIDR or
  that covers every address (`0.0.0.0/0`, `::/0`), a missing or malformed `user_header` or an unknown key is refused
  at load, naming the entry; `api.New` refuses the same.
- Source: owner order 2026-12-03. Test: `internal/config/proxy_test.go`, `internal/api/proxy_auth_test.go`,
  `cmd/fanind/proxy_test.go`. Mark: CHANGES (new).

**PA-2**
- Given: a command without a token from a TCP peer in `cidrs`, with a non-empty user header.
- Then: it is accepted, and every event it appends records that user as `actor`.
- Source: owner order 2026-12-03. Test: `internal/api/proxy_auth_test.go`, `internal/store/actor_test.go`. Mark: CHANGES (new).

**PA-3**
- Given: a command without a valid token that lacks one of the two: a trusted TCP peer (a forwarded address does not
  count) or a non-empty user header; or proxy auth is off; or a wrong token; or a browser call from another site.
- Then: 401 `unauthorized`, or 403 `forbidden` for the cross-site call; the store is unchanged.
- Source: owner order 2026-12-03. Test: `internal/api/proxy_auth_test.go`. Mark: CHANGES (new).

**PA-4**
- Given: proxy auth on.
- Then: the owner token still works and records `owner`; run-token and webhook routes answer as without it.
- Source: owner order 2026-12-03. Test: `internal/api/proxy_auth_test.go`. Mark: CHANGES (new).

**PA-5**
- Given: the web UI.
- Then: before its first command it asks `GET /api/v1/whoami`; with a proxy user it sends commands without a token
  and never prompts for one, otherwise the token prompt stays. A refused command asks again.
- Source: owner order 2026-12-03. Test: `internal/api/proxy_auth_test.go`, `internal/api/web_routes_test.go`,
  `scripts/render/auth.test.js`. Mark: CHANGES (new).

## Coverage gaps today

These have no test and need one in fanin:

- **Spawn's tab title restore** after a resume.

Write the tests for the failure paths of these first.
