## 28. Upgrade and build version

An upgrade script and a stamped version ([install](../user/install.md#upgrade)).

**BV-1**
- `make build` stamps `internal/version` from `git describe`. `fanin version`, `fanind`'s start log line,
  `GET /api/v1/health` (`version`), `GET /api/v1/snapshot` (`version`) and the metric `fanin_build_info{version}`
  (value 1) all carry it.
- Source: —. Test: `internal/version/version_test.go`, `internal/api/api_test.go`, `internal/metrics/metrics_test.go`,
  `cmd/fanin/main_test.go`. Mark: CHANGES (new).

**BV-2**
- The build carries its commit (`make build` stamps it, else the VCS data of `go build`, else `unknown`).
  `GET /api/v1/health` and `GET /api/v1/snapshot` (`commit`), `fanin status` (first line `fanind <version>
  (<commit>)`) and the metric `fanin_build_info{version,commit}` report it.
- Source: —. Test: `internal/version/version_test.go`, `internal/api/api_test.go`,
  `internal/metrics/loop_test.go`, `cmd/fanin/cmd_status_test.go`. Mark: CHANGES (new).

**UP-1**
- `scripts/upgrade.sh REF` with a ref that does not build installs nothing and restarts nothing.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-2**
- A config the new `fanin config validate` rejects installs nothing and restarts nothing.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-3**
- When the health endpoint does not report the new version within the timeout, the script puts the previous
  binaries back, restarts the unit again and exits non-zero.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-4**
- A good upgrade renames both binaries into place from temp files, keeps the previous ones as `NAME.prev`, restarts
  the unit and ends when health reports the new version. It never asks the daemon to be idle.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-5**
- Install directory, config directory, URL, unit and systemctl command come from flags or `FANIN_*` variables,
  never from the repo; a missing one is an error that names the variable.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-6**
- Before anything is installed, `upgrade.sh` runs the new build's `fanin --config <dir> doctor` and, when set
  (`--smoke` or `FANIN_SMOKE`), the spawn smoke check with `FANIN_NEW_BIN_DIR` pointing at the new build. A failing
  doctor or smoke check installs nothing and restarts nothing; a health miss after the restart still rolls back
  (UP-3).
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-7**
- After health reports the new version, `upgrade.sh` runs the new `fanin --config <dir> doctor` and fails when a
  `daemon-path` row (the PATH of the unit, HC-18) is FAIL; a doctor that prints nothing fails too. A failed check puts
  the previous binaries back, restarts the unit, waits until health reports the previous version and exits non-zero
  naming the PATH check. A rollback whose own health check fails exits with a message that names the unit and says to
  fix it by hand. A good upgrade keeps `NAME.prev` for the next rollback.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-8**
- Before the restart `upgrade.sh` reads the ids of runs in a live state (`starting`, `working`, `stalled`,
  `reported`) from `GET /api/v1/snapshot`. After the health check it polls, with the health timeout and interval,
  until every one of them is live again; a run that is failed or missing at the timeout fails the check and rolls
  back as in UP-7, naming the worker adoption check and the runs. With no live run, or no reachable daemon, before the
  restart the check passes and prints that it was skipped. A snapshot that cannot be read while the daemon answers
  health installs nothing.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**DP-1**
- The self-deploy record `state/deploy.json` holds the newest merged commit (`merged`) and the commit last deployed
  (`deployed`). `fanin deploy merged|deployed <state dir> <commit>` writes one field atomically and keeps the other;
  a commit that is not hex is refused, a corrupt record is an error. `scripts/deploy-self.sh record` records
  `origin/main` as the merged head.
- Source: —. Test: `internal/deploy/deploy_test.go`, `cmd/fanin/cmd_deploy_test.go`,
  `internal/upgrade/deploy_self_integration_test.go`. Mark: CHANGES (new).

**DP-2**
- `GET /api/v1/snapshot` carries `deploy` `{running, merged, deployed, behind}` when the daemon keeps a record.
  `behind` is true when the running commit is not the merged head. `fanin status` and `fanin overview` print
  `deploy: BEHIND head: running <a>, merged <b>`, or `deploy: running <a> is the merged head`; without a merged
  commit they print no deploy line.
- Source: —. Test: `internal/deploy/deploy_test.go`, `cmd/fanin/cmd_deploy_test.go`. Mark: CHANGES (new).

**DP-3**
- `fanin deploy ready` prints `ready` and exits 0 when no phase is in flight that a restart would cut off; otherwise
  it fails and names every such phase (`task <id> is in post-merge`, `project <p> is locked by <holder>`, DP-5's
  starting run), never a stale lock. An unreadable snapshot is an error, never ready. `fanin deploy idle` is the
  former name of the same check. `scripts/deploy-self.sh deploy` records the merged head, waits until `fanin deploy
  ready` succeeds, runs `upgrade.sh` on exactly the recorded commit and records it as deployed. A blocker still
  there at `FANIN_IDLE_TIMEOUT` fails the step, naming it, and upgrades nothing.
- Source: —. Test: `cmd/fanin/cmd_deploy_test.go`, `internal/upgrade/deploy_self_integration_test.go`. Mark: CHANGES (new).

**DP-4**
- `deploy-self.sh deploy` deploys nothing, records no merged head and succeeds when the recorded deployed commit
  differs from the merged head in none of `FANIN_DEPLOY_PATHS` (default `cmd internal pkg web go.mod go.sum
  Makefile`). A failed upgrade (build, doctor, smoke check or health rollback) records no deployed commit, and so
  does a failed write of the merged head: both fail the step. After a deploy, `FANIN_DEPLOY_EVENT_CMD` runs as
  `CMD deployed <commit>` to report the deployed commit; its failure is logged, not fatal.
- Source: —. Test: `internal/upgrade/deploy_self_integration_test.go`. Mark: CHANGES (new).

**DP-5**
- `fanin deploy ready` names only what is not restart-safe. A run in `starting` (its spawn is in flight; a restart
  fails it and queues the task again, SP-20) blocks the deploy as `run <id> of task <task> is starting`. A working,
  idle, asking, gating or reviewing run does not: it survives the restart (RP-1 to RP-7), so a deploy no longer
  waits for live tasks to end.
- Source: —. Test: `cmd/fanin/cmd_deploy_test.go`. Mark: CHANGES (new).

**DP-6**
- `fanin deploy ready` also names every daemon-owned activity in flight, one reason each, from the leases in the
  snapshot (`review of task <id> is in flight`, likewise gate read, pre-go check, picker, plan and post-merge hook)
  and every verify run (`verify of run <id> is in flight`).
- Source: —. Test: `cmd/fanin/cmd_drain_test.go`. Mark: CHANGES (new).

**DP-7**
- `fanin drain` puts fanind into drain without stopping it (RP-16, RP-20, RP-41) and prints `Draining: no new runs.
  Gates and merges continue.`, then `drained` or `waiting for:` with the activities and starting runs the drain waits
  for, then `gates and merges continue:` with the gate reads and merges in flight and the gating tasks; gate reads and
  merges never keep it from `drained`. The web UI shows the same notice while fanind drains. An unreachable fanind
  fails. `deploy-self.sh deploy` calls it before it waits on `fanin deploy ready`; a
  failed drain (an older fanin) is a warning, and deploy ready still guards the restart.
- Source: —. Test: `cmd/fanin/cmd_drain_test.go`, `internal/api/web_routes_test.go`,
  `internal/upgrade/deploy_self_integration_test.go`. Mark: CHANGES (new).

**DP-8**
- With `self_deploy` set in `fanin.yaml`, fanind itself triggers the deploy of its own project: once a merge of
  that project has passed its merge and post-merge step, it runs the `self_deploy.command` (`sh -c`, in the state
  directory, with `FANIN_STATE_DIR` set) within one tick (30s, or at once on the next store change) and records
  `deploy_started` (attrs `reason`, `waited_s` since the first merge it covers, `merges`, `from` the running
  commit) before it runs the command. Merges that come in before the trigger share it; without a new merge
  nothing is triggered again. Before this, nothing triggered a deploy: a merge waited for a hand restart (p75 225
  min, p90 665 min over 101 merges, 2026-12-04 to 2026-12-06).
- Source: —. Test: `internal/selfdeploy/selfdeploy_test.go`. Mark: CHANGES (new).

**DP-9**
- Only a merge in flight (a live project lock, `merge`) or a post-merge step (`post_merge`) holds the trigger back;
  an expired lock or one whose holder has ended does not. Activities and spawns do not hold it back: the deploy's
  drain waits for them (DP-7). Each wait is recorded as `deploy_waiting` (attr `reason`: `merge`, `post_merge`,
  `activity`, `spawn`, `build` or `retry`; detail: the blockers as `fanin deploy ready` names them), once per
  change. `deploy_started` carries the last wait class before it, and the first start on a new commit records
  `deployed` (attrs `reason` the last wait during the deploy, `from`, `head`, `waited_s` since the trigger,
  `since_merge_s` since the merge).
- Source: —. Test: `internal/selfdeploy/selfdeploy_test.go`, `internal/deploy/blockers_test.go`. Mark: CHANGES (new).

**DP-10**
- The trigger's state is the event log, not memory: a merge whose trigger a restart lost is triggered on the next
  start. A deploy that ended without a restart (fanind is not in drain `StartGrace` after the trigger) while the
  record says fanind is behind (a failed build, doctor or health check) is `deploy_failed` with reason
  `not_restarted`; one that had nothing to deploy (DP-4) is no failure.
- Source: —. Test: `internal/selfdeploy/selfdeploy_test.go`. Mark: CHANGES (new).

**DP-11**
- A deploy command that fails is `deploy_failed` with reason `command` and its error. A restart still blocked
  `DrainLimit` (1h) after the trigger is `deploy_failed` `not_restarted`, naming the blockers. After a failure
  fanind waits `self_deploy.retry_after` (recorded as `deploy_waiting` `retry`) and triggers again, even in drain.
  A store that cannot be read or written is an error, never a trigger; a drain without a pending self-deploy
  triggers nothing.
- Source: —. Test: `internal/selfdeploy/selfdeploy_test.go`. Mark: CHANGES (new).

**DP-12**
- `self_deploy` is optional and restart-only: `project` must name a configured project, `command` is required,
  `retry_after` (default `20m`) must be above zero; an unknown key is an error. fanind refuses to start the
  trigger without a known running commit.
- Source: —. Test: `internal/config/selfdeploy_test.go`, `internal/selfdeploy/selfdeploy_test.go`. Mark: CHANGES (new).

**DP-13**
- `POST /api/v1/drain/cancel` (owner) ends a drain that `POST /api/v1/drain` started: the scheduler lease and spawn
  refusals (RP-16) and the 503 `draining` of the work-starting commands (RP-20) stop, the scheduler wakes at once and
  starts held work again, and a later drain records `drain_started` again. Without a drain it is a no-op 200 whose
  detail says so; during a stop it answers 409 `conflict`, since the daemon exits; 500 without `Config.Drain`.
- Source: —. Test: `internal/drain/drain_test.go`, `internal/api/drain_route_test.go`,
  `internal/sched/drain_test.go`. Mark: CHANGES (new).

**DP-14**
- `fanin drain --cancel` calls it and prints the detail (`drain canceled; new work starts again`, or `not draining;
  nothing to cancel`, exit 0 for both); a stop, an unreachable fanind or an extra argument fails.
- Source: —. Test: `cmd/fanin/cmd_drain_test.go`. Mark: CHANGES (new).

**DP-15**
- `deploy-self.sh deploy` runs `fanin drain --cancel` on any exit after a successful `fanin drain` other than a
  successful restart (a ready timeout, a failed build, doctor or health check), so a failed deploy leaves fanind
  not draining. A failed cancel is printed with the fix (run `fanin drain --cancel` by hand) and the script exits
  with the original code. A failed drain arms no cancel. No event and no retry: DP-8 to DP-11 own those.
- Source: —. Test: `internal/upgrade/deploy_self_integration_test.go`. Mark: CHANGES (new).

**DP-16**
- Given: a merged task of the daemon's own project whose fix no deploy has built yet (pending), and a run of it that
  is not in a terminal state.
- Then: the post-merge record (`scripts/deploy-self.sh record`, which passes the hook's `FANIN_TASK_ID`, MG-21;
  `fanin deploy merged <state dir> <commit> <task id>`) adds the task and its merge commit to the deploy record's
  `pending` list, once per task; recording a deploy (`fanin deploy deployed <state dir> <commit> [<repo>]`; the script passes the repository) clears only the tasks whose merge commit is an ancestor of the deployed commit (`git merge-base --is-ancestor` in `<repo>`; without `<repo>`, only entries at that very commit); a task merged after the built commit stays pending, and a failing git check is an error that leaves the record unchanged. `fanin deploy ready` names `run <r> of
  merged task <t> is still live; its fix is not deployed` for every live run of a pending task (wait class
  `activity`), also when the task is done. It is ready once those runs ended. A live run of any other task does
  not block: it survives the restart and is adopted (DP-9, RP-1 to RP-7). An unreadable record is an error, never
  ready. A drained self-deploy waits on it like on any other blocker: its `deploy_waiting` event names the run
  (`reason` `activity`). The snapshot's `deploy.pending` lists each pending task with its commit and `live_runs`.
- Source: —. Test: `internal/deploy/deploy_test.go`, `internal/deploy/blockers_test.go`,
  `internal/selfdeploy/selfdeploy_test.go`, `cmd/fanin/cmd_deploy_test.go`. Mark: CHANGES (new).

**DP-17**
- A deploy drain is one stored row (`deploy_drain`: start and deadline), so a restart keeps it. `StartDeployDrain`
  needs a span above zero (`ErrInvalid` otherwise), appends the daemon event `drain_started` and, while a drain is on,
  only moves its deadline and keeps its start. `EndDeployDrain` removes the row and appends `drain_ended` (detail
  `expired` at the deadline); without a drain it writes nothing.
- Source: —. Test: `internal/store/deploy_drain_test.go`. Mark: CHANGES (new).

**DP-18**
- Given: a deploy drain until a deadline (`fanin deploy drain --for`).
- Then: until the deadline the scheduler starts no worker, takes no auto answer of a stuck question and no auto resume
  of a pause with an expiry (FP-13); running workers, gate reads, reviews and every other activity continue. At the
  deadline the scheduler ends the drain by itself, records `drain_ended` with detail `expired`, and the held spawns,
  answers and resumes follow in the same loop. A restart keeps the drain and its deadline. The drain changes no
  restart predicate: `fanin deploy ready` still names only what DP-3, DP-5, DP-6 and DP-16 name, so it is ready
  outside a merge, a post-merge step and a spawn in flight (a gate read, review or verify still blocks it as before).
  An unreadable drain row ends the step as an error, never as "no drain".
- Source: —. Test: `internal/sched/deploy_drain_test.go`, `cmd/fanin/cmd_deploy_test.go`. Mark: CHANGES (new).

**DP-19**
- `fanin deploy drain --for <duration>` calls `POST /api/v1/deploy/drain` (owner, body `{"for": "2h"}`; 400
  `bad_request` for a duration that is not above zero) and prints `deploy drain until <RFC 3339 deadline>`, then
  `nothing in flight; fanin deploy ready decides the restart` or `in flight:` with one line per blocker `fanin deploy
  ready` names. A missing, zero, negative or unparsable `--for` or an extra argument is a usage error. The snapshot's
  `drain.deploy` (`since`, `until`) is present while the drain holds and absent otherwise.
- Source: —. Test: `cmd/fanin/cmd_deploy_test.go`, `internal/api/owner_routes_test.go`. Mark: CHANGES (new).
