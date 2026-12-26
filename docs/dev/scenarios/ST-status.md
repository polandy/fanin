## status / overview / agents

These read-only views move to the snapshot API and the UI.

**ST-1**
- `status.sh`: one line per project/lane with `loop=`, `worker=`, `merge=free|held by …|stale`, `last:` and
  `open:` (ready, blocked, paused, needs-owner, failed, stranded, loop-all result, merge hold, CI hold with fix
  worker).
  - A lock held after its loop died is `stale`.
  - A blocked agent that settled with a new line no longer waits.
  - Without arguments it lists the registry projects in order.
- Source: `status.sh`. Test: `cmd/fanin/cmd_status_test.go`, `internal/api/api_test.go`, `internal/api/status_test.go`, `internal/config/config_test.go`, `internal/store/status_test.go`. Mark: CHANGES (C-STORE): `fanin status` and
  `/api/v1/snapshot`.

**ST-2**
- `overview.sh` (German):
  - Sections: Erledigt (the current run only, newest 4 plus a count), Weiter (queued and not started), what waits
    on the owner, CI and merge holds with the file to remove, decisions, and lane blocks.
  - `--close-done` closes finished workers' panes.
- Source: `overview.sh`. Test: `cmd/fanin/cmd_overview_test.go`, `internal/api/board_stages_test.go`, `internal/api/board_test.go`, `internal/api/web_routes_test.go`, `internal/store/status_test.go`. Mark: CHANGES
  (C-STORE): the UI board (ADDENDUM §2.11.3). `fanin overview` prints the board sections of the snapshot as English
  text: done this run (count and newest four), next, waiting for owner, ready for go (PR number and verdict line,
  the snapshot's `ready` section), holds with the `fanin hold lift` command,
  decisions. An unreachable daemon is an error, never an empty board.

**ST-3**
- `agents.sh` (German): one line per agent, waiting-on-owner first, managed vs owner sessions. One machine down
  gives one warning line, and the other machine is still listed.
- Source: `agents.sh`. Test: `internal/api/board_test.go`, `internal/api/hosts_test.go`. Mark: CHANGES (Hosts & Worker view).

**ST-4**
- The project registry:
  - `projects.conf` gives path, machine, forge, base and fallback.
  - State header lines win over it.
  - `machine: local` means this host.
  - An unknown machine dies.
- Source: `lib.sh load_project`. Test: `cmd/fanin/cmd_config_test.go`, `internal/config/config_test.go`. Mark: CHANGES (C-CONFIG).
  JSON Schema validation at load; a bad config refuses to start.

**ST-6**
- Given: a `hosts.yaml` host with `observe: true`, shown in the fleet view and never a placement target.
- Then: the config loads and flags the host; a project whose `host` is that host is refused at load, naming the file,
  `/host`, the host and the rule `host-observe-only`.
- Source: owner request 2026-12-06 (show the orchestrator's host). Test: `internal/config/config_test.go`.
  Mark: CHANGES (new).

**ST-5**
- Given: a task that stopped without a result the scheduler acts on: `paused`, `failed`, `needs_owner`, or
  `queued` behind a failed or canceled task (stranded).
- Then: the board lists it under waiting for the owner with its reason (its latest `task_state` detail; for a
  stranded task `waits on failed <id>` or `waits on canceled <id>`) and its open question. `fanin overview` prints
  the reason; `fanin status` counts `failed` and `stranded`. A stranded task is not counted as next work.
- Source: incident 2026-11-29 (stuck tasks invisible). Test: `internal/api/board_test.go`,
  `cmd/fanin/cmd_overview_test.go`, `cmd/fanin/cmd_status_test.go`. Mark: CHANGES.

**ST-7**
- Given: `GET /api/v1/tasks/{id}/why` (read tier), `fanin why <task>` or the owner MCP tool `fanin_why`.
- Then: the route answers `{reason_code, sentence, since}` (BR-12); the CLI prints the sentence, the tool answers the
  JSON; a gating task adds `gate` (ST-9). An unknown task is 404 and a CLI error; an
  unreadable store is 500, never a guessed reason.
- Source: arch review E26, owner task fanin-483. Test: `internal/api/why_route_test.go`, `cmd/fanin/cmd_why_test.go`,
  `internal/ownermcp/ownermcp_test.go`. Mark: CHANGES (new).

**ST-8**
- Given: `fanin status` and gating tasks in the snapshot (`tasks[].gate`).
- Then: after each project's line it lists them in the daemon's words, those that wait on the owner first under
  `needs you`, then the rest under `gating` (daemon spec, "Gate phase lines"). A task line longer than `$COLUMNS`
  loses its detail.
- Source: owner task fanin-995, mockup `gate-phase.html` section 4. Test: `cmd/fanin/cmd_status_test.go`.
  Mark: CHANGES (new).

**ST-9**
- Given: `fanin why <task>` or `GET /api/v1/tasks/{id}/why` for a gating task.
- Then: the answer carries the snapshot's `gate` object, and reason `gate` has the gate's sentence; a gate that
  cannot be built is an error. A stale verdict keeps its sentence, which names both heads (UI-31). `next_look` is
  the due time of the first armed gate timer, absent without one. The CLI prints the phase, the sentence, the four
  merge conditions, who acts and the next look; without `next_look` and no owner to wait on it states none. Without
  a gate it prints the sentence alone.
- Source: owner task fanin-995. Test: `internal/api/why_route_test.go`, `cmd/fanin/cmd_why_test.go`.
  Mark: CHANGES (new).

**ST-10**
- Given: `fanin overview` and gating tasks of the shown projects.
- Then: one `Gate` block before the boards lists them with the lines and order of ST-8; without any it prints no
  block.
- Source: owner task fanin-995. Test: `cmd/fanin/cmd_overview_test.go`. Mark: CHANGES (new).

**ST-11**
- Given: `fanin status` and hosts whose `load` block the keeper filled ([UI-38](UI-web-ui-render.md)).
- Then: one line per host with a block, after the health lines: `host A  full  load 3.1 per core  memory 12 %  disk 40 GiB
  workers 6 of 6  holds 4 tasks since 14:02` (the time is UTC). The state is `full`, `has room` or `no reading`; a state the
  CLI does not know reads `no reading`. A number the reading lacks is left out, the workers are always there. In observe
  mode the last field is `would hold 4 tasks since 14:02`; without held tasks it has none. A host without a block has no
  line.
- Source: owner task fanin-1669. Test: `cmd/fanin/cmd_status_test.go` `TestST11StatusLoadLines`. Mark: CHANGES (new).

**ST-12**
- Given: a project with `rank: top`, and one with `normal` or none.
- Then: the top project's line has the field `top` right after its name; the other has no rank field.
- Source: owner task fanin-1669. Test: `cmd/fanin/cmd_status_test.go` `TestST12StatusLineShowsTopRank`. Mark: CHANGES (new).
