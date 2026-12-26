# Daemon and status

Status: implemented in `cmd/fanind`, `internal/config` and `cmd/fanin/cmd_status.go`. Direction:
[concept](../concept.md), migration step 3. The shadow importer of that step is in [shadow](shadow.md).

## Config (`internal/config`)

`config.Load(dir)` reads the config directory; the files, keys, defaults and rules are in [config](config.md),
the user-facing reference in [`docs/user/configuration.md`](../../user/configuration.md). `fanind` uses
`listen`, `store`, `log`, `owner_token_env` and the project names (file-name order).

## fanind

`fanind --config DIR [--shadow STATE_DIR]` (or `$FANIN_CONFIG`, `$FANIN_SHADOW`):

1. Loads the config and builds the `slog` logger it selects. A missing config, an empty owner token variable or a
   listen address it cannot bind refuses to start with a named error and exit 1.
2. Opens the store (`store.Open`). With `--shadow` it imports the bash state directory once, a failed import
   refusing to start, and keeps importing it until the stop ([shadow](shadow.md)).
3. When a project has `loop: fanin`, runs the [scheduler](sched.md) with the herdr runtime and the headless
   picker. A `loop: fanin` project on a remote host refuses to start. The per-run files go to `runs/` next to
   the store. The shadow import skips these projects. The forges these projects name read their PR gates and
   base CI (`Deps.Gates`, `Deps.BaseCI`): GitHub through `gh`, Gitea and Forgejo over their API with the token of
   `token_env`, which must be set or fanind refuses to start. The repo (`owner/name`) is read from the `origin`
   remote of the project's checkout on every read, and an unreadable origin is an error, never a verdict. The same
   forges merge on the owner's go (`Deps.Merger`): the PR is read, a merged one is success, else it is
   squash-merged with the subject `<title> (#n)`, a body of the PR summary and `merge.trailers`, bound to the gated
   head, GitHub retrying a network failure (MG-6). The post-merge hook
   (`hook.New`) and the pre-go check (`hook.NewPreGo`) run through the same runner, in `state/` next to the
   store (`Deps.StateDir`), which fanind creates at start; one it cannot create refuses the start. A scheduler
   that stops on an error (an unreadable store while it resumes) stops fanind with `fanind: scheduler stopped`
   and exit 1.
