# Install

## What you need

- A Linux host that runs `fanind`, with systemd for the unit below (by hand it runs without).
- On that host, on the `PATH` of the user that runs `fanind`: `git`, `gh` for GitHub projects, `claude` (Claude
  Code) and herdr, the terminal multiplexer the workers run in. A project with `worker_runtime: hc` needs hc
  0.1.22 or newer instead of herdr; `opencode` workers need the [sandbox](#opencode-sandbox). The release trigger
  also needs `docker buildx`. `fanin doctor` checks them.
- The forge tokens and one owner token (see [Secrets](#secrets)).
- Workers run on the host of `fanind`: a project with `loop: fanin` must have `host: local` for now. The API
  listens on `127.0.0.1:7420` by default; set `listen` to a private address only to reach the web UI from your
  network, and keep it off the internet.

## Build the binaries

With Go 1.26:

```sh
make build                      # writes bin/fanind and bin/fanin
sudo install -m 0755 bin/fanind bin/fanin /usr/local/bin/
```

With nix:

```sh
nix build github:polandy/fanin  # result/bin/fanind and result/bin/fanin
```

## Directories

```sh
sudo useradd --system --home-dir /var/lib/fanin --shell /usr/sbin/nologin fanin
sudo install -d -o root -g fanin -m 0750 /etc/fanin
sudo cp -r config/examples/. /etc/fanin/
```

- `/etc/fanin` is the config directory (see [Configuration](configuration.md)). The copy holds examples: edit
  `forges.yaml` and `worker-kinds.yaml`, replace the example files in `projects/` with your own, delete
  `triggers.yaml` unless you use webhooks or cron, and set `store: /var/lib/fanin/fanin.db` in `fanin.yaml`.
  A project is driven by fanin only with `loop: fanin`.
- `/var/lib/fanin` is created by the unit (`StateDirectory=fanin`) and holds the SQLite store and its
  `backups/`.

```sh
fanin config validate /etc/fanin   # prints ok with the project count
```

## Secrets

The config names secrets, it never holds them. Put them in `/etc/fanin/fanind.env`, which only root reads:

```sh
sudo install -m 0600 /dev/null /etc/fanin/fanind.env
sudoedit /etc/fanin/fanind.env
```

```
FANIN_OWNER_TOKEN=...
GH_TOKEN=...
GITEA_TOKEN=...
```

The names are the ones `owner_token_env` and each forge's `token_env` set. `fanind` refuses to start while the
owner token is empty and says which variable it looked for.

These tokens live only in fanind's own environment. No process fanind starts inherits them: a child gets `PATH`,
`HOME`, `USER`, `LOGNAME`, `SHELL`, `LANG`, `LC_*`, `TZ`, `TERM`, `TMPDIR`, `XDG_*`, `SSL_CERT_FILE`,
`SSL_CERT_DIR` and `GIT_*` (not `GIT_ASKPASS`) and nothing else from it. The one exception are fanin's own gh
calls: a GitHub forge's token reaches gh as `GH_TOKEN` for exactly those calls. Any other variable a tool needs
(an API key, `SSH_AUTH_SOCK`, a proxy) does not reach it through the `EnvironmentFile`; give the tool its
credentials in its own files under the service user's home (`claude` login, ssh key).

## Enable the unit

```sh
sudo cp deploy/systemd/fanind.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now fanind
systemctl status fanind
journalctl -u fanind -n 20      # shows "fanind: serving" with the address
```

Enable the daily backup of the store (see [Backup and restore](operation.md#backup-and-restore)); set `User=` and
`Group=` in `fanin-backup.service` to the ones of `fanind.service`:

```sh
sudo cp deploy/systemd/fanin-backup.service deploy/systemd/fanin-backup.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now fanin-backup.timer
systemctl list-timers fanin-backup.timer
```

systemd starts the unit with a bare environment: only `PATH` from the unit, the variables of the
`EnvironmentFile`, and `--config /etc/fanin`. Nothing is read from a home directory or a login shell. Adjust the
`PATH` line when the tools your workers need live elsewhere.

Claude workers run in the herdr server of the user that owns it, so `fanind` must run as that user: set `User=` and
`Group=` to it, drop `ProtectHome` and point `--config` and `EnvironmentFile` at that user's files. `gh` cannot read
a keyring login under systemd; put the GitHub token into the `EnvironmentFile` under the forge's `token_env`, and
fanin hands it to gh as `GH_TOKEN`.

The unit shares `/tmp` with the rest of the host (`ReadWritePaths=/tmp`, no `PrivateTmp`): fanind makes each run's temp
directory there and the workers, which run outside the unit, use it (see
[Temp directories of runs](operation.md#temp-directories-of-runs)). Do not set `PrivateTmp=true`; `fanin doctor` fails
its `unit-tmp` row when the unit has it. The user service of herdr or hc must have no private `/tmp` either.

### hc and herdr outside the unit

Workers survive a `fanind` stop or restart only when hc and herdr run outside the unit's cgroup. Run them as their
own user service (or a login session), never started by `fanind`'s unit: with a `KillMode` that kills the control
group, a stop would take the workers with it. For example `systemd-run --user --unit=herdr herdr server`.

Check it: `systemctl status fanind` must not list the `hc` or `herdr` server, and `systemctl --user status` shows
them under their own unit. `fanin doctor` does the same in its `service-cgroup` row: FAIL when a server sits in
`fanind.service`, warn when none is found.

### Stopping drains

A stop of the unit drains `fanind` (see [Stopping and draining](operation.md#stopping-and-draining)). Two settings
of the unit carry it:

- `KillMode=mixed`: SIGTERM goes to `fanind` alone, so the reviews, hooks and verify runs it started finish; only
  what is still running after `TimeoutStopSec` gets SIGKILL.
- `TimeoutStopSec=45min`: the longest activity `fanind` owns is a review, 30m by default; `drain_timeout` (40m)
  adds margin to that, and `TimeoutStopSec` adds 5m to `drain_timeout` for the cut and the exit. `drain_timeout`
  must stay below `TimeoutStopSec`; raise both together.

A `systemctl stop` or `restart` can therefore take up to 45 minutes while a review runs. Run `fanin drain` first
to see what is in flight.

## Remote worker hosts

A project with `loop: fanin` and `host: <name>` (or `hosts: [<name>, ...]`) runs its Claude workers on that host over ssh. `fanind` stays on the control
host, holds all credentials and does the pushing. Set up each worker host once:

1. **ssh key.** The user `fanind` runs as logs in to the host with a key and no prompt, and knows its host key:
   `ssh -o BatchMode=yes <address> true` succeeds.
2. **Programs.** `git`, `curl`, `claude` (logged in) and hc are on the host, and at `fanin_path` a `fanin` binary whose
   protocol number `fanind` serves (any build in that range; `fanind`'s own always is). No forge token and no git credential belong there.
   For a project that tracks files with Git LFS, `git-lfs` is needed on the host and on the control host, on the PATH of
   `fanind`'s unit. `fanind` copies the objects of a branch's new commits from the clone's `lfs/objects` on the host into
   the mirror and uploads them with its own credential before it pushes the branch. Leave `lfs.storage` unset on the host.
3. **hc.** On the control host run `hc machine add --name <name> <address>` with the name used in hosts.yaml; `hc machine ls`
   lists it.
4. **hosts.yaml.** Set `address`, `fanin_path`, `workdir` and a free `tunnel_port`
   ([hosts.yaml](configuration.md)). `fanind` keeps an ssh reverse tunnel from that loopback port to its own API, so the
   host's sshd must allow remote forwarding (`AllowTcpForwarding`).
5. **Mirror.** On the control host clone each project once as a bare mirror under the state directory, as `fanind`'s user;
   that user's git credential must reach `origin`. Pushes and reads of `origin` go through it:

   ```sh
   m=<store dir>/state/mirrors/<host>/<project>.git
   git clone --bare <origin url> "$m"
   git -C "$m" config remote.origin.fetch '+refs/heads/*:refs/remotes/origin/*'
   git -C "$m" fetch origin
   ```

6. **Project.** Set `host: <name>`, `loop: fanin` and `worker_runtime: hc`; `path` is the clone's path on the host, which
   `fanind` creates when missing; `host_paths` gives one host of a list another
   ([Paths per host](configuration.md#paths-per-host)). Then restart `fanind`.

Security: the tunnel's port on the host's loopback is open to every local user there, and only the run token guards
the API behind it. Use hosts whose users you trust with the workers' work.

`fanin doctor` prints a `remote-host` row per worker host and, with a `host_check`, a `host-toolchain` row per
project and host; each failure names its fix.

`fanin status` shows each worker host's state; workers start there once it is `up`
([hosts.yaml](configuration.md)).

`fanind` removes the worktrees, branches, terminals and run directories (`<workdir>/runs/<run>/`) of ended tasks on the
host as it does on its own ([Worktrees and logs](operation.md#worktrees-and-logs)). While the host is not `up` it removes
nothing there and goes on once it is.

## Opencode sandbox

Opencode workers run as the sandbox user `aiagent` in its clone `/srv/aiagent/<project>`; fanind calls `sudo -n`,
so a password prompt is an error that names the missing line. Give the daemon's user these NOPASSWD commands, and
add the sandbox clone to each opencode project's checkout as the remote `aiagent`:

```sh
# /etc/sudoers.d/fanin-opencode (edit with visudo -f)
fanin ALL=(aiagent) NOPASSWD: /usr/bin/git, /bin/sh, /usr/local/bin/oc-sandbox
git -C <project checkout> remote add aiagent /srv/aiagent/<project>
```

fanind writes the launcher shim to `oc-bin/` next to the store. Leftovers in a sandbox clone stop the next spawn
("is not clean"): move them out, never delete them.

## Branch protection

fanin merges a PR only after both required checks are green. Set them as required on the base branch of every
project.

GitHub: Settings → Branches → Add classic branch protection rule for `main` → Require status checks to pass →
add `ci` and `fanin/review`; also require the branch to be up to date and block force pushes.

Gitea or Forgejo: Settings → Branches → Add rule for `main` → Enable status check → add `ci` and `fanin/review`
as patterns; disable force push.

`ci` is your CI job; `fanin/review` is the status fanin's review run posts once `ci` is green on the PR head
(`review_skill`, `review_model` and `review_timeout` in the project file). A head that only merges `main` into a
reviewed head without conflicts gets `fanin/review` without a new run; `ci` still has to pass on it. fanin takes a review
only from the comment its own review run posts: comments of anyone else, or of an app, never count. A
"not ready" review comment that the review's own GitHub login posts by other means while a review runs is never the verdict, but
it holds the PR back. A "not ready" stays on a commit even when the review run then fails: push a fix, or let the next review
clear its blockers. The names `fanin/...` are
fanin's own: a workflow job or app check named so keeps the PR red until you rename it. After an upgrade from a version
without this rule, open PRs with a ready review are reviewed once more. `fanin doctor` reads the classic rule
only, so a ruleset shows as a `FAIL` row. To enforce `--allow` scopes, add `fanin/scope` as a required check too;
fanind posts it on every PR head it gates, success for a task without a scope. A check that never reports keeps the PR blocked (Gitea projects end in
`NOCI` after `gate.gitea.noci_after_polls` polls without a status).

A Gitea project without an Actions runner can require fanin's own verify instead: after a verify tier ran on a clean
head (the push guard runs it before each push), fanind posts one status per `verify` entry on that head once it is a
PR head, `fanin/verify/<name>` (with `quality.mirror` the one entry is `fanin/verify/mirror`). Require them as
`fanin/verify/*` or by name. Before every merge fanind reads the rule's required status checks and compares them with
the head's statuses; a missing or failed one stops the merge and asks you with the missing names, and `retry gate`
merges once they are posted. A Gitea 405 for required checks is answered the same way. fanind never force-merges and
never edits branch protection.

## Upgrade

`scripts/upgrade.sh REF` builds the git ref in a throwaway worktree, validates the installed config with the new
`fanin`, installs `fanin` and `fanind` (each renamed into place from a temp file; the previous ones stay as
`fanin.prev` and `fanind.prev`), restarts the unit and waits until `GET /api/v1/health` reports the new version. If
it does not within the timeout, the script puts the previous binaries back, restarts again and exits 1. A failed
build or an invalid config installs nothing. Two more checks follow a healthy restart, and a failure of either rolls
back the same way, exits 1 and names the check:

- **PATH check:** the new `fanin doctor` must not fail a `daemon-path` row, that is every tool fanind runs must
  resolve on the PATH of the unit.
- **Worker adoption check:** every run that was `starting`, `working`, `stalled` or `reported` before the restart
  (read from `GET /api/v1/snapshot`) must be live again within the health timeout. A failed or missing run fails
  the check. With no live run before the restart it prints that it was skipped.

The rollback waits until health reports the previous version. If it does not, the script exits with a message that
names the unit and tells you to fix it by hand. A good upgrade keeps `fanin.prev` and `fanind.prev` as the rollback
of the next one. The daemon need not be idle: a restart changes no task.

```sh
scripts/upgrade.sh --bin-dir /usr/local/bin --config /etc/fanin --url http://127.0.0.1:7420 \
  --systemctl "sudo systemctl" origin/main
```

The script replaces binaries only, never the unit. A unit installed with `PrivateTmp=true` (the shipped one had it
before runs got their own temp directory) must be changed before you upgrade, else each worker gets a `TMPDIR` that does
not exist for it. In `/etc/systemd/system/fanind.service` replace the line `PrivateTmp=true` by `ReadWritePaths=/tmp`, then:

```sh
sudo systemctl daemon-reload
sudo systemctl restart fanind   # the upgrade's own restart does it too
fanin doctor                    # the unit-tmp row must say ok
```

Every setting is a flag or an environment variable, never read from the repo:

| Flag | Variable | Default |
| --- | --- | --- |
| `--bin-dir` | `FANIN_BIN_DIR` | required |
| `--config` | `FANIN_CONFIG` | required |
| `--url` | `FANIN_URL` | required; the base URL of `fanind` |
| `--unit` | `FANIN_UNIT` | `fanind` |
| `--systemctl` | `FANIN_SYSTEMCTL` | `systemctl` |
| `--repo` | `FANIN_REPO` | the repository that holds the script |
| `--timeout`, `--interval` | `FANIN_HEALTH_TIMEOUT`, `FANIN_HEALTH_INTERVAL` | 60 and 1 seconds |

`make build` stamps the version from `git describe`. See it with `fanin version`, in the `version` field of
`/api/v1/health` and `/api/v1/snapshot` (next to the `commit`), on the first line of `fanin status`, and as the
metric `fanin_build_info{version="...",commit="..."}`.

### Self-deploy after a merge to fanin's own repo

A merge to the daemon's own repository leaves the running daemon behind the merged head. Make the step explicit:

1. Set `post_merge_hook` of the fanin project to `scripts/deploy-self.sh record` with `FANIN_STATE_DIR` set to the
   daemon's state directory (the `state` directory next to the store). It fetches the repo and records `origin/main`
   as the merged head; it does not restart anything.
2. Let fanind trigger `scripts/deploy-self.sh deploy` after each merge (`self_deploy` in `fanin.yaml`, below), or run
   it by hand. It records the merged head, runs
   `fanin drain` (an older `fanin` without it is warned about and skipped), waits until `fanin deploy ready`
   succeeds (`FANIN_IDLE_TIMEOUT`, default 2700 s, then it fails, names the blocker and upgrades nothing), runs
   `upgrade.sh` on exactly that commit and records it as deployed.

   fanind may be restarted at any time except while it does work of its own. `fanin deploy ready` names exactly
   those and nothing else, one reason each: a task in `post_merge` (its hook would be cut off), a live project lock
   (a merge is in flight), a run in `starting` (its spawn is in flight; a restart would fail it and spawn the task
   again), a run that is not over of a task that merged since the last deploy (its fix is not deployed yet), and
   every review, gate read, pre-go check, picker, plan, post-merge hook and verify run in flight. While
   verify runs are in flight, `fanin drain` refuses only new ones and everything else goes on; once they have ended,
   none of the other work starts anew either, so the wait ends. Live workers keep running in their own terminals and
   are adopted after the restart, with their stall and nudge timers, open questions, gates and loop state; a merge
   cut off anyway is checked against the PR before anything merges again, and events recorded while fanind was down
   are applied once. A
   deploy script of your own therefore waits only on `fanin deploy ready` (exit 0, prints `ready`; otherwise it
   lists the blockers on stderr) and needs no check for live tasks or runs: such a check would wait for hours on
   work the restart does not disturb. `fanin deploy idle` is the former name of the same check.
   A live run of any other task blocks nothing. The record behind this is the `pending` list in `deploy.json`:
   `deploy-self.sh record` adds the merged task (from the hook's `FANIN_TASK_ID`), a recorded deploy clears the list,
   and the snapshot's `deploy.pending` shows it. An unreadable record is an error, never ready.
3. `fanin status` and `fanin overview` show `deploy: BEHIND head: running <a>, merged <b>` while the daemon runs an
   older commit, and `deploy: running <a> is the merged head` once it caught up. While the deploy waits (for example
   on `self_deploy.min_interval`) a second line `deploy: waiting (<reason>): <detail>` follows. The snapshot's
   `deploy` object carries the same, the wait in `deploy.wait`.

With `self_deploy` set, fanind runs the command once a merge of that project has landed and no merge or post-merge
step of it is in flight, within 30 s; with `min_interval` set it waits until that long after the last deploy. The command runs through
`sh -c` in the state directory with `FANIN_STATE_DIR` set, and must detach the deploy, because the restart stops everything in fanind's cgroup. A
oneshot unit that runs `deploy-self.sh deploy` as fanind's user (with the environment above) is one way:

```yaml
self_deploy:
  project: fanin                       # the project of fanin's own repo
  command: systemctl start --no-block fanin-self-deploy.service
  retry_after: 20m                     # optional; wait after a failed deploy before the next try
  min_interval: 2h                     # optional; merges deploy together at most this often (default 0, off)
  verify_hold_max: 5m                  # optional; then the drain asks the hosts to end the verify steps running (default 5m)
```

A drain first holds new verify runs while verify runs are in flight. In that hold no verify step starts. A
`fanin_verify` or push that waits for the host lease, or stands between two steps, answers `draining` at once. A step
that is running ends by itself and keeps its verdict. `verify_hold_max` bounds the wait, for every drain (`fanin
drain` or a self-deploy). When it passes, fanind runs the kill script on each running step's host, as it does for the
step of an ended run. The call then answers `draining` with no verdict: it is no failed verify and no fix round. The
lease, the drain's count and `fanin deploy ready` change only when the step's command has returned, so a kill that
fails leaves the hold as it was until the step ends or reaches `verify_timeout`. fanind stores nothing about a
refused call. The worker's `fanin_verify` and `fanin_push` wait and send again every 30 s, for up to an hour, and
answer once fanind is back.

The fanin project's events show each step: `deploy_waiting` names what the deploy waits on (`merge`,
`post_merge`, `activity`, `spawn`, `build`, `retry` or `interval`, the last when `min_interval` holds the deploy
back), `deploy_started` and `deployed` carry the wait in seconds,
and `deploy_failed` says `command` (the command failed) or `not_restarted` (the build or a check failed, or the
restart stayed blocked for an hour). A failed deploy is tried again after `retry_after`. A fanind without its
commit stamped (not built by `make build`) logs `self-deploy is off` and triggers nothing.

Before the swap `upgrade.sh` builds the commit, validates the config, runs the new `fanin doctor` and, when
`FANIN_SMOKE` names one executable (a script, no arguments), that spawn smoke check (it gets the new build in
`FANIN_NEW_BIN_DIR`); any failure installs and restarts nothing. After the restart a missing health version, a failed PATH check or a live run that is not adopted restores
the previous binaries. `deploy-self.sh` skips a merge, and does not record it as the merged head so `BEHIND` stays
quiet, that changes none of `FANIN_DEPLOY_PATHS` (default `cmd internal pkg web go.mod go.sum Makefile`) since the
deployed commit, and runs `FANIN_DEPLOY_EVENT_CMD deployed <commit>` after a deploy to report it.

`deploy-self.sh` takes `FANIN_STATE_DIR` (required), `FANIN_REPO`, `FANIN_REF` (default `origin/main`),
`FANIN_CLI` (default `fanin`), `FANIN_DEPLOY_PATHS`, `FANIN_DEPLOY_EVENT_CMD`, `FANIN_IDLE_TIMEOUT`,
`FANIN_IDLE_INTERVAL` and the variables of `upgrade.sh`.
