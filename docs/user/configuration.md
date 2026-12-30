# Configuration

`fanind` reads one directory, passed with `--config` or `$FANIN_CONFIG`. Every file is checked against a JSON
Schema at start: an unknown key, a wrong type, a retired key or a name that points nowhere stops `fanind` with
the file, the key path, the rule and the fix. A full example is in `config/examples/`; the keys and their
defaults are listed below.

```
config/
  fanin.yaml          # daemon settings and project defaults (required)
  hosts.yaml          # remote worker hosts
  forges.yaml         # GitHub and Gitea forges
  worker-kinds.yaml   # claude, opencode, headless: models and the picker
  triggers.yaml       # webhooks, cron entries and release deploys
  projects/
    alpha.yaml        # one file per project; the file name is the project name (not `global`)
```

## fanin.yaml

```yaml
listen: 127.0.0.1:7420              # keep it on loopback or a private network
store: /var/lib/fanin/fanin.db      # SQLite file; a relative path is relative to this directory
log:
  format: json                      # json (default) or text
  level: info                       # debug, info (default), warn or error
owner_token_env: FANIN_OWNER_TOKEN  # the variable that holds the owner token
owner_confirm_token_env: FANIN_CONFIRM_TOKEN  # the variable that holds the confirm token, which approves go and cancel; not the owner token
queue_token_env: FANIN_QUEUE_TOKEN  # optional; a token that may only add tasks (fanin task add), nothing else
metrics_token_env: FANIN_METRICS_TOKEN  # optional; a token that may only read GET /metrics, for Prometheus
drain_timeout: 40m                  # optional; how long a stop waits for work in flight, below TimeoutStopSec
self_deploy:                        # optional; deploy merges of fanin's own repo onto fanind
  project: fanin                    # a project of projects/
  command: systemctl start --no-block fanin-self-deploy.service  # must detach; runs in the state directory
  retry_after: 20m                  # optional; wait after a failed deploy (default 20m)
  min_interval: 2h                  # optional; least time between two deploys (default 0, off)
notify:                             # optional push channel for owner questions
  kind: signal                      # log (default), signal or webhook
  signal_number: "+15550100"        # your own number: signal-cli account and the only recipient
  ui_url: https://fanin.example/ui  # base URL of the web UI; the note links to <ui_url>/#/task/<id>
  prefix: "[nuc/fanin]"             # optional; default [<hostname>/fanin]
redaction:                          # optional; added to the built-in filter of forge posts
  hosts: [ci.example.com]              # host names replaced by <host>, also inside links
  patterns:                         # regular expressions, run after the built-in ones
    - {match: 'ticket-(\d+)', replace: 'T-$1'}
models:
  aliases:                          # optional; name a worker reports -> canonical model name
    opus: claude-opus-5-6
prices:                             # optional; dated USD per million tokens, for the USD-eq
  - {model: claude-opus-5-5, from: 2026-11-01, input: 4, cache_write: 5, cache_read: 0.2, output: 20,
     checked: 2026-12-05}           # checked: optional; the day you last compared the price with the provider
  - {model: claude-opus-5-6, from: 2026-12-21, input: 4, cache_write: 5, cache_read: 0.2, output: 20}
subscription:                       # optional; the monthly fee you pay, prorated per day in Stats > Cost
  - {from: 2026-11-01, monthly_usd: 200}   # holds from its day until the next entry's; fee above 0, one per day
stats:                              # optional; what the stats API judges against, every key optional
  targets:                          # {min, max} per measure; cycle times as durations
    cycle_time_p50: {max: 45m}
    cycle_time_p85: {max: 2h}       # the service level expectation: 85 % of merges within 2 h
    first_review_ready_ratio: {min: 0.60}
    zero_touch_ratio: {min: 0.40}
    touch_free_ratio: {min: 0.40}
    tokens_per_merge: {max: 1500000}
    ci_red_ratio: {max: 0.10}
    slot_utilisation: {min: 0.35, max: 0.80}
  regression: {relative: 0.20, min_sample: 20}
  sonnet_candidate: {max_diff_lines: 100}
telemetry_retention: 336h           # optional; how long heartbeats and headless token readings stay (default 14 days)
event_retention: 2160h              # optional; how long a finished task's events stay (default 90 days, 0s = keep all)
archive_after: 336h                 # optional; how long a finished task stays in the live store (default 14 days, 0s = off)
event_rate:                         # optional; the alarm on a runaway event writer
  max_per_type: 1000                # events of one type per window that raise one owner notice (default 1000)
  window: 10m                       # the sliding window (default 10m)
store_budget:                       # optional; the database size alarm
  size_mb: 500                      # database file budget in MiB (default 500)
  wal_mb: 64                        # WAL budget in MiB (default 64)
  growth_per_day_mb: 50             # growth of file and WAL per day in MiB (default 50)
forge_calls:                        # optional; the limit on GitHub calls
  max_concurrent: 4                 # gh calls at once across all GitHub forges (default 4)
  min_spacing: 250ms                # least time between two call starts (default 250ms)
  secondary_retries: 3              # retries of a secondary rate limit before the gate waits for the reset (default 3)
  pr_view_ttl: 10s                  # how long a PR view is reused (default 10s)
api:                                # optional; bounds of the event streams and waits
  max_streams: 32                   # SSE streams and fanin wait calls open at once (default 32)
  stream_write_timeout: 30s         # a client that takes no data this long is cut off (default 30s)
  live_viewers: 3                   # live views of running workers in the web UI open at once (default 3)
defaults:                           # project settings every project inherits
  review_skill: /pr-review
metrics:                            # optional
  prometheus:
    enabled: false                  # true serves GET /metrics (see Metrics token and Prometheus); off answers 404; live-reloadable
```

`stats` sets the targets and the regression rule the stats summary judges each figure by; the values shown are the
defaults and the key is live. A figure without a target is `not_judged`. One with a target is `too_little_data` below
`min_sample` samples, `missed` outside its target and `regressed` when it got more than `relative` worse than the
window before. A bad value, an unknown measure or a `min` above its `max` is an error.

`sonnet_candidate.max_diff_lines` is the largest diff, in changed lines, of a merged PR that the token cost report and
the Stats view flag as "likely solvable by sonnet": the PR ran mostly on an opus model, needed no fix round and its
diff is known and at most this many lines. A merge whose diff size was not recorded is never flagged. Lower it to
flag fewer PRs, raise it to flag more.

`telemetry_retention` is how long fanind keeps heartbeats, hook beats and headless token readings row by row. Once
a day older rows are summed per day (heartbeats per run, tokens per project and model) and deleted. Events (see
`event_retention`), the token ledger and everything else stay. Zero or unset is the default, 14 days; the key is live.

`event_retention` is how long the events of a done or canceled task stay after it finished. Once a day older ones
are deleted, a whole task at a time. The task, its runs, its questions and its statistics stay, and the task page,
`fanin task events` and the API say "older events pruned" where the history begins. Events without a task (config
reloads, deploys) go after the shorter of this and 30 days; the newest of each kind and the host capacity changes
stay. Unset is 90 days, `0s` keeps every event; the key is live.

