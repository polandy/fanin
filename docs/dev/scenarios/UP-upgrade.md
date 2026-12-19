## Upgrade

The upgrade script and its checks ([install](../user/install.md#upgrade)).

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
