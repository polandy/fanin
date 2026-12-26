## Failure paths

These scenarios cover herdr, gh and ssh errors and the scripts' strictness.

**FP-1**
- Loop lock: a second loop for the same project/lane dies "already running".
- A killed loop frees its lock at once; children never inherit fds 8/9.
- Source: `loop.sh:88-89`, `lib.sh drop_locks`. Test: `internal/store/lock_test.go`. Mark: CHANGES (C-LOCK).

**FP-2**
- The stop file ends the loop `stopped on request` before the next worker, and is consumed.
- A consumed pause keeps the project stopped across a daemon restart until `resume`.
- Source: `loop.sh:414`. Test: `internal/sched/admission_test.go`, `cmd/fanin/cmd_owner_test.go`, `internal/api/owner_routes_test.go`, `internal/owner/commands_test.go`, `internal/store/pause_test.go`. Mark: CHANGES (`fanin pause`).

**FP-3**
- `ISSUE #n` from an analysis: close the pane and end `done: analysis needs-owner <url>`.
- `NOTHING`: close the pane and end `idle`.
- `BLOCKED`: notify and end `blocked`, keeping the pane.
- Source: `loop.sh:529-560`. Test: `cmd/fanind/analysis_integration_test.go`, `internal/report/report_test.go`, `internal/sched/analysis_test.go`, `internal/sched/owner_test.go`, `internal/sched/shape_pr_test.go`. Mark: CHANGES (C-REPORT).

**FP-4**
- Remote repos run through `ssh -o BatchMode=yes … bash -s` with the lock fds closed. A Git LFS repo without
  git-lfs runs in its `nix develop` shell.
- Source: `lib.sh in_repo, lfs_shell`. Test: —. Mark: CHANGES.
  The worker host becomes a result watcher; the host runner owns remote git.

**FP-5**
- `ORCH_DEBUG=1` names every failing command and does not stop the script.
- Source: `lib.sh`. Test: `internal/sched/logids_test.go`. Mark: CHANGES (Go: wrapped errors with `%w` plus structured logs).

**FP-6**
- Every herdr, gh and MCP read that fails ends in a named error, never a default verdict:
  - The gate (GH-5, GT-6).
  - The picker (PK-4).
  - Spawn (SP-5).
  - Nudge (AW-13).
  - Await (AW-6).
- Mark: PARITY. This is the single most important invariant.

**FP-7**
- Closing finished agents, then empty tabs and workspaces, never touches a tab where another pane, agent or owner
  session runs.
- Source: `CLAUDE.md`, `overview.sh --close-done`. Test: `internal/runtime/hc/input_test.go`, `internal/runtime/herdr/agent_test.go`. Mark: PARITY (the adapter closes the run
  pane on a terminal state, ADDENDUM §2.10.1-1).

**FP-8**
- A command without a positive `Cmd.Timeout` is refused (`runtime.ErrNoTimeout`) before any process starts; every
  forge CLI, git, pane runtime and helper call sets a limit from `runtime`.
- Source: —. Test: —. Mark: ADDENDUM.

**FP-9**
- A call that hangs is killed with its whole process group when its limit elapses on the injected clock, and fails
  with a `*runtime.TimeoutError` (`runtime.ErrTimeout`). The caller treats it like any failed call: a forge read is
  an error, not a verdict; `git` is an error; a pane call fails the step. Nothing retries inside the runner.
- Source: —. Test: —. Mark: ADDENDUM.

**FP-10**
- Each scheduled project's event cursor is stored (`event_cursors`) with the loop's next transition or after the
  step. A store event committed before a stop or crash is applied after the restart; an event applied before the
  stop is not applied again. A project without a stored cursor starts at the last event.
- Source: —. Test: `internal/sched/events_test.go`, `internal/store/cursor_test.go`. Mark: CHANGES (new).

**FP-11**
- A store event whose handler fails `EventAttempts` (5) times is quarantined: an `event_quarantined` event names its
  seq, type, run and error, the project's cursor moves past it, the owner gets a note, and the project's later
  events move. The quarantined event is not read again after a restart.
- Source: —. Test: `internal/sched/events_test.go`. Mark: CHANGES (new).

**FP-12**
- A step error that belongs to one project (its event, slot fill, owner hand-off or merge, or a store fault of its
  timer) holds only that project for `RetryAfter`; the other projects keep reading events and starting workers. A
  timer of one task that fails for another reason holds only itself (WD-41).
- Source: —. Test: `internal/sched/admission_test.go`, `internal/sched/events_test.go`. Mark: CHANGES (new).

**FP-13**
- `fanin pause <project> --for <duration>` (and `POST /api/v1/projects/{p}/pause` with `{"for": "2h"}`) stores
  `resume_at`. The scheduler resumes the project when the injected clock reaches it, not before, and records
  `project_resumed` with the detail `auto`. A duration of zero or less, or one that does not parse, is refused (400, usage).