`archive_after` is how long a done or canceled task stays in the live store after it finished. Once a day older
ones move, a whole task at a time, into `archive/` beside the store file: one compressed file per project and month.
A task stays while it belongs to a milestone or something live still names it. Its statistics, its token costs and
its verify runs stay in the store, its id stays taken, and `fanin task show`, the API and the task page read it from
the archive by id; lists show only the live store. Unset is 14 days, `0s` turns archiving off; the key is live. See
[Backup and restore](operation.md#backup-and-restore) for the archive files.

`forge_calls` keeps fanind's GitHub calls below the account's rate limits. At most `max_concurrent` `gh` calls run at
once, across all GitHub forges, and two starts lie at least `min_spacing` apart. A secondary (burst) rate limit is
retried after GitHub's `retry-after`, else after one minute doubled per try, up to `secondary_retries` times. If it
persists, the gate waits for the reset like for the hourly limit and asks no question. The file list, commits and diff
of a PR are read once per head; a PR view is reused for `pr_view_ttl`. Every five minutes the log line
`forge: API calls` shows the points left and the calls per operation. Restart `fanind` after a change.

`event_rate` guards the database against a runaway event writer. Every minute fanind counts the events of the last
`window` (default `10m`) per type; a type with more than `max_per_type` (default `1000`, at least 1) raises one
notice through the notify channel naming the type, the count and the top project and task, and records an
`event_rate_exceeded` event. The notice comes again only after the type fell back to the limit. A normal day stays
far below the default. Restart `fanind` after a change. `fanin doctor` lists the events of the last hour per type and
the database size.
Besides this alarm, the store cuts the writer off by itself, with no key to set: past 120 events of one observation
type (such as `progress` or `queue_waiting`) for one task within a minute, it drops the rest, records one
`event_suppressed` per type, task and minute, and sends the same notice. Events that carry state, such as
`task_state`, `merged` or a hold, are never dropped.

`store_budget` watches the size of the database (the key sits beside `store`, which stays the path). Every minute
fanind measures the file, the WAL and the growth per day; one passing its budget raises one notice through the
notify channel and makes `GET /api/v1/health` answer `degraded` with the number. The notice repeats at most once a
day. Each value is a whole number of MiB, at least 1. Restart `fanind` after a change. What to do on the alarm:
[Database size](operation.md#database-size).

`api` bounds the long-lived connections of the API: the event streams of the web UI and `fanin events`, and the
long polls of `fanin wait`. At most `max_streams` (default 32, at least 1) are open at once; the next one gets 503
with `Retry-After: 5` and a message naming `api.max_streams`, and `fanin wait` retries it. Each write to such a
connection must finish within `stream_write_timeout` (default `30s`), so a client that stops reading is cut off and
frees its slot. `/metrics` shows `fanin_api_streams_open` and `fanin_api_streams_refused_total`.
`live_viewers` (default 3, at least 1) caps the live views of a running worker that the web UI's Live button opens;
each one reads the worker's screen once a second while it is open, so the cap bounds that load. The next view is
refused with "Full" and can be tried again. Restart `fanind` after a change.

`drain_timeout` (default `40m`) bounds how long a stop of `fanind` waits for its reviews, gate reads, hooks and
verify runs in flight before it cuts them (see [Stopping and draining](operation.md#stopping-and-draining)). It
must be above zero and below the unit's `TimeoutStopSec=45min`, else `fanind` does not start
(`drain-timeout` names the rule). Raise both together if your reviews run longer.

`self_deploy` makes fanind run `command` after a merge of `project` reaches its base, once no merge or post-merge
step of it is in flight; see [Self-deploy](install.md#self-deploy-after-a-merge-to-fanins-own-repo). The project must
be configured (`project-known`), the command set, `retry_after` a positive duration and `min_interval` zero or more.
With `min_interval`, merges that arrive less than that after the last deploy wait (`deploy_waiting` `interval`) and
deploy together; a retry after a failed deploy is not delayed. Unset, nothing is triggered.

PR titles and bodies, comments, review texts and status descriptions that `fanind` posts to a forge never carry
local detail: absolute paths (`<path>`), `~/` paths (`<home>`), `file://` URLs (`<file-url>`) and private IPv4
addresses (`<private-ip>`) are always replaced, plus the `redaction.hosts` and `redaction.patterns` you add. http(s)
links and relative paths such as `internal/forge/x.go` stay. A pattern that does not compile stops `fanind` at
start with the key named.

`prices` entries name the canonical model the token ledger shows; `from` is the UTC day a price starts, and each
booking is priced at the entry in force that day. Add a new entry on a price change; keep the old one. A model
without an entry shows `USD-eq unpriced`, never 0. Enter your own list prices; fanin ships none. `models.aliases`
maps the names workers report (and the empty name, which is `unknown`) to the canonical name; an alias may not point
at another alias or at itself. Both are live; at start fanind renames and prices the existing ledger. The `prices`
map of earlier versions (model to prices) is no longer read: convert it to the list, each entry with a `from` day.

With `notify.kind: signal`, `fanind` sends a Signal note to your own number whenever a task asks a question: the
prefix, the question and the link to the task page, at most 600 characters. `signal-cli` must be registered for
that number; `signal_cli` names another program. A failed send is logged as a `notify_failed` event and the
question stays open. The number is never logged. With the default `log`, the note only goes to the log.

With `notify.kind: webhook`, `fanind` POSTs each note as JSON to `webhook_url`, so a push service or a messenger
gateway can deliver it without a local client binary. `ui_url` is required, `prefix` and the 600-character limit
work as for Signal.

```yaml
notify:
  kind: webhook
  webhook_url: https://ntfy.example/fanin   # http or https; may hold credentials, never logged
  webhook_body: '{"topic":"fanin","title":"{{.Project}}","message":"{{.Message}}"}'   # optional
  webhook_header: Authorization             # optional, with webhook_header_env
  webhook_header_env: NTFY_AUTH             # the variable that holds the header value
  ui_url: https://fanin.example/ui
```

`webhook_body` is a Go `text/template` that must render JSON; the default is `{"text":"{{.Message}}"}`. The
fields are `Message` (prefix, text and link, cut to the limit), `Text`, `Link`, `Prefix`, `Project` and `TaskID`;
each is already JSON-escaped, so put it inside a JSON string. `webhook_header` and `webhook_header_env` go
together; `fanind` refuses to start when the variable is empty, or when the URL or the template is invalid. A send
that gets a non-2xx answer, no answer or none within 10 seconds fails; the log and the `notify_failed` event name
the status code or the cause, never the URL, its credentials or the header value.

With `notify.kind: ntfy`, `fanind` pushes every owner event to an [ntfy](https://ntfy.sh) topic: a new question, a
task that failed or needs you, a PR ready for your go, and a ci hold set or lifted. Each message names the project,
the task and a one-line reason, and tapping it opens the task page of the web UI (`<ui_url>/#/task/<id>`; after an
expired sign-in the UI returns there). You answer in the web UI; the message has no buttons and no token.

```yaml
notify:
  kind: ntfy
  ntfy_url: https://ntfy.example          # the ntfy server; may hold credentials, never logged
  ntfy_topic: fanin-owner
  ntfy_token_env: NTFY_TOKEN              # optional: the variable that holds the access token
  ui_url: https://fanin.example/ui
```

A blocked project (hold set), a failed task and a task that needs you are high priority, a PR ready for go is
default, a hold lifted is low. The same open item is sent once until its state changes. When ntfy cannot be
reached, the send is logged and retried with a growing pause (5 seconds up to 5 minutes); nothing is dropped and
the scheduler never waits for it. Without `kind: ntfy` nothing is pushed, and `fanin doctor` shows the `notify` row
as `skip` (off), not as failed.

## hosts.yaml and forges.yaml

```yaml
hosts:
  host-a:
    address: host-a.example.com     # `local` (this host) is built in; do not list it
  orchestrator:
    address: orch.example.com
    observe: true                   # shown in the Hosts tab only; no project may use it
```

An `observe: true` host appears in the fleet view with its agents and load but never takes a worker: a project that
names it in `host` or `hosts` is refused at load (rule `host-observe-only`). Use it to show the machine that runs your
orchestrator agent. The hosts are read through `hc`, so each needs an entry in `hc machine ls`.

### Labels and needs

A project may list several hosts, and hosts may differ. A label says what a host offers; a need says what a
project's tasks require, like the `runs-on` of a CI runner. A task starts only on a host that has every label it needs
([several hosts](#a-project-on-several-hosts)); no priority, fix lane or `start now` passes that.

`os:linux`, `os:darwin`, `arch:amd64` and `arch:arm64` are measured by fanind: name them in needs, but do not write them
as labels. A host counts as having them from its first reading on. Every other label (`docker`, `browser`, `gpu`, `fast-disk`, any name of `a-z0-9_.-`, at most 63
characters) is your statement, in `hosts.<name>.labels` or, for `local`, `local_labels` in `fanin.yaml`:

```yaml
# fanin.yaml
local_labels: [docker]
# hosts.yaml
hosts:
  host-a: {address: host-a.example.com, labels: [docker, gpu]}
# projects/alpha.yaml
hosts: [host-a, local]
needs: [docker]                                    # every task
needs_rules: [{label: macos, needs: [os:darwin]}]  # tasks labelled macos
host_check: "go version && golangci-lint version"
```

A project whose `needs`, alone or with a rule's, no listed host states is refused when the config is loaded. `os:`
and `arch:` needs are not judged then. `fanin doctor` warns when a stated `docker` label has no working
`docker info`, or a stated `browser` has no `chromium`, `chromium-browser` or `google-chrome` on PATH.

With a `host_check`, tasks of the project start only on hosts where the command exited 0. fanind runs it on each listed
host when it starts and whenever the host comes up, and again every 5 min while it does not pass. Until the first run has
ended, no task starts there. This and `needs` also hold for a project with one host.

### Paths per host

A host may keep the clone, or the runs' worktrees, somewhere else:

```yaml
# projects/alpha.yaml
path: /srv/src/alpha
hosts: [local, host-a]
host_paths:
  host-a:
    path: /data/src/alpha
    worktree_dir: /data/worktrees
```

A task's worktree, git commands and worker use the paths of the host the task is on. A host without an entry, here
`local`, uses `path` and `worktree_dir`. What fanind reads for itself (review and picker checkouts, the CI mirror, the
sweep of `worktree_dir`) takes the entry of `local`, else the project's own; a project whose first host is remote
reads its bare mirror, as without `host_paths`. A change needs a restart. Before you move the clone or the worktrees
of a host, let its tasks finish: fanind looks for them under the new paths.

With `host_paths` two projects must stay apart on every host both use: not the same clone, no clone or worktree dir
inside the other project's clone, and not the same worktree dir when their clones have the same directory name (rule
`host-paths-apart`). The error names both projects, the host and the key to change.

A project with any remote host in its list follows the remote rules for all of them: `loop: fanin` needs
`worker_runtime: hc` and Claude kinds only. A `verify_run` needs `local` as the first entry of `hosts`
(see [Verify run](#verify-run)).

Keys for a remote worker host, one that a `loop: fanin` project lists in `host` or `hosts` (setup:
[Remote worker hosts](install.md#remote-worker-hosts)):

```yaml
hosts:
  host-a:
    address: host-a.example.com
    fanin_path: /usr/local/bin/fanin   # the fanin CLI on the host
    workdir: /srv/fanin                # run directories on the host
    tunnel_port: 7421                  # loopback port of the reverse tunnel, 1024 to 65535, unique per host
    mirror_dir: mirrors/host-a         # under the state dir; default mirrors/<host>; no absolute path, no ..
```

| Key | Default | Rule |
|---|---|---|
| `fanin_path`, `workdir` | none | absolute paths; a host needs all of `fanin_path`, `workdir` and `tunnel_port` once a `loop: fanin` project names it (rule `remote-host-keys`) |
| `tunnel_port` | none | two hosts with the same port are refused (rule `tunnel-port-unique`) |
| `mirror_dir` | `mirrors/<host>` | an absolute path or one with `..` is refused (rule `mirror-dir`) |
| `control_master` | `false` | `true` shares one ssh connection per host for 10 minutes, through a socket `ssh/<host>.sock` under the state dir |

A `loop: fanin` project on such a host also needs `worker_runtime: hc` (rule `remote-runtime-hc`), no `opencode`
kind or fallback (rule `remote-no-opencode`; an [endpoint kind](#endpoint-kinds) is accepted) and, with a `verify_run`, `local` as its first host (rule `verify-run-home-local`), and no `loop: fanin` project on another
host may have the same clone or worktree path, `host_paths` included (rule `remote-host-path`). Restart `fanind` after adding a worker host. These five keys are
restart-only: a reload that changes them is named in the answer and keeps the old value; `address` and `observe`
stay live.

`fanind` probes such a host every 30 s over ssh with `<fanin_path> host-probe` and shows its state in `fanin status`
and `snapshot.hosts`: `up`, `tunnel_down`, `unreachable` or `version_mismatch` (the host's `fanin` speaks no protocol
number that `fanind` serves; install `fanind`'s own build at `fanin_path`). The build versions need not be equal: an `up`
host of another build shows `other build <version>`. No run starts on a host that is not `up`; its queued tasks wait and its live runs show `unknown`.

The same probe reads the host's load: cores, 1-minute load, memory, swap-out, CPU ticks (Linux only) and the free and
total bytes of the filesystems of `workdir` and of the worktree dir of each project that lists the host. `fanind` reads
the host it runs on itself. A host gets its disk numbers from its second probe on; one with an older `fanin` stays `up`
and reports no load until `fanind`'s build is installed there.

What `fanind` does with these numbers is `placement.load` in `fanin.yaml`:

| Value | Effect |
|---|---|
| `off` (default) | the load plays no part in a start; of several hosts the one with the fewest live workers per core takes a new task |
| `observe` | every start goes ahead, and of several hosts the one with the lowest load per core takes a new task; `fanind` records each host that becomes full or has room again, and each start it would have held, as `host_load` events and in the metric `fanin_host_would_hold_total` |
| `enforce` | as `observe`, and a new task waits while its host is full or has no usable reading; the fix lane, `high` tasks (learn and curate tasks excepted) and start now pass a host full by its load or memory once per 3 min ([operation](operation.md#when-a-host-is-full)) |

Start with `observe` and look at the events of a week before you rely on the limits.

```yaml
# fanin.yaml
placement: {load: observe}
local_max_workers: 4        # workers on the host fanind runs on
# hosts.yaml
hosts:
  host-a: {address: host-a.example.com, max_workers: 6}
```

`max_workers` and `local_max_workers` (at least 1) count the live workers of all projects on a host: the runs that work.
A run whose task is gating, paused, waits for you or is after its merge does not count. Without them the limit is the
sum of `max_parallel` of the projects that may use it. All three keys are live on `fanin reload`.

```yaml
forges:
  github:
    kind: github
    token_env: GH_TOKEN
  gitea:
    kind: gitea
    url: https://git.example.com
    token_env: GITEA_TOKEN
```

For a project with `loop: fanin`, fanind reads its PRs and the checks of its base branch through this forge. A
GitHub forge goes through `gh`, which owns its login. A Gitea or Forgejo forge needs its token, or fanind refuses
to start.

A forge names its token one of two ways, never both: `token_env` (a variable, read once when `fanind` starts) or
`token_file` (an absolute path to a file that holds the token; leading and trailing whitespace is dropped).
The environment of a running process cannot change, so a rotated `token_env` token needs a restart. A `token_file`
is read again on every `fanin config reload`: write the new token into the file, then reload. A file that is
missing, unreadable or empty refuses the reload, naming the path, and `fanind` keeps the token it runs with; at
start it refuses to run. Keep the file outside every checkout and worktree, readable only by the user of `fanind`
(mode `0600`). Changing the path itself (`token_file` to another file, or to `token_env`) still needs a restart.

```yaml
forges:
  gitea:
    kind: gitea
    url: https://git.example.com
    token_file: /var/lib/fanind/secrets/gitea-token
```
 The repo is the `origin` remote of the project's checkout, so point `origin` at the forge.
On the owner's go, fanind squash-merges the PR through the same forge with the subject `<title> (#n)` and a body of
a short summary of the PR description (checklists, test plan and setup sections left out) followed by
`merge.trailers` and the trailers (`Spec-Unchanged`, `Co-Authored-By`, `Refs`) of the PR commits and of a trailer
block at the end of the PR description, without duplicates. The merge is bound to the head the gate passed: a push after the gate merges nothing and the PR
is gated again. A PR title without a Conventional Commit type (`feat`, `fix`, `docs`, `chore`, `refactor`,
`test`, `ci`, `build`, `perf`, `style`, `revert`) is not merged and goes to the owner. The
`post_merge_hook` runs with `sh -c` in `state/` next to the store, and `pre_go_check` keeps its throwaway
worktrees under `state/prego/`.

### Post-merge hook

While the hook runs, and after it fails, the project is held. A hook fails when it exits non-zero, runs past
`post_merge_hook_timeout`, or `fanind` stops inside it twice (the deploy state is then unknown). The hold stays until
`fanin hold lift <id>`; `fanin status` and `fanin overview` show it with the hook's last output line.

The hook gets these variables on top of fanind's environment:

| Variable | Value |
|---|---|
| `FANIN_PROJECT` | the project name |
| `FANIN_PR` | the merged PR number |
| `FANIN_MERGE_SHA` | the PR head the merge merged |
| `FANIN_TASK_ID` | the id of the merged task |
| `FANIN_HOOK_RUN_ID` | `<task id>-<merge sha, 7 characters>`, the same for every attempt of one merge |
| `FANIN_HOOK_ATTEMPT` | `1`, or `2` on the retry after a restart |

Contract: a hook must be safe to run twice for the same `FANIN_HOOK_RUN_ID`. When `fanind` restarts while the hook
runs, it runs the hook once more with `FANIN_HOOK_ATTEMPT=2` under the same hold; exit 0 lifts the hold, a failure
keeps it like any failed hook, and a second cut leaves the unknown-state hold. A hook that is not safe to run twice
sets `hook.retry: false`: a cut then leaves the unknown-state hold at once.

- `post_merge_fail: hold_merges` (the default) holds every further merge of the project; new workers still start.
- `post_merge_fail: stop_all` also starts no new worker of the project. Running workers go on and their PRs wait
  for the lift. The hold has kind `stop`, and a running hook already holds new workers back.

### Stopping behind the base

A worker with an open PR is refused its stop while its branch is behind the base. With `stop_requires_base:
overlap` (the default) that holds only when the forge reports the PR as conflicting or the commits the base gained
since the merge base touch a file the PR changes; a PR on other files may stop behind, so a merge does not force a
base merge and a new CI run on every other open PR. A red PR after a base change still gets the usual nudge, and
CI on the base catches semantic breaks. An unreadable git or forge answer refuses the stop. `always` refuses every
behind branch.

### Review checks

`review_checks` gives fanind's review of each PR head more evidence. The one kind is `render`: the project's CI
renders screenshots of the head and uploads them as an artifact; fanind never renders them itself.

```yaml
review_checks:
  - kind: render
    artifact: fanin-render   # default
    widths: [1280, 390]      # default; each width needs a file <name>-<width>.png
    max_files: 20            # default
    max_bytes: 20971520      # default, for the artifact and its files in sum
```

fanind downloads the newest unexpired artifact of that name from a run on the head, hashes each PNG and hands them
to the review, which must name every file on an `Inspected:` line. A missing artifact, a file that is no PNG, a
width without a file or a limit passed posts no review status; the gate keeps the PR red until the next try works.

`source_paths` lists the app code, its tests and their helpers:

```yaml
source_paths:
  - internal/**
  - cmd/**
  - "*_test.go"
```

A CI red that names a failing test on a PR whose changed files match none of them cannot come from the PR. If the
test passes on the base branch, or the PR was green on an earlier head, the test is nondeterministic: fanind queues
a fix task in the fix lane that asks for the root cause (never a retry or a longer timeout), parks the PR's task on
it and sends the worker no fix nudge. A PR that touches a listed path keeps the normal red path. Unset, the rule is off.

`review_skip_paths` lists low-risk paths whose PRs need no review run:

```yaml
review_skip_paths:
  - docs/**          # everything below docs/
  - "*.md"           # a file name in any directory
  - config/*.yaml    # a whole path
```

A PR whose changed files all match gets `fanin/review` ready without a run; CI still gates it.

The review runs without network, so fanind fetches the images of the PR body's `Screenshots` section itself and
hands the review local copies. It fetches https URLs only, from the hosts of `review_screenshot_hosts`, at most 10
images of at most 10 MiB each:

```yaml
review_screenshot_hosts:            # default: raw.githubusercontent.com, github.com/user-attachments/
  - raw.githubusercontent.com
  - github.com/user-attachments/    # host with a path prefix
```

A URL that answers no image (not https, another host, not 200, no image content type, too big) becomes a minor
review finding `screenshot <url>: <problem>`; it does not make the review not ready. The fetch sends no token, so an image
of a private repository answers 404.

If a CI check fetches every image of the PR body itself, name it in `review_screenshot_check`. Green on the reviewed
head, it proves the URLs the review sandbox could not fetch (another host, over the limit), and the review does not
report them. A red or missing check changes nothing.

```yaml
review_screenshot_check: screenshots   # the check's name on the PR
```

fanind reviews each PR head once, after its checks are green. After a fix push on a not-ready review, it reviews
only the diff since that review when the fix changes nothing but files the review named.
A project with a render check gets no carried review for a base merge.

### A project on several hosts

List the hosts in the project file; the control host is `local`:

```yaml
# projects/alpha.yaml
hosts: [host-a, host-b]     # instead of host: host-a
```

Before the restart that reads it:

- each worker host has its keys in `hosts.yaml` and the setup of [Remote worker hosts](install.md#remote-worker-hosts);
- the repository is cloned on each host at the project's `path`, or the one its `host_paths` entry names
  ([paths per host](#paths-per-host));
- the project's mirror for each worker host exists on the control host (`fanin doctor` names the
  `git clone --bare` for a missing one).

Then `fanind` starts each new task on one of the listed hosts that are up, have every
[needed label](#labels-and-needs) and passed the `host_check`:

- with `placement.load: observe` or `enforce` on the one with the lowest load per core, each start of the last 3 min
  counted as 2 cores; hosts within 0.1 of each other go by the fewest live workers, then by the order of the list;
- with `off`, or while no host has sent a reading, on the one with the fewest live workers for its cores.

So put the strongest host first: it fills up first when all are idle. When all are full, the task still starts, on the
one with the lowest load. A task keeps its host ([below](#the-host-a-task-keeps)). A host that is down or has no
mirror gets no new task, the others go on (the mirror of the first listed host is needed by all of them: `fanind`
reads the project through it), and `fanin why <task>` names the reason of each host when none takes the
task. The project stops starting work only while none of its hosts is up. `max_parallel` is the project's limit over
all its hosts together.

To go back to one host, write `host: host-a` (or a list of one) and restart `fanind`: new tasks start there, and
tasks that already started on another host finish there, so keep that host in `hosts.yaml` until they are done.

### The host a task keeps

A task keeps the host of its first run until `fanind` has removed its worktree and local branch there, which it does
once the task is done or canceled. Every later run of the task (a fix round, a handover, a resume) goes to that host,
also after you reorder `hosts` or change `host`; the change applies to tasks that have not started yet. A new task
that continues a branch starts on the host whose worktree has that branch, if the project still lists it.

A queued task that waits with `host <H> is not configured` keeps a host that is no longer in `hosts.yaml`. `fanind`
does not move it, since its work is in the worktree there. Either:

- add `<H>` to `hosts.yaml` again, list it in `hosts` of a project and restart `fanind`; the task goes on by itself; or
- give up the work on `<H>`: `fanin task cancel <task>` and queue the task again without its branch. The new task
  starts on a host of the list. The old worktree stays on `<H>` until `fanind` can reach that host again.

## Verify run

`verify_run` is opt-in. Without it nothing changes.

```yaml
verify_run:
  skill: verify-web         # directory under .claude/skills/ on the base branch
  required_for: ["web/**"]  # globs of changed files that need a run (the gate then waits for fanin/verify); default ["**"]
  host: local               # default local; a remote host fails the load
  timeout: 30m              # default 30m
  model: opus               # default: the worker's model
  maintain:                 # when fanind queues the skill's verify-maintain task
    schedule: "0 3 * * 1"   # weekly "M H * * D", fanind's local time; default Monday 03:00; off for none
    on_mapped_merge: true   # also after a merge that changes a path a feature maps; default true
    setup: npm ci           # run in the maintain worktree before the worker starts; default none
    setup_timeout: 10m      # default 10m
```

`skill` is required; an unknown key under `verify_run` is an error. `host` must be `local`: a remote host fails the
load with the key, the value and the fix. `fanin config effective <project>` shows the block with its defaults, and
`fanin doctor` adds the rows `verify-skill` (the skill dir exists on the base branch, else FAIL) and `verify-host`.
The key is separate from `verify`, the list of fast steps behind `fanin_verify`.

A project with `verify_run` can use worker hosts when `local` is the first entry of `hosts`, such as
`hosts: [local, build1]`: its tasks then run on any listed host. The verify run itself always runs on the control
host, in the project's clone there, on the exact head of the PR fetched from the forge; a head it cannot fetch gives no
verdict and the gate waits. A failed run sends the worker back with the findings wherever it runs; the evidence stays
on the control host. The skill's `verify-maintain` tasks run on the control host too. With a worker host first in
`hosts` the load fails (rule `verify-run-home-local`): put `local` first, or drop `verify_run`.

`maintain` is on by default once `verify_run` is set (see [Verify maintenance](operation.md#verify-maintenance)).
`schedule` takes only a weekly cron, `M H * * D` with D 0-7 (0 and 7 are Sunday), or `off`; another form or a
minute or hour out of range fails the load with `/verify_run/maintain/schedule`.
`setup` is the project's install command: a maintain worker starts in a fresh worktree without dependency
directories, and the skill's helpers cannot start without them. A failed or timed-out setup starts no worker and
pauses the task `env_broken` with the command's error.

What a verify skill may run: the run reads the repo, writes and edits files in the worktree and in its evidence
directory (`runs/<run>/evidence/<attempt>/`, added as a working directory), runs its own helper scripts at any depth below
`.claude/skills/<skill>/`, the git read commands (`status`, `diff`, `log`, `show`), and `make`, `go`, `npm`, `npx`,
`node`, `curl`, `sha256sum`, `mkdir`, `ls`, `cat` and `sleep`. It may never run `rm`, `gh`, `sudo`, `kill`/`pkill`
or a git write. Put any other tool the skill needs inside a helper script.

The run starts in the worktree with `EVIDENCE_DIR` set to its evidence directory. Helper calls a skill may use:

| Form | Example |
| --- | --- |
| relative, through bash | `bash .claude/skills/<skill>/helpers/start.sh` |
| relative, direct | `.claude/skills/<skill>/helpers/sub/drive.sh login` |
| absolute, either way | `bash <worktree>/.claude/skills/<skill>/helpers/start.sh` |
| after a `cd` into the worktree | `cd <worktree> && bash .claude/skills/<skill>/helpers/start.sh` |
| piped into an allowed tool | `.claude/skills/<skill>/helpers/start.sh 2>&1 \| cat` |
| redirect into the evidence directory | `... > <evidence dir>/start.log 2>&1`, by absolute path |

Refused, whatever follows: a `VAR=value` prefix (`EVIDENCE_DIR=... bash ...`), `export`, a `cd` outside the worktree,
a redirect through a variable (`> $EVIDENCE_DIR/x`), another skill's helpers, and any banned command in a compound
call (`cd <worktree> && git push`). Helpers take `EVIDENCE_DIR` and any other setting from the environment or their
arguments.

A call outside these rules is fanin's config error, not the skill's: the task goes to `needs_owner` at once with the
refused call (each call kept up to 500 characters in the stop hold's reason, which `fanin status` lists under `open:`) and a stop hold on
the project, and no maintenance task is queued.

## Explore

`explore` is opt-in, per project, never under `defaults`. Without it nothing changes.

```yaml
explore:
  tool: bombadil                 # required; the only tool
  launch: scripts/explore-up.sh  # required; prints the base URL of a fresh seeded instance
  cleanup: scripts/explore-down.sh  # required; removes the instance
  specs: [explore/login.ts]      # repo-relative spec files; default [] (the tool's default properties)
  schedule: "0 2 * * *"          # daily start as "M H * * *"; default 02:00
  time_limit: 20m                # per run; default 20m, at most max_time_limit
  max_time_limit: 2h             # default 2h, at most 24h
  launch_timeout: 5m             # default 5m
  deny_urls: []                  # regexes a launch URL may not match
  confirm: true                  # replay a new finding on a second instance
  keep_days: 30                  # days a finding's trace is kept
  keep_bytes: 2GiB               # per-host cap for kept traces
```

`launch` and `cleanup` take a list of arguments or one string, split on whitespace (no shell). The load fails, naming
the key, the value and the fix, for an unknown key, an unknown `tool`, a missing `tool`, `launch` or `cleanup`, a
`schedule` that is not a daily time, a bad duration, a `time_limit` above `max_time_limit`, a `specs` path that is
absolute or leaves the checkout, and a `deny_urls` entry that is no regexp.

## Quality

`quality` is opt-in. Without it nothing changes. The checks live in your repo and run without fanin; fanin knows the
mirror command, reads the report and guards the files that hold the checks.

```yaml
quality:
  preset: [go, shell]       # go, web-ts, php, nix, shell
  mirror: make ci           # the one CI mirror command; this or guard_paths is needed
  report: quality-report    # CI artifact that holds quality-report.json
  api_paths: ["pkg/**"]     # the API surface
  guard_paths: [Makefile, "quality/**"]  # loosening these needs your go
  promote_after: 2          # default 2
  nightly: [mutation]       # mutation, bombadil, formal
  auto_task_limit: 3        # default 3
  lesson_decay_weeks: 8     # default 8
  lesson_budget_bytes: 2048 # default 2048, 256 to 16384
```

The block needs `mirror`, a non-empty `guard_paths` or both; an unknown key under `quality` is an error. Without `mirror` the
project keeps its `verify` steps and `guard_paths` still holds loosenings for your go. `fanin config effective <project>` shows the block
with its defaults.

With `mirror`, a worker's `fanin_verify` and the push guard hook run that one command (timeout `verify_timeout`) instead of the
`verify` steps, and the worker prompt names it. `guard_paths` is enforced at the gate: a green PR whose diff loosens a matching file (a baseline number up, a rule
disabled, an exception added, a check step removed, or any change fanin cannot tell from one) turns RED with cause
`owner` and waits for your go for that PR; a tightening diff passes. A guarded lint suppression list (a file whose name ends in
`suppressions.json`, such as `eslint-suppressions.json`) passes as long as it only loses entries or lowers counts. To hold every change to a set of files, not only a loosening one, list
them in the repo file `gate.owner_paths_file` names. Renaming a file counts as changing it under its old path: moving
a file out of `guard_paths` or out of a listed path waits for your go too. A new head that touches a `guard_paths`
file, a listed path or the list file after a ready review is reviewed as a whole PR, not only on its new part.

Some files are protected in every project, also without a `quality` block or `gate.owner_paths_file`, and no setting
turns this off:

- A task's PR that changes, adds, deletes or renames a file under `.github/workflows/`, `.gitea/workflows/`,
  `.forgejo/workflows/` or `secrets/`, or the owner-path list file, always waits for your go.
- A task's PR that touches `Makefile`, `.golangci*`, `scripts/verify*`, `scripts/ci*`, `scripts/check-*` or `.claude/`
  waits for your go only when the change loosens something or fanin cannot tell; a tightening or a comment passes. Moving
  such a file away always waits. The feature maps `.claude/skills/verify-*/features/*.md` count as docs. Any changed text
  in other Markdown under `.claude/` waits, because agents follow it.

The forge does not show the diff of a very large PR (on GitHub above 300 files or 20,000 lines). fanin then goes by the
list of changed files: the PR waits for your go when it touches any of these files, a `guard_paths` file or a listed
owner path. It also waits when it changes only test files and Markdown docs, because fanin could not check whether it just
loosens test timing. Any other such PR merges as usual.

The worker is told at its push which files these are and to put them into a PR of their own. PRs a dependency bot opens
belong to no task and merge as before.

The owner-path list may have a checkable part, which the line `[checkable]` starts:

```text
internal/permission/
internal/guard/
[checkable]
internal/gate/
```

The entries above the line are yours alone to release; a path matching only entries below it counts as checkable, one a
second check may release. A path both parts match, and the list file itself, stay yours. Nothing releases a checkable path
yet: a PR on either part waits for your go. The line may stand once, and any other line in square brackets without a
slash is invalid.

Lessons: each review finding counts a hit on its rule as a lesson of the project (with the reviewer's one-line
`lesson`, if it gave one), and a milestone close counts one more for each rule found on two or more of its tasks. A
lesson not hit for `lesson_decay_weeks` moves to a cold archive; a new hit brings it back. The most-hit lessons go into
every worker prompt as a `Lessons from past reviews` block of at most `lesson_budget_bytes`; the rest wait in the
archive. A lesson whose rung is `compiler` or `check` never goes into a prompt: once it has `promote_after` hits,
fanin queues one high-priority task `check: enforce <rule>` to turn it into a check, at most `auto_task_limit` check
tasks open at once. `fanin stats learn` lists it with cause `review:<rule>` and judges it one `lessons.window` after its
merge: `ineffective` when 2 or more later tasks still got the finding, `effective` when none did in 30 reviewed tasks,
else `inconclusive`. An ineffective check gets one follow-up task `check: close the gaps of <rule>`; if that does not
hold the rule either, you get one note and no further task.
`report` and `nightly` are only read and checked for now.

## worker-kinds.yaml

```yaml
kinds:
  claude:
    runtime: herdr
    models: [haiku, sonnet, opus, fable]
    opt_in_models: [fable]          # only an explicit --model fable selects it
    cache_ttl: 1h                   # optional: 5m (default) or 1h; 1h asks Claude for the long prompt cache, for kinds that wait on the owner
    effort_ladder: [medium, high]   # optional: a run's first red gate raises effort to high in the same session
    permission_mode: auto           # optional: auto (default) or dontAsk; an endpoint kind runs dontAsk and never auto
    default_model: sonnet
  opencode:
    runtime: herdr                  # no models: the sandbox fixes the model
  headless:
    runtime: headless               # a one-shot `claude -p` process for the picker, no pane
    models: [haiku, sonnet, opus]
    default_model: haiku
picker:
  kind: headless
  model: haiku
```

The next task is the first open line of the project's todo file (`todo_file`, default `TODO.md`), written as
`- [ ] <ID> <title>`; a finished item is deleted or ticked `- [x]`. It is skipped while an open PR, a remote branch or an
open `needs-owner` issue names its ID. A todo file that is missing or has no such lines makes fanind ask the picker
model instead, and counts that in `fanin_pick_fallbacks_total`.

The worker model is the owner's choice, else the project's `model`, else the picker's, else the kind's
`default_model`.

A model under `opt_in_models` (it must also be listed under `models`) is selected only by an explicit model: `fanin task
add --model fable` or a run override. No `default_model`, picker model, project `model` or `model_rules` entry may name
it (config error), and a picked one is refused, so no task shape, label or path ever lands on it. A model outside
`models` is refused as before. The example `config/examples/worker-kinds.yaml` offers Fable under the alias `fable` this
way; the `roles.*.model` keys refuse it too.

### Endpoint kinds

A kind may name an Anthropic-compatible `/v1/messages` server, hosted or local:

```yaml
kinds:
  local:
    runtime: herdr
    default_model: coder
    endpoint:
      base_url: http://127.0.0.1:8080        # https, or http to a loopback address only
      host: local                            # the host that serves it; required for a loopback base_url
      models: {coder: qwen3-coder-30b}       # alias: model id of the endpoint
      config_dir: /srv/fanin/claude-local    # Claude config directory of these runs
      key_file: /srv/fanin/secrets/local-key # optional: a server without a key needs none
```

A run of the kind is a normal Claude Code session that talks to this server: the worker and plan runs of a project with
this `worker_kind`, and picker and triage runs when `picker.kind` names it. Reviews and verify runs stay on your
normal account.

- **Key.** Put the key on the first line of `key_file`, readable by the user the run starts as. It is read at each start,
  so a new key needs no restart, and it appears in no command line, run file or log. The session has it in its
  environment, where the commands of the worker can read it: use a key of its own with a spending limit. A missing,
  unreadable or empty file fails the task of a worker or plan run with the reason; a pick or triage that fails takes its
  usual fallback.
- **Permissions.** These workers never run in Claude's `auto` mode. They run in `dontAsk`: a call the
  project's `permissions.allow` does not cover is denied at once, file edits and commits included (see below). Fill that
  list first.
- **Config directory.** `config_dir` replaces `~/.claude`, so nothing in `~/.claude` applies: not your login and
  allow rules, and also not your own deny and ask rules, hooks and sandbox. Put those these runs must keep into
  `settings.json` in `config_dir`. Trust the
  worktree directory there once; else the first run stops at Claude's trust question.
- **Project model.** Set the project's `model` to an alias of the endpoint. Without it the picker's choice (`sonnet` or
  `opus`) is used, which the kind refuses.
- **Remote hosts.** Workers read `key_file` and `config_dir` on the host they run on, but plan, pick and triage runs
  always start on the control host, where fanind runs. If `endpoint.host` is a worker host, those runs are refused: a
  plan task fails with the reason, so give it to a kind the control host can use, and do not name the kind in
  `picker.kind`. Without `endpoint.host`, a project with remote workers needs the key file and `config_dir` at the same
  paths on both hosts, and `base_url` must reach the server from both. A worker host also needs `worker_runtime: hc`.

- **Repository settings.** These runs ignore the repository's `.claude/settings.json` and `.claude/settings.local.json`:
  a key, header or server address in them cannot reach the run, and their allow rules and hooks do not apply. Put allow
  rules into the project's `permissions.allow`. A hook that guards files or commands does not run here: write a deny rule instead.
- **Repository deny and ask rules.** fanin passes `permissions.deny` and `permissions.ask` of these files on, so
  they apply here too. An ask rule denies, since these runs never ask you. Exemptions
  such as `Read(!.env.example)` are left out, so the exempted file is denied too. A run does not start while one of the
  files cannot be read or is no valid JSON; the error names the file.
- **Other limits of the repository.** A run also does not start while one of these files has a `sandbox` block or
  another setting that can limit a run and that fanin does not pass on, such as `deniedMcpServers`, `enabledPlugins`,
  `disableBypassPermissionsMode`, a `CLAUDE_...` or `DISABLE_...` variable, or a key fanin does not know. The error names
  the file and the key: remove it, or use a kind without an endpoint. A sandbox can go into `settings.json` in
  `config_dir`, with absolute paths: a relative one there does not mean the repository. Hooks and other variables are left out without an error.
- **Repository instructions.** Claude does not load the repository's `CLAUDE.md`, skills and agents by itself either; the
  worker's task tells it to work by `CLAUDE.md`.
- **Settings in `config_dir`.** Keep `apiKeyHelper`, `primaryApiKey` (the key a Console
  `/login` stores: do not log in with this directory, or `/logout` again) and `ANTHROPIC_...`, `CLAUDE_CODE_USE_...`,
  `CLAUDE_CODE_EXTRA_...`, `CLAUDE_CODE_OAUTH_TOKEN...` and `CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR` variables out of its
  `settings.json`, `.claude.json` and `.config.json`: a run does not start while one of them is there, and the error
  names the file. Managed settings of the machine (`/etc/claude-code`) still apply and are not checked.

fanin does not check yet that the server answers before it starts a run.

The aliases under `endpoint.models` are the kind's models: name them in `default_model`, `model_rules` and the other
model keys, and leave out `models`. `base_url` takes no user info, query or fragment, `key_file` and `config_dir` are
absolute paths, and `key_file` is not read when the config loads. The `opencode` kind takes no endpoint. A bad block
refuses the whole config; a reload then keeps the old one.

An endpoint kind's workers start with `--permission-mode dontAsk`: Claude's `auto` mode needs a Claude model, so
`permission_mode: auto` beside `endpoint` refuses the config. In `dontAsk` the worker gets only what the project's
`permissions.allow` and fanin's fixed forms cover; anything else is denied at once instead of asking you (see
[operation](operation.md)). The deny list is the same as for any worker. `permission_mode` takes `auto` or `dontAsk`;
any other value, or the key on the `opencode` kind, refuses the config.

**Give a `dontAsk` project what its workers need.** The default `permissions.allow` covers reading, `git status`,
`git diff`, `git log`, `git show`, `ls` and `mcp__fanin`, and nothing that writes: a `dontAsk` worker with it cannot
use Edit or Write, run `git commit` or your build. Add the routine commands, such as `Bash(make check*)`, and `Edit` and
`Write` rules for the paths a worker may change, and keep `mcp__fanin` in the list when you replace it: without it
the worker cannot report.

`endpoint.host` is `local` or a host of `hosts.yaml`, and a run of the kind starts only there; `key_file` and
`config_dir` are paths on that host. A loopback `base_url` needs it, since the model server listens only on its own
machine; without it the config is refused. An existing loopback endpoint therefore needs the key added. The project
must list the host. While that host is not `up`, or the project does not list it (a misspelt name too), the task waits
and `fanin why` names the reason per host; it is never started elsewhere. A task whose worktree is already on another
host waits there too.

A `quota_fallback` to such a kind is skipped while its host does not take the task; the task then waits for its quota. A
handover off the pinned host (the kind was changed while a run lived) starts no run; the task stops with the reason.

### Weak kinds

`weak: true` on a kind makes intake check its tasks strictly. An endpoint kind is weak unless you set `weak: false`; any
other kind is weak only with `weak: true`. A task of a weak kind must pass every thin task check, name at most
`intake.weak_max_paths` production paths (no whole package), and name a test file or scenario id. See
[operation](operation.md#weak-worker-kinds).

### Quota-aware dispatch

A kind with a `usage` block has its account's usage windows read before each run starts, so a run that would hit the
5-hour or weekly limit waits for the reset instead of starting:

```yaml
kinds:
  claude:
    runtime: herdr
    models: [haiku, sonnet, opus]
    usage:
      command: [/usr/local/bin/claude-usage]   # prints the reading below
      five_hour_tokens: 40000000               # billable tokens a full window holds
      weekly_tokens: 400000000
      need_tokens: 3000000                     # a run's need until the ledger has 3 finished runs to take the median of
      warn_pct: 80                             # optional, default 80
      recheck: 10m                             # optional, default 10m
```

The command runs on fanind's host, at most once a minute per kind, and prints JSON:

```json
{"windows": [
  {"name": "five_hour", "used_pct": 42.5, "resets_at": "2026-12-13T15:00:00Z"},
  {"name": "weekly", "used_pct": 71, "resets_at": "2026-12-17T08:00:00Z"},
  {"name": "weekly", "used_pct": 90, "resets_at": "2026-12-17T08:00:00Z", "model": "opus"}
]}
```

A `five_hour` and a `weekly` window for all models are required; a window with `model` applies only to models whose
name contains it. The command may read any source of the account's usage (for Claude, the account's usage endpoint);
fanind keeps no credential for it. A failed command or any other output is **unknown**: no run starts for
`recheck`, then the usage is read again. Unknown is never taken as plenty.

A run's need is the median billable tokens of the finished runs of the same project, task shape and model, else
`need_tokens`. When the unused share of a window (times its size) is below the need, the task stays queued with the
planned wait `model_quota` and one `model_quota_planned` event that names the window and the reset; nothing fails and
no run is spent. A window past `warn_pct` appends `model_quota_warning`, counts `fanin_model_quota_warning_total` and
sends you one note per window. A kind without `usage` is not gated.

A project may name where a run goes instead; nothing outside this list is ever taken:

```yaml
quota_fallback:
  - {kind: claude, model: sonnet}
  - {kind: opencode}
```

The first candidate whose own reading covers its need starts the run (model rule `quota_fallback`, event
`model_quota_fallback`); a candidate whose reading is unknown or short is skipped. Without a list, or with no
candidate that fits, the task waits for the reset.

## projects/<name>.yaml

```yaml
path: /path/to/repo
host: local
forge: github
max_parallel: 2                     # runs at once; required, at least 1
base: main
fallback: opencode
budgets:
  fix_rounds_per_run: 2
```

### Project keys

Project-only keys (not allowed under `defaults`):

| Key | Type | Default | Notes |
|---|---|---|---|
| `path` | absolute path | required | the clone on its host |
| `hosts` | list of names | required, or `host` | the hosts the project may use: `local` or names of `hosts.yaml`, at least one, none twice. A new task starts on [one of them](#a-project-on-several-hosts); a started task [keeps its host](#the-host-a-task-keeps). A host has the project's `path` and `worktree_dir` unless `host_paths` says otherwise |
| `host_paths` | map of host name to `{path, worktree_dir}` | none | another clone or worktree dir on a listed host (`local` included), absolute, at least one of the two per entry; a key left out is the project's own. An entry of a host the project does not list is refused (rule `host-paths-listed`). What fanind reads for itself on the control host takes the entry of `local`, else the project's own (see [Paths per host](#paths-per-host)) |
| `host` | name | required, or `hosts` | `host: a` means `hosts: [a]`; do not set both |
| `needs` | list of labels | none | what every task needs of a host, see [Labels and needs](#labels-and-needs) |
| `needs_rules` | list of `{label, needs}` | none | needs added for a task with that label |
| `host_check` | shell command | none | proves the toolchain, such as `go version && golangci-lint version`; tasks start only on hosts where it exits 0 ([labels and needs](#labels-and-needs)); `fanin doctor` runs it too; 60 s limit |
| `rank` | `top` or `normal` | `normal` | when several projects wait for a free slot on one host, `top` goes before `normal` (after the fix lane) with `placement.load: enforce`; it reserves no slot, and with `off` or `observe` it changes no start |
| `forge` | name | required | a forge of `forges.yaml` |
| `max_parallel` | integer ≥ 1 | required | workers that work at once; a task waiting on the owner or in gating, post-merge or merging counts against none, and a CI fix task may run one past it. A red PR that goes back to its worker needs a free slot like any start. See [Choose the limits](operation.md#choose-the-limits) |
| `fallback` | kind name | none | kind used when `worker_kind` is unavailable |
| `quota_fallback` | list of `{kind, model}` | none | where a run goes, in order, when its runway is too short; see [Quota-aware dispatch](#quota-aware-dispatch) |
| `post_merge_hook` | string | none | command run after a merge, under the project lock |
| `pre_go_check` | string | none | command whose output goes with a ready PR before the owner's go |
| `pre_go_check_host` | ssh destination | none | run `pre_go_check` on that host over ssh instead of here, with the branch and the head SHA as arguments; see [Pre-go check](pre-go-check.md#on-another-host). `fanin doctor` row `pre-go-host` checks that it answers |
| `pre_go_check_timeout` | duration | `30m` | kills a `pre_go_check` past it |
| `verify` | list | none | the fast checks a worker runs with `fanin_verify`: each entry has `name`, `run` (a `sh -c` command in the run's worktree) and optional `heavy: true`, which runs it only while no other heavy step runs on the same host |
| `pr_title_pattern` | regexp | none | the PR title must match it; fanind checks the title on each reported head and nudges the worker with the correction before the gate, no fix round counted (PH-9, PH-10) |
| `commit_trailers` | list of keys | none | trailer keys (`Spec`, ...) that at least one commit of the PR must each carry; checked like `pr_title_pattern`. Both rules are named in the worker prompt; after 3 nudges on one task the head is gated anyway (PH-12, PH-13) |
| `todo_file` | relative path | `TODO.md` | the checklist the picker reads: `- [ ] <ID> <title>` per open item, `- [x]` when done (PK-9) |
| `worktree_dir` | absolute path | checkout's parent | where fanind creates each run's worktree (SP-12) |
| `instructions` | string | none | standing rules appended to every worker prompt, at most 16 KiB; not with `instructions_file` (WI-1) |
| `instructions_file` | relative path | none | file of the checkout whose text is appended to every worker prompt; missing, empty, over 16 KiB or linked out of the checkout fails the task (WI-3, WI-4) |
| `review_checks` | list | none | extra review evidence; kind `render` attaches the screenshots a CI artifact on the head carries (see Review checks) |
| `reserve_numbers` | bool | `false` | workers reserve each number of the `clash_series` from fanind (`fanin_reserve`) when they add a file, so parallel PRs never take the same number; a PR whose new numbered file uses a number its task did not reserve is RED until the worker renames it. A series file that the task's `allowed_paths` name in full (no glob) and that the PR renames to a number its task reserved stays in the task's scope (no scope question) when only the number in the file name changes, the PR itself removes the old file, and neither path is protected (guard paths, CI, verify, secret-like files) or a `scope_shared_paths` file. Off, the later PR of a clash renumbers |
| `clash_series` | list of regexes | `adr/(\d{4})-`, `migrations/(\d{4})_` | numbered series (one capture group for the number): two open PRs that add the same number clash and the later one renumbers |
| `clash_gapless` | list of regexes | `migrations/(\d{4})_` | the `clash_series` patterns whose numbers must stay gapless: the later PR of a clash does not take a gap number but waits until the earlier open PRs of the series merge or close, then renumbers to main's next number |
| `source_paths` | list of patterns | none | the app code, its tests and their helpers; a PR that changes none of them and whose red CI test passed on main or on an earlier head gets a fix task for the test, and its worker is not nudged (see the `source_paths` paragraph above) |
| `review_skip_paths` | list of patterns | none | a PR whose changed files all match is ready without a review run (see Review checks) |
| `review_screenshot_check` | string | unset | CI check whose green state on the head proves the PR body's image URLs (see Review checks) |
| `review_screenshot_hosts` | list of host or host/path-prefix | `raw.githubusercontent.com`, `github.com/user-attachments/` | hosts fanind fetches the PR body's screenshots from for the review (see Review checks) |
| `verify_run` | map | none | a fresh agent follows a project skill against each PR head and the gate waits for its verdict (see Verify run); not the `verify` step list |
| `explore` | map | none | scheduled exploration run against a fresh seeded instance (see Explore) |
| `quality` | map | none | the project's quality ladder: CI mirror command, report artifact and guarded files (see Quality) |
| `milestones` | map | none | opt-in increments: `acceptance` (required) is the instructions of the acceptance run, `release` (optional) those of the release task after your approval; without `release` an approved milestone closes. Without the block the project has no milestones (see [Milestones](operation.md#milestones)) |
| `color` | palette name | derived from the name | the project's colour in the UI: `blue`, `amber`, `violet`, `teal`, `rose`, `green`, `orange` or `cyan`, lower case; without it the name picks one, the same on every start |

Settings, in a project file or under `defaults`:

| Key | Type | Default | Notes |
|---|---|---|---|
| `base` | string | `main` | the branch PRs aim at |
| `worker_kind` | kind name | `claude` | |
| `worker_runtime` | `herdr` \| `hc` | `herdr` | terminal runtime of the project's interactive workers; `hc` needs hc 0.1.22 or newer and runs Claude kinds only (rule `runtime-kind`); a live run keeps the runtime it started in |
| `model` | string | none | checked against the kind's `models` |
| `worker_model` | string | none | model of every task without an explicit `--model`, so also the red-CI, ci-hold and red-outside-the-diff fix tasks, follow-ups and splits fanind creates; checked against the kind's `models`, never an opt-in model. It wins over `model_rules` and `model`; `--model` and `--upgrade` still win over it (MC-8) |
| `review_skill` | string | `/pr-review` | |
| `review_model` | string | `sonnet` | model of the review run; with `review_kind: opencode` an opencode model (`provider/model`) |
| `review_timeout` | duration | `30m` | longest review run |
| `verify_timeout` | duration | `15m` | longest `verify` step, and longest wait of a heavy step while another holds the host (then `busy`, the place in the queue is kept for 10 minutes); keep it below `stall_after` |
| `push_verify_timeout` | duration | `45m` | longest push guard hook: the `verify` steps it runs before a worker's `git push`; set it above the whole suite |
| `permissions.allow` | list of strings | `Read`, `Glob`, `Grep`, `Bash(git status*)`, `Bash(git diff*)`, `Bash(git log*)`, `Bash(git show*)`, `Bash(ls*)`, `mcp__fanin` | Claude permission rules fanind writes into a run's settings as `permissions.allow`; a prompt none of them covers becomes an owner question, except one for `AskUserQuestion` (see [operation](operation.md#permission-questions)). A project's list replaces the default, so list every entry you want. A blanket rule for `Bash`, `Edit`, `Write`, `MultiEdit` or `NotebookEdit` is refused at load |
| `review_kind` | `claude` \| `opencode` | `claude` | who reviews an opencode PR: `claude` runs `review_skill` with `review_model` once CI is green (`review_model: opus` gives an Opus review), `opencode` reviews it in the sandbox right after the push |
| `arbiter` | `recommend` \| `decide` | `recommend` | how far the arbiter of a stuck review reaches: `recommend` sends its ruling to the owner question, `decide` lets it downgrade non-critical blockers to follow-ups, a task each when it has an impact (OC-28, OC-31); fanind's own blockers (ID `fanind-…`) are never downgraded or split off |
| `arbiter_model` | string | `opus` | model of the arbiter agent |
| `roles.picker.model` | string | the picker model of `worker-kinds.yaml` | picker model for this project; one of the picker kind's `models` |
| `roles.worker.model` | string | `model`, else the kind default | worker model; wins over `model`; one of the worker kind's `models` |
| `roles.reviewer.model` | string | `review_model` | review model; wins over `review_model` |
| `roles.planner.model` | string | the plan task's worker model | model of a plan run; one of the worker kind's `models` (MC-6) |
| `model_rules.shapes.<shape>` | string | none | default worker model per task shape `pr`, `analysis`, `decision`, `plan` (MC-1) |
| `model_rules.upgrade` | string | none | worker model of a task added with `--upgrade` (MC-1) |
| `model_rules.labels[]` | `{label, model}` | none | worker model of a task that carries `label`; the first listed label wins (MC-1) |
| `model_rules.paths[]` | `{glob, model}` | none | worker model of a task whose `allowed_paths` match `glob`; the first listed glob wins (MC-1) |
| `oc_merge` | `auto` \| `manual` | `auto` | a green opencode PR merges or waits for the go |
| `loop` | `fanin` \| `bash` | `bash` | set `fanin` for every project fanin should run: `fanind` then starts the workers, gates their PRs, merges and nudges them, on `local` or on a [remote worker host](install.md#remote-worker-hosts); a remote host without its worker keys is a config error at validate, start and reload. The default `bash` leaves the project to an outside driver; `fanind` only reads it and starts nothing |
| `stall_after` | duration | `15m` | no heartbeat for this long is a stall; a background shell whose pane output keeps changing counts as heartbeat, a silent one stalls after it. Set it per project for long silent commands |
| `worker_timeout` | duration | `45m` | no heartbeat or result for this long ends the run |
| `unknown_status_limit` | duration | `30m` | a worker whose status stays unreadable this long opens an owner question; fanin keeps observing it and ends no run on it |
| `max_active_prs` | integer | `1` | PRs a project may have active (running, gating, queued for their resume) before a further task waits; the fix lane ignores it. Set it above `max_parallel`: a gating PR holds a place here but no slot, so with `max_active_prs` at or below `max_parallel` the queue gains nothing while CI and review run, and `fanin config validate` warns. See [Choose the limits](operation.md#choose-the-limits) |
| `max_parked_prs` | integer | `2` | PRs a project may have parked (paused, needs-owner, failed, merge held) before no ordinary task starts and you are asked; with any `serial_parallel` mode it is the cap on holders that wait on you (needs-owner, paused for your answer, or waiting for your go): below it they free their lane or place and, under `lanes` and `disjoint`, hold only their PR's files (under `optimistic` none), at it no ordinary task starts and one question names them |
| `fix_lint_lines` | integer ≥ 1 | `60` | a fix run for a red lint or static-analysis check gets at most this many findings (`file:line: message (rule)`, one per rule and message) in its prompt, with the instruction to fix each as its message says and never disable a rule; the rest is a count. A CI log fanind cannot read leaves the prompt as it is |
| `shared_red_min_prs` | integer ≥ 0 | `2` | this many open PRs red on the same red cause (the failing checks, kind and tests of their CI log, never the check name alone) while the base is green open one ci hold with scope `branches` and one fix task (fix lane, priority high, its prompt names the PRs and carries the log digest); the PRs park on the hold without spending a fix round and run again once the fix merges. A further cause that reaches the count folds into the standing hold and its fix task. A PR whose failed log fanind cannot read counts toward none (event `shared_red_unreadable`). `0` turns it off |
| `intake.min_text_chars` | integer ≥ 0 | `600` | a task text shorter than this is a finding at intake: the task is refused unless the warnings are accepted, and under `intake.strict` even then; `0` turns the length check off. Tasks with a long text and explicit `allowed_paths` need far fewer fix rounds |
| `default_allowed_paths` | list of scope paths | none | the `allowed_paths` of an owner task added without `--allow` (`fanin task add`, `import`, the web form). The CLI says so with a `note:` line on stderr and the no-scope warning does not appear. An explicit `--allow` replaces the list, never merges with it. Without it the task has no scope and the `no_allowed_paths` finding: it is refused unless the warnings are accepted (`--accept-warnings`), and under `intake.strict` even then. Live: a reload changes the default for later tasks only; queued tasks keep their scope (use `fanin task scope`). Same rules as `--allow`. Example: `default_allowed_paths: [internal/, docs/]` |
| `intake.weak_max_paths` | integer ≥ 1 | `3` | the most production paths a task of a [weak worker kind](#weak-kinds) may name; docs and test files do not count |
| `intake.strict` | boolean | `false` | The owner's add and import already refuse a task with a finding (no `allowed_paths`, a short text, no line naming tests or docs, no `Recommended model` line, an ended `--after` task, a missing path). `false` lets `--accept-warnings` (the web form's confirm) queue it anyway; `true` refuses it even then |
| `fix_lane_slots` | integer ≥ 1 | `2` | fix-lane tasks (ci-hold fix, suspect fix, `--fix-for`, expedited) a project runs at once, past `max_parallel`; a parked one frees its slot, and a further one waits in lane order |
| `return_slots` | integer ≥ 0 | `0` | slots past `max_parallel` that only a gate return uses: a gating PR that needs a fix, review, conflict or regate run starts it at once instead of waiting for a slot; new tasks never take them. Size it from the Stats measure `return_slot_wait_p50`/`p85`: a project whose red PRs wait long for a slot gains from one or two |
| `serial` | bool | `false` | one task at a time through its merge. A task that has an open PR or a live worker holds the project while it works, asks you, is paused or failed with its PR open, gates, waits for its merge or gets a fix round; no other task starts, not even a `high` one, until it merges, you cancel it or it ends. Its own follow-up, a plan task and fix-lane tasks still start. The waiting task shows `waits on <task>: serial project, one task at a time through its merge`. Off, a task that waits on you frees its slot |
| `serial_parallel` | `off`, `disjoint`, `lanes` or `optimistic` | `off` | only with `serial: true`. `disjoint` lets a second (or further) task run, up to `max_parallel`, when its `allowed_paths` share no path with any task that holds the project (a live worker or an open PR). Globs count as overlapping when some file could match both (`src/**` overlaps `src/a.vue`; `scripts/a.sh` and `scripts/b.sh` do not). A task without `allowed_paths` always waits. An overlapping task shows `paths overlap <task>` in the queue. If a running task needs files another holder owns, fanind widens it only by companion files (see `scope_companions`); for any other it asks you, and never replaces the task. `lanes` runs one task per lane of `lanes` at a time, see `lanes` below. `optimistic` starts any ready task, whatever its `allowed_paths`, while fewer than `max_parallel` tasks hold the project (a live worker or an open PR); a holder that waits on you (`needs_owner`, `paused` for your answer, or a PR that waits for your go) does not count and reserves no file, up to `max_parked_prs` such holders; it needs `max_parallel` 2 or more. Tasks may then change the same files: PRs still merge one at a time, and the later one takes the base in, with a conflict round when git cannot merge it, before its review and merge. At the limit a task shows `waits on <task>: serial project, <n> tasks hold it, max_parallel reached`. A running task that needs files another holder owns is handled as under `disjoint`. |
| `chain.stack` | `true` or `false` | `false` | with `true`, a task whose only unfinished `after` task is gating with an open PR in the same project starts at once, on a branch from that PR's head, also in a `serial: true` project; its prompt tells it to open no PR, but fanin does not yet hold the PR back: a `pushed` report is answered like any other (the worker is nudged to open the PR, on Gitea fanind opens it), and that PR carries the predecessor's unmerged commits. At most one task per project stacks, never a task with a verified `after` edge, a fix-lane task, an opencode task or a project on a remote host; those wait for the merge as before. The stacked worker holds a slot: with `max_parallel: 1` set `return_slots: 1`, so a fix round of the predecessor does not wait for it. `true` is refused for now, in the defaults and in a project file: the load fails until fanin also holds the PR of a stacked task back, syncs and lands stacked branches |
| `lanes` | list of `name` and `paths` | none | only with `serial: true` and `serial_parallel: lanes`: one task per lane holds the project at a time (a live worker or an open PR, as for `serial`), so tasks of two lanes go through their merge side by side and two tasks of one lane never do. Leave `paths` off exactly one lane, the default lane; it takes every task no other lane covers. A task belongs to the lane you name with `fanin task add --lane`, else to the first lane whose `paths` cover all its `allowed_paths` apart from `docs/**`, `cmd/**/testdata/**` and `quality/**` (both lanes may change those; a conflict there is merged as usual), else to the default lane; a task without `allowed_paths` is in the default lane. `max_parallel` must equal the number of lanes and `max_active_prs` be at least that; `fanin config validate` refuses anything else. A task whose lane is busy shows `waits on <task>: lane <name> busy`; a task of a free lane starts beside it. A lane holder that waits on you (`needs_owner`, `paused` for your answer with its gate not green, or a PR that waits for your go) frees its lane for the next queued task that touches none of its PR's files, while fewer than `max_parked_prs` holders wait on you; when you answer, it queues for its lane again and starts next, after the task that runs there. A pause that a retry, a fix or a lifted hold clears keeps the lane. Fix-lane tasks keep their own slots and hold no lane. Example: `lanes: [{name: ui, paths: ["internal/api/web/**"]}, {name: backend}]` with `max_parallel: 2` and `max_active_prs: 2`. A list of plain names (`lanes: [a, b]`) is the retired key it was before |
| `backlog_pull` | `off` or `fixes` | `off` | `fixes` lets fanin take parked fixes from the backlog by itself: when a slot within `max_parallel` is free and no queued task can start in it, fanin queues one backlog task whose title starts with `fix:` or `perf:` (a scope such as `fix(api):` and a leading `# ` are fine) and starts it; the next free slot takes the next one, in the usual order (priority, your rank, task ID). A task is taken only when it could start right now, exactly like a queued task: its `after` tasks are done, no hold or pause, the PR limits, `serial` and lanes, the quota and a host with room all allow it. Nothing is taken while a milestone of the project is open, while the plan quota is low or cannot be read, or while a task taken earlier has not started yet, also when its start was refused or failed or left it paused or waiting for you (it then waits for your retry, resume, answer or cancel). Features, refactorings, docs, plans, analyses, learn tasks, tasks of a milestone, breaking fixes (`fix!:`) and titles without a type stay in the backlog until you promote them. Write `"off"` in quotes. See [Owner commands](operation.md#owner-commands) |
| `loop_stall_after` | duration | `30m` | a project with ready tasks, no worker and no event for this long logs why each task is skipped and asks you one question with the cause and a recommended action |
| `scope_mode` | `enforce` or `advise` | `enforce` | what a task's `allowed_paths` are. `enforce`: a file outside is refused before the push, added by fanind or asked about. `advise`: the list is only a hint for lanes, order and the review; no worker stops for a file outside, `fanin/scope` stays green and says how many files lie outside (exceptions below), the review judges whether they belong to the task, and fanind sends the worker back for files that look checked in by accident (`.shots/`, `.DS_Store`, ...). Still refused and asked about, as under `enforce`: a file outside in a workflow or forge directory, `Makefile`, `.golangci*`, `scripts/check-*`, `scripts/ci*`, `scripts/verify*`, `.claude/` or a secret-like file, and a loosened `scope_shared_paths` file. Learn tasks, tasks from a webhook and verify-maintain tasks keep the whole fence and are then never widened without you. Owner paths, `quality.guard_paths`, the review and CI hold a PR in both modes. `fanin config reload` applies a change and, on a change to `advise`, closes the open scope questions, except those on a file that is still refused |
| `scope_auto_widen` | bool | `true` | exact files under `docs/dev/` and `docs/user/` are widened even when this is off (never with a guard, workflow, CI or secret file in the request); a PR that changes a file outside the task's `allowed_paths`: fanind adds the files itself, records `scope_widened` by `fanind` and one decision for your review, and re-posts `fanin/scope`; it asks you instead when a path is a glob, matches `quality.guard_paths` or a forge workflow directory, sits in another started task's `allowed_paths` and is no companion (see `scope_companions`), or the task would pass 10 such files in one fix round (a new round starts at the first red gate or review on a new head) or 20 entries |
| `scope_companions` | list of `{when, allow}` | none | files that go with a change: when the task owns a file matching `when`, fanind adds an exact file matching `allow` even while another started task holds it. The other task keeps its scope; overlapping edits are merged in the usual conflict round. Without a rule the same holds for files a review blocker of the task's PR names, the test file of a file it owns, a new file next to one it owns, and, for a code task, files under `docs/user/`, `docs/dev/spec/` and `docs/dev/scenarios/`. An `allow` that can reach a workflow, a CI guard or verify script, `.claude/`, `secrets/`, a `quality.guard_paths` entry or a path in `gate.owner_paths_file` is a config error: narrow it. fanind reads that list from the project's checkout, so an entry added to it later that an `allow` can reach makes the config invalid at the next load; run `fanin config validate` after changing the list. Example: `scope_companions: [{when: internal/config/**, allow: config/schema/**}]`; `config/examples/projects/alpha.yaml` has a set for a Go repo |
| `scope_shared_paths` | list of exact files | none | ratchet files that every task may change without owning them, but only to tighten them (an exception line removed, a baseline count equal or lower, a floor equal or higher). A tightening needs no `allowed_paths` entry and no widening; a loosening fails the task's scope check and goes to you as a scope question, never widened by fanind. This holds in both values of `scope_mode`. Tasks that share only these files run side by side. After a conflict the worker merges the base and recomputes the files. No globs, directories, workflow, CI guard or secret files. Example: `scope_shared_paths: [scripts/scenario-open.txt, quality/baseline.json]` |
| `auto_answer` | any | none | moved: taken over once, see [Moved keys](#moved-keys). Whether fanind answers routine stops is the [autonomy policy](operation.md#autonomy-policy-and-limits), kept in fanin (`fanin autonomy`) |
| `auto_answer_grace` | duration | `5m` | under the policy `autopilot`, how long a routine stuck question (resume, retry gate) waits for you before fanind answers it with its recommendation, within the [limits on self-help](operation.md#autonomy-policy-and-limits) |
| `lessons.window` | duration | `168h` | how far back fanind counts the project's red gate verdicts for the checklist of recent red causes it gives every new PR worker and every fix nudge |
| `lessons.max` | 0–8 | `5` | most causes that checklist names, most frequent first; `0` turns it off. Infra reds (cancelled runs, rate limits, runner or network failures) are counted in `fanin stats` but never named |
| `lessons.memory_chars` | 0–16000 | `1500` | size of the project's lessons memory: after a fix round a worker writes a `## Lessons` section into its PR, and on merge fanind keeps each lesson (cause, rule, why, check, trigger, a bad and a good example) for every later PR worker and fix nudge of the project. Past this many characters the lesson with the fewest hits, then the oldest, is dropped; `0` turns the memory off. See [operation](operation.md#lessons-memory) |
| `lessons.lines.<cause>` | one line, ≤ 200 characters | shipped rule | your own rule for one cause, in place of the shipped line; causes: `lint`, `test`, `coverage`, `scope`, `commit-order`, `screenshots`, `e2e`, `conflict`, `review`, `verify`. Example: `lessons: {lines: {lint: "Run make lint-fix before every commit, because our linter is strict."}}` |
| `learn.allowed_paths` | list of paths or globs | none | turns learning on: when one red cause reaches `learn.threshold` within `lessons.window`, fanind queues one learn task, a high-priority PR task with these `allowed_paths` (the priority only orders the queue: it waits at `max_parked_prs` and on a full host like an ordinary task), whose worker lands a durable prevention (a verify step, a lint rule, a test, or a clearer instruction). It passes the normal gate and review and merges on green without you. An entry that reaches a forge workflow directory, `scripts/check-*`, `quality.guard_paths`, `secrets/`, `Makefile`, `.golangci*`, `.claude/settings*.json`, `.claude/hooks/`, `.claude/skills/pr-review/`, `.claude/overlay/pr-review.md` or `shared/claude/` is a config error, and so is `.claude/skills/` as a whole (name one skill, `.claude/skills/<skill>/`). A learn PR adds files and edits only Markdown: one that modifies, renames or deletes another file is red until the worker adds a new check file instead. Example: `learn: {allowed_paths: [CLAUDE.md, AGENTS.md, .claude/skills/verify-web/, scripts/lint/]}` |
| `learn.enabled` | bool | on with `allowed_paths` | `false` turns learning off; `true` without `allowed_paths` keeps the learn task in the backlog and asks you once for the paths |
| `learn.threshold` | 2–100 | `10` | different tasks hit by one cause within `lessons.window` that queue a learn task; no second one for the cause while one is open, or within the window after one merged or ended. With several causes over it, the one hitting the most tasks goes first. Learn and curate tasks count in nothing |
| `learn.max_open` | 1–5 | `1` | open learn tasks of the project at once, curate tasks included |
| `learn.max_per_week` | 1–20 | `3` | learn tasks created in the last 7 days |
| `learn.max_tokens_per_week` | ≥ 1000000 | `20000000` | billable tokens of learn tasks in the last 7 days; at or over it nothing more is queued |
| `learn.evidence` | 1–10 | `5` | newest red verdict texts the learn task quotes, redacted, capped and fenced as data |
| `learn.min_tasks` | 1–1000 | `5` | tasks that must run in the project after a learn task merged before fanind judges whether its fix worked; with fewer the verdict is `inconclusive` and is tried again a window later, at most 3 times |
| `learn.curate_after` | 1–100 | `5` | after this many merged learn tasks since the last curate task, fanind queues one curate task that merges duplicate learned rules, replaces prose by checks where it can and removes learned rules a check now enforces or that did not help; owner-written lines stay untouched. Never more than one is open |
| `learn.instruction_budget` | characters | none | queues a curate task as well when the Markdown files under `learn.allowed_paths` (instructions and skills) hold more characters than this and a learn task merged since the last curate task; unset means no budget |
| `learn.min_drop` | 1–100 | `50` | how far, in percent, the cause's reds per task must fall after the merge for the fix to count as `effective` |
| `worker_max_wall` | duration | `90m` | a run this long past its start hands over to a fresh run, even while it works; time in which a usage limit held it, a draining fanind refused its verify runs and pushes, or it waited for your answer to its own question (unless it worked on meanwhile) does not count; once `budgets.max_runs_per_task` runs are used, the task pauses. For a task that waits for you only the run ends and your question stays open (see [operation](operation.md#a-timeout-while-a-task-waits-for-you)) |
| `budgets.fix_rounds_per_run` | integer ≥ 0 | `2` | fix rounds one run may take; one more rolls over to a fresh run. A nudge that names several reasons (failed checks, a review not ready, a conflict) is one round |
| `budgets.rollover_pct` | 1–100 | `75` | context use that rolls over to a fresh run |
| `budgets.max_tokens_per_run` | integer ≥ 1 | `3000000` | billable-weighted tokens that roll over to a fresh run (the only cap; a project with longer runs sets it in its project file or under `defaults.budgets` in `fanin.yaml`): cache reads weigh 0.1, output 5 (see [operation](operation.md)) |
| `budgets.max_runs_per_task` | integer ≥ 1 | `3` | runs per task; once used, a spent budget pauses the task and a second stall sets it needs-owner |
| `budgets.cold_handover_tokens` | integer ≥ 0 | `60000` | when a red gate comes back after the worker idled past its prompt cache (`cache_ttl`) and its context is at least this many tokens, fanind continues in a fresh run with a short handover instead of waking the old session; `0` turns it off |
| `budgets.state.reported` | duration | `2m` | a task whose run reported but whose PR has not reached the gate; past it fanind sends you one note (see [operation](operation.md#state-budgets)) |
| `budgets.state.gate_read` | duration | `2m` | a gating task with no gate answer and no CI wait |
| `budgets.state.review_start` | duration | `10m` | a PR whose only missing check is the review, with no review running |
| `budgets.state.ci_pending` | duration | `2h` | CI checks that started and make no progress: no check started, finished or restarted on a new head |
| `budgets.state.ci_backlog` | duration | `8h` | CI runs that are all queued for a runner with none running (a runner backlog); past it fanind sends one note that recommends waiting |
| `budgets.state.queued_blocked` | duration | `24h` | a queued task behind a stuck `after` task, a stuck open PR or the parked ceiling; a wait that moves has none: behind a live `after` task (or the live replacement of a failed one), or behind an open PR that blocks it (its lane, overlapping paths, or the PR limit) whose task is queued, running or gating. A wait that nothing blocks any more counts from when a task last ended, merged or parked, or a started one was queued again or put back to backlog. Past it fanind sends you one note that names the task that is stuck, or the parked ceiling |
| `budgets.state.owner_reminder` | duration | `24h` | a task that waits on you and is not retryable gets a reminder note, no second question |
| `stop_requires_base` | `always` \| `overlap` | `overlap` | whether a worker with an open PR must merge the base before it may stop: `overlap` only when the PR conflicts or shares a file with the base's new commits, `always` whenever it is behind (see Stopping behind the base) |
| `post_merge_fail` | `hold_merges` \| `stop_all` | `hold_merges` | a failed `post_merge_hook` holds the project's merges; `stop_all` also starts no new worker until `fanin hold lift` (see Post-merge hook) |
| `post_merge_hook_timeout` | duration | `30m` | a `post_merge_hook` past this is killed and counts as failed |
| `hook.retry` | bool | `true` | a `post_merge_hook` a `fanind` restart cut off runs once more with `FANIN_HOOK_ATTEMPT=2`; `false` for a hook that is not safe to run twice (see Post-merge hook) |
| `merge.lock_wait` | duration | `1h` | a merge waits this long for the project lock, then goes to the owner |
| `merge.lock_lease` | duration | `10m` | lease of the merge lock, renewed while held; a dead holder frees it after this |
| `merge.conflict_runs` | int | `2` | fresh runs (0–10) of a task whose merge the forge refused because the PR no longer merges cleanly; then the owner is asked, recommending `resume` |
| `merge.moved_rounds` | int | `3` | consecutive merges (1–10) the forge refuses because the PR head moved after the gate; each gates the new head again on its own, the last asks you |
| `merge.retry_attempts` | int | `3` | retries (0–10) of an expired pre-go check or merge and of a store error in the merge, after 1, 2, 4 min…; then the owner is asked |
| `merge.policy` | `auto` \| `go` | `auto` | `auto` (the default for every project) merges a green PR on its own, except a release PR (release-please branch or `merge.release_branches`), a guard-loosening PR and one that changes a [protected file](#quality), which always wait for your go; `go` leaves every PR ready (keep it for production infrastructure without a real-variables merge check), with the `pre_go_check` output on the ready line, until `fanin go`. The go is for the head it was given on: a head that changed before the merge waits for a new go |
| `merge.auto_paths` | list of globs | none | under `merge.policy: go`, a PR whose changed files all match these globs merges without the go (for example `[docs/, "*.md"]`); a trailing `/` holds the whole directory, `**` spans directories. An unreadable file list asks the owner and merges nothing |
| `merge.trailers` | list of strings | none | `Key: Value` lines that end every squash commit body, for example `["Merged-By: fanind"]` |
| `merge.release_freeze` | `off` \| `auto` | `off` | `auto`: your go on a release PR also opens a `release` hold on it, so every other merge of the project waits until that PR is merged or closed (see Holds and pauses in the operation guide) |
| `merge.release_branches` | list of globs | none | head branches of your release PRs besides the release-please branch `release-please--branches--*`; such a PR waits for your go. A PR is a release PR by its branch, never by a `chore(release)` title |
| `merge.head_only_checks` | list of strings | none | checks that judge only the head commit, for example a commit-trailer check: when main is red on these alone, only the next merge can turn it green, so `fanind` opens no ci hold and lets a green PR merge through a standing one |
| `gate.github.watch_timeout` | duration | `30m` | length of one wait on pending checks; the gate reads them every 30 s within it |
| `gate.github.settle` | duration | `20s` | |
| `gate.github.advisory_wait` | duration | `20m` | longest wait on a pending check that `gate.required_checks` does not list (such as GitHub's `CodeQL` results check); then the gate goes on and notes it. Without `required_checks` every check is required |
| `gate.github.required_wait` | duration | `15m` | longest wait on a required check that has not started on the head, then the gate ends RED `never_started` (`required check <name> never started on <sha>`) for that PR only, or asks the worker to merge the base when the head is behind it (GH-59); never ends while a workflow run of the head is queued or in progress (GH-29); required checks are `gate.required_checks` plus those the base branch's protection and rulesets require (GH-27) |
| `gate.github.max_waits` | integer ≥ 1 | `12` | |
| `gate.github.status_url` | URL | `https://www.githubstatus.com/api/v2/components.json` | Statuspage components endpoint polled during a forge CI outage (runs ended in `startup_failure`); unreadable keeps the merge hold (GH-56) |
| `gate.github.status_component` | string | `Actions` | component of `status_url` that must report `operational` before the failed runs are rerun once and the merge hold lifts (GH-56) |
| `gate.github.status_interval` | duration | `5m` | how often the status page is polled during a forge CI outage (GH-56) |
| `gate.github.cancel_rejected_ci` | boolean | `true` | cancel the CI runs still going on a PR head once its review is not ready and the worker was sent back to change the code, so other PRs get the runners; when the same head turns out ready without a new commit, fanind reruns them and waits for them (GH-121 to GH-123). A Gitea project ignores it |
| `gate.gitea.poll_interval` | duration | `60s` | |
| `gate.gitea.noci_after_polls` | integer ≥ 1 | `5` | polls without a status before `NOCI` |
| `gate.gitea.max_polls` | integer ≥ 1 | `40` | polls of running checks before RED |
| `gate.network_outage` | duration | `2h` | how long the gate waits out a forge network outage (connection refused, DNS, timeout, 5xx) before it asks you; the task stays gating and the gate reads again with backoff up to 10 min. A longer outage asks once with `retry gate` recommended. An auth or not-found error asks at once. The same bound covers a worker's `git fetch` failing on the network before it starts: the task stays queued and retries with the same backoff, then fails with one question, `resume` recommended. It also covers a review, a verify and the branch catch-up before them: they use up no attempt and hold no project, and after the bound fanind asks once (`forge unreachable since …`) |
| `gate.rate_limit_resets` | integer ≥ 1 | `3` | how many guessed forge rate-limit resets in a row the gate waits out; the reset of a used-up hourly GitHub quota, which GitHub names, is waited for up to an hour and not counted, but fanin asks you once such limits have lasted 6 hours without a successful read. A task whose PR read hits the GitHub API limit stays gating and reads again just after the reset, and all tasks pause their forge reads meanwhile; otherwise only a limit that outlasts this many resets asks you, naming the count |
| `gate.required_checks` | list of check names | none | checks every PR head must post, GitHub and Gitea alike; one that never starts keeps the gate pending, then RED `unposted` naming it, instead of waiting for ever |
| `gate.full_checks` | list of check names | none | GitHub only: your costly checks, for example `[e2e, render]`. A PR whose other checks and review are green is *quick green*: the gate says which of these checks is missing and does not merge. It merges only once each of them has passed on that very commit; skipped, cancelled, neutral or missing is not passed. `fanind` does not start these checks itself, so set the key only when your workflow runs them on the PR head; otherwise the gate ends RED with a timeout after `gate.github.max_waits` waits. Keep at least one check out of the list. A name that starts with `fanin/` or a project on Gitea is refused. Without the key every check counts alike |
| `gate.review_parallel` | bool | `true` | GitHub: fanin's review of a new head starts at once, in parallel with CI, instead of after green CI; the PR is green only when CI and the review are green on the same head. Review blockers reach the worker while CI still runs; `false` keeps the old order |
| `gate.owner_paths_file` | repo-relative path | none | a file in the project's repo listing the paths whose change needs your go: one glob per line (`allowed_paths` syntax), `#` comments, and an optional `[checkable]` part (see below). The gate reads it from the base branch, and a head after a ready review that touches a listed path or the file is reviewed as a whole PR; a green PR that changes a listed path or the file itself turns RED with cause `owner`, names the matched paths and waits in ready for go until `fanin go`. An exact `scope_shared_paths` file that the PR only tightens does not count, unless its patch is unreadable, truncated, binary, or of a moved, new or deleted file; the list file itself is never exempt. A file missing on the base or with an invalid line holds every PR the same way until fixed. fanin's own repo ships `.fanin/owner-paths` |
| `gate.guard_check` | block | off | the guard check of this project, see [below](#guard-check). A project key only |

A learn task a limit forbids is logged once a day with `limit_open`, `limit_week`, `limit_tokens` or `breaker`. The
breaker opens when the last two learn fixes failed, were canceled or did not help: nothing is queued for 4 windows and
you get one note. A revert task is never refused.

A duration is a Go duration string with a non-zero leading number (`90s`, `15m`, `1h30m`).

A project value overrides `defaults` in `fanin.yaml`, which overrides the built-in default.

### Guard check

`gate.guard_check` says whether fanin runs a guard check on a project's PRs. Nothing reads the key yet: setting it
changes no gate, review or merge today.

```yaml
gate:
  owner_paths_file: .fanin/owner-paths
  guard_check:
    mode: shadow    # off (default), shadow or on
    model: opus     # default
    timeout: 15m    # default
```

| `mode` | meaning |
|---|---|
| `off` | no check runs; also what a project without the block has |
| `shadow` | the check runs beside the gate and its answer is only recorded |
| `on` | the check's answer counts for the gate |

`shadow` and `on` need `gate.owner_paths_file` or `quality.guard_paths`, else there is nothing to check and the config
does not load. The block is not allowed under `defaults` in `fanin.yaml`: set it in each project file. To stop the
check, write `mode: off` and reload.

## triggers.yaml

Sources that queue tasks besides `fanin task add`. All keys are optional.

```yaml
webhooks:
  issues:                       # served at POST /api/v1/webhooks/issues
    kind: forge                 # forge | alert | release
    project: alpha
    secret_env: FANIN_HOOK_ISSUES
    label: fanin                # forge only: issues with this label become tasks
cron:
  dependencies:
    project: alpha
    every: 168h                 # first due one interval after fanind first arms it
    task: Update the Go dependencies and fix what breaks.   # or analyze: <question>
    precheck: test -n "$(git -C /srv/alpha log --since=7.days -1)"   # optional; sh -c on the control host
    precheck_timeout: 1m        # default 1m; a timeout skips the date
    grace: 2h                   # optional; a date missed while fanind was down fires only within this window
release:
  project: alpha                # the config repo whose compose module is bumped
  compose_glob: modules/*/docker-compose.yml   # default
  registry: ghcr.io             # default
  model: sonnet                 # default; must be a model of the project's worker kind
```

- `forge`: point a GitHub or Gitea repository webhook (issue events, JSON) at the URL with the secret. Only people
  who may set the label can start work. Add push events too, so a worker's push starts the gate at once instead
  of on the next reconcile pass (at most a minute later).
- `alert`: the sender must sign the JSON body with HMAC-SHA256 in `X-Hub-Signature-256: sha256=<hex>`. A firing
  alert queues an analysis; a repeat of the same firing queues nothing more.
- `release`: a GitHub release webhook of the released project. `fanind` waits for the image build, reads its
  digest and queues one task on `release.project` that bumps the image in the one compose module that runs it.
  It needs `git`, `gh` and `docker buildx` on the control host, and both projects on host `local`.

- `cron.<name>.precheck` runs with `sh -c` on the control host before each due date. Exit 0 queues the task; a
  non-zero exit or a run past `precheck_timeout` queues nothing and writes a `skipped_precheck` event on the
  project; the next date is armed as usual. A precheck that cannot start is an error, retried after a minute.
- `cron.<name>.grace`: a date that fell due while `fanind` was down fires once if it is at most `grace` old;
  an older one queues nothing and writes a `cron_missed` event. Without `grace` a missed date always fires.

`webhooks.<name>.model` and `cron.<name>.model` are optional and must be models of the project's worker kind.

## Secrets

The files name secrets, never hold them: `owner_token_env`, `owner_confirm_token_env`, `queue_token_env`, `metrics_token_env`, `token_env` and
`secret_env` are upper-case variable names. `fanind` refuses to start while the owner token variable or a webhook's secret variable is empty.
The confirm token (`owner_confirm_token_env`) approves what the owner token asks for: `go` and `cancel` with the owner token only
store a confirmation (202), and the task changes when a holder of the confirm token approves it
(`POST /api/v1/confirmations/{id}/approve`) within 15 minutes. Keep it where an agent that holds the owner token cannot read it.
The CLI reads it from `FANIN_CONFIRM_TOKEN` (`fanin confirm`, `fanin deny`, `--confirm`); the web UI asks for it once per
browser and keeps only an 8-hour cookie (see [operation](operation.md)).
Name a variable that differs from the owner token's, or the config is refused. While it is unset or empty `go` and `cancel` answer
500 and change nothing, and `fanin doctor` fails. `resume`, `answer` and `release` stay immediate.
The queue token (`queue_token_env`) is optional: `fanin task add --token <queue token>` works with it, every other
command needs the owner token. While its variable is unset or empty only the owner token adds tasks; `fanin doctor`
reports an empty variable.
The metrics token (`metrics_token_env`) is optional too: it reads `GET /metrics` and nothing else, see below.

Under systemd the variables come from the unit's `EnvironmentFile` (`/etc/fanin/fanind.env`, mode 0600), see
[Install](install.md#secrets). `fanind` reads nothing else from the environment but `FANIN_CONFIG` as the
fallback of `--config`.

### Metrics token and Prometheus

`GET /metrics` takes the owner token, but a scraper should not hold it: whoever has it can command fanin. Give
Prometheus a token of its own that opens `GET /metrics` and no other route:

1. Make a random token of at least 32 characters, for example with `openssl rand -hex 32` (64 characters), and put it
   into the environment of `fanind`
   (`/etc/fanin/fanind.env` under systemd): `FANIN_METRICS_TOKEN=...`
2. In `fanin.yaml` name the variable and turn the endpoint on:

   ```yaml
   metrics_token_env: FANIN_METRICS_TOKEN
   metrics:
     prometheus:
       enabled: true
   ```

3. Restart `fanind`; `metrics_token_env` is read at start only.
4. Write the same token to a file only Prometheus can read, and add the scrape job to `prometheus.yml`:

   ```yaml
   scrape_configs:
     - job_name: fanin
       metrics_path: /metrics
       authorization:
         type: Bearer
         credentials_file: /etc/prometheus/fanin-metrics-token
       static_configs:
         - targets: ["127.0.0.1:7420"]   # listen in fanin.yaml
   ```

The metrics token must have at least 32 characters and be used for nothing else, or `fanind` refuses to start. That
holds for the variable's name and its value, against every other secret variable the config names: the owner, queue and
confirm token, the forge tokens (`token_env`), and the webhook, notify and trusted proxy secrets.

While `metrics_token_env` is absent or its variable is empty, `/metrics` takes only the
owner token, a web session or a trusted proxy's user. A wrong token gives 401; 404 means `metrics.prometheus.enabled`
is off. `fanin doctor` has a `metrics-token` row that reports an empty variable, a token that is too short
and one that another secret variable also holds.

## Reverse proxy login

Behind a reverse proxy that logs the user in (forward auth), the web UI can run commands without the owner token:

```yaml
trusted_proxy:
  cidrs: [192.0.2.10/32]     # the address the proxy connects to fanind from
  user_header: Remote-User   # the header the proxy sets to the logged-in user
```

A command is then accepted without a token when it comes straight from an address in `cidrs` and carries a
non-empty `user_header`; the event log records that user as the actor. The UI asks the daemon and skips the token
prompt. The owner token keeps working everywhere; worker and webhook calls are unchanged.

Anything that can connect from those addresses acts as the owner, so:

- list only the proxy's own address; `0.0.0.0/0` and `::/0` are refused;
- make the proxy set or overwrite `user_header` on every request and drop a client's own copy of it;
- keep `listen` unreachable for other hosts on that address;
- on a shared proxy host, also set a shared secret (below).

### Proxy secret

Other processes on the proxy host can connect from the same address. A shared secret narrows trust to the proxy
itself:

```yaml
trusted_proxy:
  cidrs: [192.0.2.10/32]
  user_header: Remote-User
  secret_header: X-Proxy-Secret   # a fixed header only the proxy adds
  secret_env: FANIN_PROXY_SECRET  # the variable that holds the secret
```

Both keys go together. Export a long random value in `FANIN_PROXY_SECRET` (the same file as the owner token, see
[Install](install.md#secrets)); `fanind` refuses to start when the variable is empty. Then make the proxy add
`X-Proxy-Secret: <that value>` to every request it forwards, for example with a request-header middleware or a
`proxy_set_header` / `header_up` directive, and drop a client's own copy of that header. A command without a token is
accepted only when the address, the user header and the secret all match (constant-time compare); a missing or wrong
secret is a 401 and a log line naming the header, never the value. The owner token, worker and webhook calls are
unchanged.

Without the block, commands need the token or an [OIDC sign-in](#web-sign-in-oidc).

## Web sign-in (OIDC)

The web UI signs the owner in through an OpenID Connect provider (Authentik, Keycloak, Authelia, Google, ...). No
provider is built in:

```yaml
oidc:
  issuer: https://auth.example.com/application/o/fanin/   # discovery at <issuer>/.well-known/openid-configuration
  client_id: fanin
  client_secret_file: /etc/fanin/oidc-secret              # the client secret alone, mode 0600
  redirect_url: https://fanin.example.com/auth/callback   # the path must be /auth/callback
  allowed_emails: [me@example.com]                        # a verified email, and/or:
  allowed_subjects: [4f1c0a52-...]                        # the provider's sub
```

At least one of `allowed_emails` and `allowed_subjects` is required. `issuer` must be https (http only for
`localhost` or a loopback address); the secret file must not be empty. The block is restart-only.

Register fanin at the provider as a confidential client with the authorization code flow (PKCE is used), the redirect
URI above, and the scopes `openid email`. Serve fanind over HTTPS (reverse proxy); the session cookie is `Secure`
when `redirect_url` is https. See [Operation](operation.md#web-sign-in).

## Listening

Workers report their results to the API at `listen`, on the same host. Keep it on loopback unless you want the web
UI on your network; then use a private address (never a public one) and put an HTTPS reverse proxy in front.

## Retired keys

`lanes` (use `max_parallel`), `machine` (use `host`), `oc-merge` (use `oc_merge`) and `review` (use
`review_skill`) are refused with that hint.

## Moved keys

`auto_answer` is not a setting any more: the autonomy policy lives in fanin's database
([`fanin autonomy`](operation.md#autonomy-policy-and-limits)). It never refuses a start.

At its first start with this version fanind takes your entries over once: `false` becomes the project's policy
`ask`, `true` becomes `autopilot`, and `false` under `defaults` also becomes the global `ask`. A policy you already
stored stays, and `true` does not override a global `ask`. If any project's value is neither `true` nor `false`,
nothing is taken over and the log and an `auto_answer_rejected` event name the project and the value; set the policy
with `fanin autonomy set` or correct the key, then restart fanind.

A project whose entry is not `true` and that has no policy of its own is treated as `ask`, also after the take-over,
for example one you add or rename later. `fanin autonomy` shows the stored settings, not that `ask`; set a policy
for the project with `fanin autonomy set --project <name> --policy ask|autopilot`.

`config validate`, `doctor` and the daemon's log at a start and at a reload say for each entry whether it
`still counts and must be kept` or `has no effect and can be deleted`. Delete an entry only when they say the second.

## Change the config at runtime

Edit the files, then tell the running `fanind` to load them again:

```sh
fanin config reload          # through the owner API
sudo systemctl reload fanind # SIGHUP does the same under systemd
```

The whole directory is checked like at start. If anything is wrong (a typo, a truncated file, a name that points
nowhere) the reload is refused with the file, the key and the fix, and `fanind` keeps running with the config it
had: a reload is all or nothing. The answer lists what changed and when it takes effect, and the same text is
recorded as a `config_reloaded` event:

```
config reloaded: live: projects.beta.max_parallel; next run: projects.beta.model; kept until restart: listen
```

| When | Keys |
|---|---|
| at once | `models`, `prices`, `hosts`, `worker_kinds`, a project file added or removed, and per project `max_parallel`, `max_active_prs`, `max_parked_prs`, `serial`, `serial_parallel`, `lanes`, `chain`, `backlog_pull`, `shared_red_min_prs`, `budgets`, `merge`, `intake`, `loop_stall_after`, `auto_answer_grace`, `scope_mode`, `scope_auto_widen`, `scope_companions`, `lessons`, `learn`, `gate`, `quality`, `permissions`, `color` |
| for the next run | the worker and its model (`worker_kind`, `worker_runtime`, `fallback`, `model`, `worker_model`, `roles`, `model_rules`), the review keys, the timeouts, the hooks and checks (`post_merge_hook`, `pre_go_check`, `pre_go_check_host`, `pre_go_check_timeout`, `verify`, `verify_run`, `explore`), `todo_file`, `worktree_dir` (a project without `host_paths`), `instructions` |
| after a restart only | `listen`, `store`, `log`, `owner_token_env`, `owner_confirm_token_env`, `queue_token_env`, `metrics_token_env`, `drain_timeout`, `api`, `self_deploy`, `notify`, `redaction`, `trusted_proxy`, `oidc`, `forges.yaml` (except that a `token_file` is read again at each reload), `picker`, `triggers.yaml`, and per project `path`, `host`, `hosts`, `host_paths`, `worktree_dir` (with `host_paths`), `forge`, `base`, `loop` |

A raised `max_parallel` starts queued tasks on the next scheduler step. A lowered one stops no running worker;
no new one starts until the running ones are below the new limit. A restart-only key keeps its old value and the
answer names it under `kept until restart`; restart `fanind` when you want it applied.

A project can leave the scheduler (its file removed or `loop` changed) only while none of its tasks is running,
gating or waiting on you; otherwise the reload is refused and nothing changes. Its queued tasks stay in the store
and are picked up when the project returns. A new `loop: fanin` project must use a forge that `fanind` already
serves and run on the local host; a `fanind` started without any `loop: fanin` project needs a restart to drive
one.

If the scheduler is busy and does not take the new config within 30 seconds, the reload is refused with
`scheduler busy, reload not applied` and nothing changes; run `fanin config reload` again. The log line
`sched: slow loop step` names the phase that held the scheduler.

## Check the config

`fanin config validate [DIR]` loads the directory (`DIR`, else `--config`, else `$FANIN_CONFIG`) and prints
`ok` with the project count. An invalid config exits 1 and names the file, the key path, the rule and the fix.
It also checks that the timing keys agree with each other and exits 1 with one line per broken relation, naming
both keys and the fix: `stall_after` below `worker_timeout`, `worker_timeout` at most `worker_max_wall`,
`loop_stall_after` at least `stall_after`, `verify_timeout` at most `push_verify_timeout`, and `drain_timeout` at
least each project's `review_timeout` and below the unit's `TimeoutStopSec` (45m).

`fanin config effective [--json] <project>` prints what `fanind` would use for one project: the daemon
settings, the project settings with every default applied, its host, its forge and its worker kind. Each value
carries a comment with where it comes from:

```yaml
settings:
  base: main                        # default
  review_skill: /pr-review          # fanin.yaml:9
  max_parallel: 1                   # projects/beta.yaml:5
```

`projects/beta.yaml:5` is a line of that project file, `fanin.yaml:9` a line under `defaults` (or a daemon key),
`default` a built-in default, `built-in` the `local` host and `environment` whether a secret variable is set.
Secrets show as `{env, set}`; their values are never printed. A project that does not exist exits 2 and lists
the known ones.

With `--json` the output is one JSON object with sorted keys; the same origins are under `origins`, keyed by
the path of the value (`/settings/max_parallel`). The order of keys and the text are the same on every run, so
the output can be saved and compared with `diff`.

## Formal verification

`formal_verify` is a project key only; it is never set under `defaults`.

```yaml
formal_verify:
  timeout: 20m              # default 20m; a run past it is killed and is no verdict
```

An unknown key under `formal_verify` is an error that names the key. The block has its defaults even when the
project does not write it, and `fanin config effective <project>` prints it. The areas themselves live in the
project's `.claude/skills/formal-verify-<area>/` skills.