4. Serves the API (`api.New`) with the configured project order. Every consumer of a live or next-run key (the
   API's project list, placement and cost table, intake, verify, guard, permissions) reads the current config
   through `config.Source`, so a reload reaches it without a restart ([config](config.md#runtime-reload)).
5. SIGHUP (`deps.hangups`) and `POST /api/v1/config/reload` run the same `reload.Service` over the config
   directory: the result or the refusal is logged, and the `config_reloaded` event records what changed (CR-9).
   Without a `loop: fanin` project there is no scheduler, and a reload that adds one is refused naming the restart
   (CR-10).
6. The root context comes from `signal.NotifyContext` (SIGINT, SIGTERM). On stop fanind first drains
   (`drainDaemon`, RP-17 to RP-20): `drain.Stop` on the shared `drain.State`, then it waits for the scheduler loop,
   whose ctx does not end with the signal, to end on its own, then for the `fanin_verify` runs in flight
   (`VerifyIdle`), all within one `drain_timeout` (default 40m, on the injected clock). The API keeps serving
   meanwhile: reads and worker reports go on, and the routes marked `StartsWork` (go, task and project resume,
   promote, task add, verify init) and a new verify run answer 503 `draining`. Then it cancels every open request,
   so event streams end, waits up to `ShutdownGrace` (10 s) for them, stops the scheduler and closes the store. A
   stop is a clean exit (0); the store gains only the `drain_started` event and, past the deadline, an
   `activity_cut` event per activity cut. Without a scheduler the drain waits for the verify runs alone.
7. The systemd unit sets `KillMode=mixed` (SIGTERM to fanind alone, its children keep running through the drain)
   and `TimeoutStopSec=45min`: the longest activity is a review (30m default), `drain_timeout` adds margin, and 5m
   remain for the cut and the exit. `config.StopTimeout` mirrors the unit and a test reads the unit file (RP-19).

## Self-deploy trigger (`internal/selfdeploy`, SCENARIOS DP-8 to DP-12, DP-16)

With `self_deploy` set, fanind deploys merges of that project onto itself; without it nothing runs. Before it
existed every restart waited for someone to run the deploy: over 101 code merges from 2026-12-04 to 12-06 the
time from merge to restart was p50 3.7 min, p75 225 min, p90 665 min, and the slow cases were nobody being there.

`Deployer.Run` ticks on every store commit and every `selfdeploy.Interval` (30 s). Its state is the project's event
log alone, so a trigger lost to a crash or a restart fires on the next start (DP-10):

- A `merged` event newer than the last `deploy_started` (or a failure older than `retry_after`, default 20m) is
  owed a deploy. A live project lock or a task in `post_merge` holds the trigger back and records
  `deploy_waiting` with `reason` `merge` or `post_merge` (DP-9); a drain the operator started triggers nothing.
  The drain's wait also names a live run of a pending merged task (`activity`, DP-16): `Phases.Undeployed`, read from
  the record's `pending` list and the store; an unreadable record is a tick error.
- A merge owed a deploy, no retry, with a `deployed` event newer than `self_deploy.min_interval` (default 0, off)
  records `deploy_waiting` `reason=interval` (`the last deploy was at <time>; next not before <time>`) once and
  triggers nothing until then; the time is the `deployed` event's, so a restart keeps the wait (DP-26 to DP-29). A
  retry, a manual deploy and `fanin drain` ignore it; a log without a `deployed` event delays nothing. The snapshot's
  `deploy.wait` (`reason`, `detail`, `at`) is the newest `deploy_waiting` event newer than every `deploy_started` and
  `deployed` event, absent otherwise; `fanin status` and `fanin overview` print it as `deploy: waiting (<reason>):
  <detail>` under the deploy line (DP-32, DP-33).
- Otherwise it records `deploy_started` (`reason`: the last wait class, `retry` or `none`; `waited_s` since the
  first merge it covers; `merges`; `from`, the running commit) and runs `self_deploy.command` through `sh -c` in the
  state directory with `FANIN_STATE_DIR` set. The command must detach (the deploy restarts fanind and its cgroup);
  an exit other than 0 records `deploy_failed` `reason=command` (DP-11).
- While a started deploy is pending, every tick in drain records `deploy_waiting` with the first blocker of
  `fanin deploy ready` (`activity`, `post_merge`, `merge`, `spawn`) or `build` when nothing is in flight. Past
  `selfdeploy.DrainLimit` (1 h) it records `deploy_failed` `reason=not_restarted` (restart blocked, DP-11).
  Without a drain after `StartGrace` (2 min) the deploy ended: still `BEHIND` in `deploy.json` is a failed build or
  check, `not_restarted`; otherwise there was nothing to deploy (docs only) and nothing is recorded (DP-10).
- A fanind that runs a commit other than `from` records `deployed` once (`from`, `head`, `reason`, `waited_s` of
  the wait in drain, `since_merge_s` from the first merge to the restart).

Each wait class is recorded once per change, so the log reads as the deploy's timeline. Expected after: a merge
reaches the daemon within one tick plus the drain and the build (a few minutes) unless a merge, a post-merge step
or a long activity is in flight, and then the event names it.

## Snapshot additions

The snapshot ([api](api.md)) carries what `fanin status` needs:

- `projects`: the configured projects in file-name order, then any other project the store names, sorted.
- `locks`: every project lock row. `stale` is true when the lease ran out at the server's clock or the holder is
  neither an open task nor an unfinished run of one: a lock left behind by a dead loop.
- `latest`: the newest event of each project.

The daemon keeps the last built snapshot with the facts it read from the store. Requests of one key share one build,
and `why` reads the kept facts while they are current ([api](api.md), AC-38, AC-39).

## fanin status (SCENARIOS ST-1)

`fanin --daemon-url URL status [project...]` reads the snapshot and prints one line per project, all projects in
config order without arguments, the named ones in the given order otherwise (an unknown name is an error):

```
alpha  loop=active  worker=1  merge=held by r1  last: 2026-03-04T05:06:07Z run_started a1: run 1  open: ready 1, blocked 1
gamma  loop=idle  worker=0  merge=stale (r0)  last: 2026-03-04T05:06:07Z hold_set: merge hold h2: hook failed  open: needs-owner 1, ci hold (fix g9)
```

| Field | Meaning |
|---|---|
| `loop` | `active` while a task is `running`, `gating` or `post_merge`, else `idle` |
| `worker` | unfinished runs of the project's open tasks |
| `merge` | `free`, `held by <holder>` or `stale (<holder>)` |
| `last` | the project's newest event: time, type, task and detail; `-` without one |
| `open` | non-zero counts of ready, blocked (a dependency is still open), paused, needs-owner and failed tasks, then each active hold (`ci hold (fix <task>)`); `-` when nothing is open |

An unreachable daemon or an unknown state in the snapshot is an error with exit 1, never an empty status.

## Gate phase lines (SCENARIOS ST-8 to ST-10)

`status`, `overview` and `why` print the gate of a gating task from the snapshot's `gate` object ([gate](gate.md)
"Gate phase"). The words are the daemon's (`word`, `sentence`); the CLI derives no phase.

`GET /api/v1/tasks/{id}/why` answers a gating task with that `gate` object, and reason `gate` takes its sentence. A
stale verdict keeps the reason's own sentence, which names both heads (SCENARIOS UI-31). `next_look` is the due time
of the task's first armed gate timer (`gate_retry`, `gate_wait`, `gate_settle`, `gate_poll`), absent without one: only
the daemon knows the backoff, the poll interval and a review's re-gate.

A task line is `<id>  <word>  <time>  #<pr>  <detail>`:

- `<time>` is the age of `since`: `40 s`, `7 min` or `1 h 35 min`, `-` without one. `#<pr>` is omitted without a PR.
- `<detail>` is `G/T` in `ci_runs` (checks green of all), then `, about N min` while the ETA is ahead, then
  `; review ready`; `CI G/T` in `review_runs` with checks; `behind <task>` in `merge_turn` behind a task; else the
  sentence.

Tasks that wait on the owner come first under `needs you`, oldest first. The others follow under `gating` in the
order `merging`, `merge_turn`, `ci_runs`, `review_runs`, `catching_up`, `being_fixed`, `held`, `unreadable`, then a
phase the CLI does not know; within a phase the oldest first. A task without `since` sorts after those with one.
`status` puts the groups under the project's line; `overview` prints one `Gate` block of all shown projects before the
boards. An empty group, or no gating task at all, prints nothing.

`why` prints, for an answer with `gate`: `<id>  <word> <time>  head <head>` (7 characters of the head), the answer's sentence, the conditions
`up to date` (`yes`, `behind N`, `conflict`, `unknown`), `CI` (`<state>  G/T`, then ` · open: <names>` and
` · failed: <names>` when there are any), `review` and `merge turn` (state, `behind <task>`), then `who acts:` and
`next look:`: `after your action` when it waits on the owner; else `at the latest in <time until next_look, rounded
up>`, preceded by `when a check finishes, ` in `ci_runs`, or `due now` once it passed. Without `next_look` there is no
`next look:` line. Without `gate` `why` prints the sentence alone.

`$COLUMNS` is the width; unset or unreadable means no limit. A wider task line loses its detail; a wider condition row
of `why` is cut, never before the end of its state.