- Source: owner request 2026-12-07 (projects sat paused for 30-56 h). Test: `internal/sched/pause_expiry_test.go`,
  `internal/store/pause_test.go`, `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`. Mark: CHANGES (new).

**FP-14**
- A manual `resume` clears `resume_at`: no auto-resume follows, and a later pause without `--for` has no end.
- Source: owner request 2026-12-07. Test: `internal/sched/pause_expiry_test.go`, `internal/store/pause_test.go`.
  Mark: CHANGES (new).

**FP-15**
- A restart keeps `resume_at`, also of a pause a worker start consumed; the project resumes at the deadline.
- Source: owner request 2026-12-07. Test: `internal/sched/pause_expiry_test.go`, `internal/store/pause_test.go`.
  Mark: CHANGES (new).

**FP-16**
- The snapshot's `project_info` has `paused_since` and, for a pause with an expiry, `resume_at`. `fanin status`
  names them in its `open:` list and the web view shows how long the pause has lasted and when it resumes.
- Source: owner request 2026-12-07. Test: `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`.
  Mark: CHANGES (new).

**FP-17**
- Given: a step of the scheduler loop panics (here the watchdog beat after a pass).
- Then: the panic is recovered into an error that names it, the log names the loop, the panic and its stack, the
  stop path drains fanind and `run` ends with that error, so `fanind` exits 1 and the service manager restarts it.
  Before, `safego.Go` only logged the panic: the API and health stayed up and nothing was spawned, gated or merged.
- Source: owner task fanin-764 (2026-12-08; every project sat idle for about 6 h). Test: `cmd/fanind/sched_test.go`,
  `cmd/fanind/loops_test.go`, `internal/safego/safego_test.go`. Mark: CHANGES (new).

**FP-18**
- Given: a long-lived loop of fanind has died on a panic or an error.
- Then: until the process exits, `GET /api/v1/health` answers `degraded` and names it in `problems` (`scheduler
  loop is not running: ...`), next to any store problem. A loop that ends cleanly at a stop names nothing.
- Source: owner task fanin-764. Test: `cmd/fanind/loops_test.go`, `internal/api/api_test.go`. Mark: CHANGES (new).

**FP-19**
- Every long-lived loop that `cmd/fanind` starts (scheduler, watchdog ticker, result watch, self-deploy, intake
  webhooks and cron, ntfy queue and relay, event rate, database size, stats, shadow import, SIGHUP reload) runs
  through the same guard as FP-17 and FP-18: a panic stops fanind, none restarts in place. Short-lived goroutines
  (the HTTP serve and shutdown timer, per-run observers, notify posts) keep `safego.Go`.
- Source: owner task fanin-764. Test: `cmd/fanind/loops_test.go`. Mark: CHANGES (new).

**FP-20**
- Given: a project is paused (requested or consumed) with an expedited fix-lane task and a normal task queued.
- Then: only the fix-lane task starts, one at a time; the normal task starts nothing. The fix task does not
  consume a pending pause, and its merge, failure or park does not lift the pause: only `resume` does.
  `fanin status` says `project paused (fix lane open)` while the lane has an open task.
- Source: owner task fanin-1036. Test: `internal/sched/pause_lane_test.go`, `cmd/fanin/pause_note_test.go`. Mark: CHANGES (new).

**FP-21**
- Given: a config with a `loop: fanin` project and a `Deps` with one required field nil (`Store`, `Runtime`, `Picker`, `Files` or `Clock`).
- Then: `sched.New` returns `ErrMissingDep` naming each missing field (`Deps.Store`, ...), never a scheduler that fails later. A config without a `loop: fanin` project needs none.
- Source: arch review E30, owner task fanin-502. Test: `internal/sched/deps_check_test.go`. Mark: CHANGES (new).

**FP-22**
- Given: a `loop: fanin` project whose `worker_kind` or `fallback` is `opencode`.
- Then: `sched.New` also requires `Deps.OCDeliver` and `Deps.OCReview` and names the missing one in `ErrMissingDep`; a Claude-only config needs neither.
- Source: arch review E30, owner task fanin-502. Test: `internal/sched/deps_check_test.go`. Mark: CHANGES (new).

**FP-23**
- Given: an optional `Deps` field nil (`Log`, `Beat`, `Waiting`, `BeforeSpawn`, `Notify`).
- Then: `New` assigns a no-op (discarding logger, empty callback, log notifier) so the code calls it without a nil check; a field the caller set is kept.
- Source: arch review E30, owner task fanin-502. Test: `internal/sched/deps_check_test.go`. Mark: CHANGES (new).

**FP-24**
- Given: the `Deps` that fanind's wiring (`schedDeps`) builds for a `loop: fanin` config.
- Then: `sched.New` accepts them: a field the wiring forgets fails this test, not production.
- Source: arch review E30, owner task fanin-502. Test: `cmd/fanind/merge_test.go`. Mark: CHANGES (new).
