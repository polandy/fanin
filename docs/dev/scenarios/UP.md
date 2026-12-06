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
- `fanin drain` puts fanind into drain without stopping it (RP-16, RP-20) and prints what is still in flight, or
  `drained`; an unreachable fanind fails. `deploy-self.sh deploy` calls it before it waits on `fanin deploy ready`; a
  failed drain (an older fanin) is a warning, and deploy ready still guards the restart.
- Source: —. Test: `cmd/fanin/cmd_drain_test.go`, `internal/upgrade/deploy_self_integration_test.go`. Mark: CHANGES (new).
