# Operation

## Starting fanind

Under systemd (see [Install](install.md)): `sudo systemctl start|stop|restart fanind` and `systemctl status
fanind`. By hand:

```sh
export FANIN_OWNER_TOKEN=...        # the name set in owner_token_env
fanind --config /path/to/config
```

`fanind` opens (or creates) the store, serves the API on `listen` and logs `fanind: serving` with the address.
It exits with 1 and a message naming the fix when the config is missing or invalid, the token variable or a
webhook secret variable is empty, or the address is taken.

SIGINT or SIGTERM stops it after a drain (see [Stopping and draining](#stopping-and-draining)): open requests end,
the store is closed and the exit code is 0. A stop changes no task.
SIGHUP reloads the config directory without a stop, see
[Change the config at runtime](configuration.md#change-the-config-at-runtime).

### Webhooks, cron and releases

With a `triggers.yaml` ([Configuration](configuration.md#triggersyaml)), `fanind` also serves
`POST /api/v1/webhooks/<name>` and runs the cron entries and release deploys. A webhook needs no owner token but a
valid signature; a wrong one gets 401 and queues nothing. To reach it from a forge, expose only that path (for
example through a reverse proxy at `https://hooks.example.com`), never the rest of the API.

Cron and release tasks are logged as `intake: cron task queued` and `intake: release bump queued`; a failed
release deploy is logged at `ERROR` with the reason and queues nothing. A release still waiting in the queue when
`fanind` stops is dropped; redeliver it from the forge's webhook page.

## fanin status

```sh
fanin --daemon-url http://127.0.0.1:7420 status          # every project, in config order
fanin --daemon-url http://127.0.0.1:7420 status alpha    # only alpha
```

`--daemon-url` falls back to `$FANIN_URL`. The first line is `fanind <version> (<commit>)`, the build of the
running daemon. Each project line shows:

- `loop=active|idle`: whether a task of the project is running, in its gates or in post-merge.
- `worker=<n>`: the workers still running.
- `merge=free`, `held by <holder>` or `stale (<holder>)`: the project lock. `stale` means the lease ran out or its
  holder is gone; the lock is free to take.
- `last:` the newest event of the project.
- `open:` ready, blocked, waits (queued behind the project's active PR, with its number and task), paused, needs-owner, failed and stranded tasks (queued behind a failed or canceled
  task), and the active holds; a `merge` or `stop` hold names its reason, the failed post-merge hook's last
  output line.

With `placement.load` observe or enforce, each host also gets a line after the first line, such as
`host A  full  load 3.1 per core  memory 12 %  disk 40 GiB  workers 6 of 6  holds 4 tasks since 14:02`: the state (`full`,
`has room` or `no reading`), the load per core, the memory available, the free disk and the live workers against `max_workers`,
and the tasks the host holds with the time (UTC) of the oldest. With `observe` the line says `would hold 4 tasks since
14:02`, since nothing waits; a host with room lists no held task. A top-ranked project's line has `top` after its name; a
normal one shows no rank.

### When a host is full

With `placement.load: enforce` a task about to start (a new one, or one that continues an earlier run) waits while its
host is full or has sent no usable load reading. `fanin why <task>` says which: `task t12 waits: host A is full (load
3.1 per core for 2 min, limit 1.0). It starts when host A has room.`, or `host A has given no load reading for 2 min.`
The task stays queued: no picker runs, no run is written, and no stalled
question is raised; it starts by itself once the host has room again.

A host is full when one measure is over its limit: the live workers at `max_workers`, a disk below 10 GiB or 5 % free,
less than 4 GiB or 10 % memory available (macOS also at pressure `warn`), a load of 1.0 per core in four readings in a
row (about 90 s; one test run that fills every core for a moment does not), or swap being written at over 1 MiB/s twice
in a row. The live workers are the runs that work: a run whose task is gating, paused, waits for you or is after its
merge does not count. It has room again only after two readings in a row (60 s) under the lower limits. Each start of
the last 3 min counts as 2 cores and 4 GiB on top of the reading, so an idle 16-core host takes 7 starts at once and
then waits a little.

A start also waits on a host that still has room when the newest reading plus that charge (2 cores for each start of the
last 3 min and 2 for this one) reaches 1.0 per core: one high reading does not make the host full, but it holds the next
ordinary start. `fanin status` and the Hosts view then still show the host with room, while `fanin why <task>` names the
newest reading plus that charge, without a time: a 16-core host that reads 1.2 per core with no start in the last 3 min
shows `host A is full (load 1.3 per core, limit 1.0)`. The start goes ahead at the
next reading whose charge stays under 1.0.

- The fix lane, `high` tasks (except learn and curate tasks, although they are `high`) and your start now still start
  on a host that is full by its load or memory, one per host every 3 min; they wait like any task while the host is at `max_workers` (start now passes that one), short of disk, below
  5 % memory or at memory pressure `critical`. A handover and a nudge to a running worker are never held.
- Projects that wait for one host share its free slots: the fix lane first, then the projects with `rank: top`, then the
  others, each by the task that waited longest that could start now (a fix task behind a busy fix lane, or one no host takes, does not count).
  A task of a normal project is told how many top-ranked tasks start before
  it.
- When a host stays full for 30 min while a task waits for it, you get one note with the host, the measure and the
  waiting tasks; the next one only after the host had room in between.

What to do: load from outside fanin does not clear by waiting. Stop what else runs on the host, free disk (old run
directories, build caches), give the project another host in its `hosts` list, or raise `max_workers` when the measure
is the workers. To go back to starting regardless of the load, set `placement.load: observe` and `fanin reload`.

In every `placement.load` mode, under the host lines, a host that has had free places for 15 minutes while queued work
that may run there waits gets one more line, such as
`Host far: 3 of 4 places free for 20 min while 5 tasks wait. 4 stand behind t-1, which is running.` It counts the
free places (`max_workers` less the runs that hold a slot; a run that gates or waits for you holds none) and the waiting
tasks, and names the one cause that holds the most of them back: the task at the end of their wait and what that task
does, in the words of `fanin why`. Start there: `fanin why t-1`. Without a root task the line names the wait itself, such
as `5 of them wait: project paused.`; `nothing holds them, yet none starts` means the scheduler leaves a ready task alone,
which `fanind` also logs as a warning. A host that is not up, full or unknown by load (with `observe` or `enforce`), or
at `max_workers` gets no such line. Its workers are the same runs that hold a slot, so runs that gate or wait for you
never make it full. Nor does any host get the line while a drain or a deploy drain holds every start, or one that no `loop: fanin` project lists any more. The line only reports: `fanind` starts, asks and
changes nothing because of it. The same state is in the `host_idle` events and the metric `fanin_host_idle_places`.

A project with `serial_parallel: lanes` gets one line per lane under its project line, such as
`lane ui: a12 running; 2 queued, a14 waits on a12: lane ui busy` or `lane backend: free; 1 queued`: the tasks that
hold the lane (or `free`), how many of its tasks are queued and the first one's waiting line. Fix-lane tasks hold no
lane and are not listed.

Under each project line, and before the lanes, the gating tasks show where their gate is, in the web UI's words:

```
  needs you
    a2  Waits for your go  12 min  #616  Green on 1a2b3c4; it merges on your go.
  gating
    a1  CI runs  7 min  #606  9/12, about 6 min; review ready
```

Each line has the task, the phase, how long it has lasted, the PR and a detail. Tasks that wait on you come first.
With `$COLUMNS` set, a line that is too long loses its detail.

A daemon that cannot be reached is an error (exit 1), never an empty status.

## fanin why

```sh
fanin why t1    # task t1 waits for the owner's answer to question q3.
```

`fanin why <task>` prints in one sentence what holds a task, from `GET /api/v1/tasks/{id}/why` (read token), which
answers `{reason_code, sentence, since}` and, for a gating task, `gate` (the object of the snapshot) and `next_look`
(when its armed gate timer is due). A gating task prints more than the sentence:

```
a1  CI runs 7 min  head bb8b927

CI runs on bb8b927: 9 of 12 green, test and e2e still running.

  up to date   yes
  CI           running  9/12 · open: test, e2e
  review       ready
  merge turn   none

who acts: CI
next look: when a check finishes, at the latest in 30 s
```

The `next look` line is missing when no gate timer is armed. The sentence of reason `gate` is the gate's own; after a
new head it still names the old and the new one. The first reason that applies wins:

1. `terminal`: the task is done or canceled.
2. `owner_question`: an open question waits for your answer; `owner_action`: the task is in the backlog, paused,
   needs-owner or failed with no open question.
3. `hold`: a hold of the project, named with its kind and reason, or a wait for the deploy: fanind drains and takes
   the task's next step afterwards.
4. `project_paused`: the project is paused.
5. `after_tasks`: its after-tasks, resolved through `superseded_by`, are not done.
6. `pr_limit`: it waits behind the project's open PR #n of task Y.
7. `no_slot`: every worker slot is busy. For a red PR whose fix round waits, the running tasks that hold the slots
   are named.
8. `undriven`: fanind found nothing driving the task on two reconcile passes; the sentence names the repair you
    confirm with `fanin task repair <task>` (see "Undriven tasks").
9. `worker_running`: its worker runs; `lease`: fanind runs a lease (kind, since) for it, or still runs the verify of
   the reported run, after which the gate starts.
10. `gate`: it waits for CI, review, your go or a re-gate, on PR #n at head abc1234.
11. `timer`: an armed timer and its next fire time; `ready`: nothing holds a queued task, the next tick starts it.
12. `no_driver`: nothing moves it. That is a bug: fanind logs it as an error with the `task_id`.

When fanind could not handle a timer of the task, the sentence of any of these reasons also names the timer, the error
and the next try. The other tasks of the project go on meanwhile; fanind tries the timer again after 30 s, then after
twice the last wait each time, at most 30 min:

```
run t7-1 of task t7 is working, so its worker drives it; its stall timer failed: <error>, tried again at 2026-12-25T18:04:00Z.
```

When no host of the project takes the task now, the code is `timer` too and the sentence names the reason of each host: it
is down, lacks a label or the mirror, or did not pass the `host_check`
([a project on several hosts](configuration.md#a-project-on-several-hosts)):

```
task t12 waits: host A lacks docker, host B is unreachable.
task t12 waits: its worktree is on host A, which is unreachable. A started task never moves.
task t12 waits: it needs docker, only host B has it, and host B is unreachable.
```

An unknown task answers 404 (exit 1); a store that cannot be read answers 500, never a guessed reason. The owner MCP
tool `fanin_why` (`task`) answers the same JSON.

### Undriven tasks

Every open task needs a driver: a working run, a timer, a lease, an open question, a hold, an after task, your go
or its queue slot. A task in the backlog is parked on purpose and never flagged. When the reconcile pass finds a
running, gating or merging task with none of them on two passes in a row, it flags the task `undriven` once: one push note, the task under "Needs you" with the attention
`undriven`, `fanin why` code `undriven`, and its PR parked instead of holding the active PR slot. The attention
names the repair, and nothing runs it on its own:

- `take_report`: the run reported, then sent a late `done_pr`; the repair adopts that PR and starts the gate.
- `retry_gate`: the run reported a PR that nothing gates; the repair gates it again.
- `resume`: anything else; the repair ends the open run and queues the task for a fresh one.

`fanin task repair <task>` (owner token, `POST /api/v1/tasks/{id}/repair`) runs exactly that repair. When the task
got a driver meanwhile (a new run, a question, a lease, a timer, a changed state), it is refused with 409 and the
reason, and nothing changes. A backlog task is always refused; `fanin task promote` queues it. A task
that gets its driver back on its own leaves the list by itself.

## Owner commands

All of them need `--daemon-url` (or `$FANIN_URL`) and the owner token (`--token` or `$FANIN_TOKEN`); each prints
the task, hold or project and what happened. A refused or failed command exits with 1 and names the reason.

```sh
fanin answer t1 2              # pick option 2 of t1's open question
fanin answer t1 ship it today  # free text, only where the question allows it
fanin answer t1 --text "use a table"   # types the text into the dialog's "Type something." option
fanin answer t1 3 --text "add the failure test"  # Send it back on a green PR that waits for your go; the text is required
fanin answer t1 --question q1 --revision 4 2  # only if q1 is still t1's open question at revision 4
                                 # --question is required when t1 has several open questions
fanin go t1                    # ask for the go of a task in its gates; prints the pending confirmation id
fanin confirm cf-…             # approve it with $FANIN_CONFIRM_TOKEN: the go (or cancel) runs now
fanin deny cf-…                # deny it; nothing changes
fanin go t1 --confirm          # ask and approve in one step, for you at a terminal with $FANIN_CONFIRM_TOKEN set
fanin decision list --open     # routine decisions of tasks whose PR has not merged yet (pending); the merge confirms them
fanin decision overturn d1 --text "use a table"  # correct a pending or confirmed one: sent to the running worker, else (always once merged) queued as a follow-up task; either updates the spec
fanin hold lift h1             # lift a hold after the cause is fixed
fanin hold add ci --project alpha --fix t5 --reason "CI job timeout"  # main is red, no ci hold: t5 fixes it
fanin hold add ci --project alpha --fix t5 --scope branches --prs 12,15  # lifted only by t5's merge, never by a green main
fanin hold fix h1 t7           # the ci hold h1 waits for t7's merge, an existing task, instead of its fix task
fanin hold add release --project alpha --pr 88 --reason "v1.4.0"  # freeze alpha's merges until release PR #88 ends
fanin stats rebuild            # re-derive the metrics facts from the event log and the ledger; prints the counts
fanin stats report             # weekly report from the stats API: metrics against targets and the previous window, the tokens per merged PR (median and p90 per project and model, and the opus merges a sonnet likely solves), and the runs that lost the prompt cache while waiting; --range, --project
fanin stats after-windows      # overlap windows of after-edges, from the event log; --project P, --since 14d
fanin stats breakdown          # owner interventions per project; --by kind, --range 24h, --project P, --metric M
fanin stats learn              # learn tasks: cause, state, PR, the cause's reds before and after the merge, verdict; --project P
fanin stats causes             # recurring costs per 100 gated tasks against the window before; --range, --project
fanin pause alpha              # stop alpha before its next worker; stays stopped until resume
fanin pause alpha --for 2h     # same, and resume by itself after 2 hours
fanin resume alpha             # let alpha start workers again
fanin verify init alpha        # queue the one-time setup task that writes alpha's verify skill; prints its ID
fanin verify status alpha      # one line per feature of alpha: verdict, short head, age, history strip (oldest first, p pass, f fail, . none), REGRESSION marker; then gap counts. No project: all
fanin verify show a12          # task a12's newest verify run: touched and driven features, verdict, reasons, evidence (kind, name, URL); both take --json (the API's wire types)
fanin config reload            # load the config directory again; prints what changed and when it takes effect
fanin wait --owner             # block until something needs the owner; prints one event
# A short --task below is refused as written: complete the text and pass --allow, or add --accept-warnings.
fanin task add --accept-warnings --project alpha --task "fix the build" --model opus   # queue an owner task; prints its ID
fanin task add --project alpha --analyze "why is CI slow?"           # queue an owner question
fanin task add --project alpha --plan "split the store by table"     # plan it first, queue on your approval
fanin task add --accept-warnings --project alpha --task "fix the crash" --priority high  # starts before the queued normal tasks
fanin task add --accept-warnings --project alpha --task "rework the gate" --label risky --upgrade  # input of the project's model_rules
fanin task list --project alpha  # open tasks, with their `after` dependencies
fanin task list --state done --project alpha  # finished tasks, newest first; also failed or canceled
fanin task events t1                                                # the newest 50 events of t1 (--limit N), oldest first; "older events pruned: N" first when the output starts at the first event after retention pruned
fanin task import batch.chain --project alpha --accept-warnings                      # queue a chain file
fanin task add --check --project alpha --task "fix the build"        # print the findings and lane, queue nothing
fanin task add --accept-warnings --project alpha --task "fix the build"  # queue a task despite its findings
fanin task cancel t1 --reason "merged outside fanind"                # end a stale task for good
fanin task cancel t1 --cascade                                    # cancel what waits on t1 too
fanin task cancel t1 --replacement t7                               # tasks that waited on t1 wait on t7
fanin task cancel t1 --reason "obsolete" --confirm                  # ask and approve at once ($FANIN_CONFIRM_TOKEN)
fanin task supersede t1 t7 --reason "redo"                         # failed or canceled t1 is replaced by t7
fanin task add --accept-warnings --project alpha --task "redo the gate" --replaces t1 # the new task supersedes t1
fanin task add --accept-warnings --project alpha --task "fix the login" --found-by production # who found the defect
fanin task resume t1 --note "the stub is the cause" # also hand the next run a note (once, in its prompt)
fanin task resume t1 --reason "budget raised"                       # queue a paused, blocked or failed task again
fanin task release t2 --reason "t1 is obsolete"                     # drop t2's waits on failed or canceled tasks
fanin task release t2 --drop-after t1                               # drop only the wait on t1
fanin task priority t3 high                                         # let queued t3 overtake the normal tasks
fanin task add --accept-warnings --project alpha --task "restyle the queue" --lane ui  # queue a task in lane ui (serial_parallel lanes)
fanin task lane t3 backend                                          # move queued t3 into lane backend
fanin task edit t3 --task-file t3.md --priority high              # change queued t3 before its first run starts
fanin task move t3 --before t1                                      # put queued t3 in front of t1 (both in the fix lane, or neither)
fanin task batch alpha t4=top t5=after:t4 t3=high                 # several moves and priorities in one go; prints the undo
fanin task expedite t3 --reason "unblocks the release"              # start t3 now through the fix lane
fanin task expedite t3 --reason "release blocker" --now            # ... and start it at the next pass, ahead of all
fanin task scope t3 --add docs/dev/ --add "cmd/**"                  # widen t3's allowed_paths
fanin task add --accept-warnings --backlog --project alpha --task "try a faster index" # file an idea; it is never picked
fanin task promote t9 --reason "worth doing now"                    # backlog -> queued, the next tick may pick it
fanin task drop t9 --reason "not needed"                            # cancel a backlog idea
fanin task repair t5                                                # confirm the repair an undriven task names
fanin milestone add --project alpha --title "search" --goal "find any doc by a word"  # file a planned milestone
fanin task add --accept-warnings --project alpha --task "index the docs" --milestone alpha-m1 --size L  # a task of the milestone
fanin task milestone t9 --milestone alpha-m1 --size S              # move t9 in (--none moves it out)
fanin milestone propose alpha-m1                                    # ask yourself the start question
fanin milestone list --project alpha                                # milestones with progress and forecast
fanin milestone show alpha-m1                                       # the report, the retro and the tasks
fanin milestone close alpha-m1 --reason "goal dropped"             # close it and write the retrospective
```

The approval shows who asked: you on the command line, an assistant, or "the API", which includes requests from the web UI.

**New task** in the web UI header (behind "⋯" on a phone) queues a task without the CLI: project, model (the
project's worker models, or the project default), priority, shape (PR, Analyze, Plan), the text, allowed paths, lane
(lanes projects only) and the tasks it waits for. Allowed paths suggests the folders and files of the project's
repository as you type (↑↓ and Enter, a folder opens, a file or **Add** makes a chip; globs work); a project on
another host has no tree to browse, so type its paths. While you type, the **Intake check** panel shows what intake
says about the task: "Intake accepts this task", or each warning (`no_allowed_paths`, `short_text`, `no_tests`,
`no_docs`, `no_recommended_model`, `after_done`, `path_missing`) with its fix. **Queue task** works only when intake accepts the task; with warnings
tick "Queue it with these N warnings" first. A project with `intake.strict: true` refuses a task with any warning, so
fix them. A refused value (a path with `..`, an unknown waits-for task) shows at its field and nothing is queued.

**Where to find and overturn a worker decision.** A worker decides a routine question with its own recommendation and
writes the decision into the spec in the same PR; the merge of that PR confirms it, and a task that ends without a merge
voids it. Nothing waits for you, so the web UI has no Decisions badge, tab or nav link. Open the **Decisions log** from the
header "⋯" menu (`#decisions`): it lists every decision newest first, filtered by project and state (confirmed, pending,
void, overturned) and searchable by question, choice or task id; its "Open" button leads to the task. A task's own
**Decisions (n)** section shows each decision with its choice, the reason, its state and where it stands in the spec. To
change one, press "Overturn…" under it (confirmed or pending decisions only), write what it should be instead and check the
effect on the confirm card: a merged decision queues a follow-up task, a pending one tells the running worker. The command
line does the same with `fanin decision overturn`. `fanin decision confirm` and `POST /api/v1/decisions/confirm` are gone
and answer 410.

- `fanin wait` survives a restart of fanind (a deploy): a dropped connection or a 5xx reconnects with the same
  `--after` cursor after a backoff that doubles from 500ms up to 10s, so a follower gets the next event once. It
  ends only with an event, a 4xx (such as a wrong token), Ctrl-C, or a refused connection before fanind was ever
  reached (a wrong `FANIN_URL`).

- A project has at most `max_active_prs` active PRs (default 1: running, gating or queued for their own resume)
  and `max_parked_prs` parked ones (default 2: paused, needs-owner, failed, or gating with its merge held). The PR
  limit is apart from the slots (`max_parallel`): a task in gating takes no slot, so the next queued task starts
  while CI and review run, as long as `max_active_prs` is above `max_parallel` (`fanin config validate` warns when
  it is not; for values to start from see [Choose the limits](#choose-the-limits)). A red PR that goes back to its
  worker waits for a free slot and starts before queued new work; with
  `return_slots` set it starts at once on one of those extra slots, which new tasks never take. While
  the active limit is full, the overview and the board list the other tasks under Next with
  `waits (active PR #<n> of <task>)`. A parked PR does not block new work until the parked limit is reached; then
  no ordinary task starts and the waiting tasks show `parked PRs at the ceiling`. A project with `serial: true`
  starts no second task while one has an open PR or a live worker, even while that one asks you or gates; the
  next starts after its merge or cancel; with `serial_parallel: disjoint` a task whose `allowed_paths` overlap no
  holder's starts beside it, and an overlapping one shows `paths overlap <task>`; with `serial_parallel: lanes` one
  task per lane holds it, the highest-priority ready task of a free lane starts, and a task of a busy lane shows
  `waits on <task>: lane <name> busy` (see Lanes below); with `serial_parallel: optimistic` any task starts while fewer
  than `max_parallel` tasks hold the project, and the next one shows `<n> tasks hold it, max_parallel reached`. With
  any `serial_parallel` mode, a holder whose next step is yours (`needs_owner`, `paused` for your answer, or a PR that
  waits for your go or failed the guarded-path check) frees its lane, its place and its fix lane slot; under `lanes`
  and `disjoint` it keeps only the files its PR changes (its `allowed_paths` until fanind has read them; shared
  ratchet files never count): a task whose `allowed_paths` may touch one of them, or that has none, shows `waits on
  <task>: it waits for the owner and holds <file>` (short `reserved by <task>`), and every other task starts. Under
  `optimistic` it keeps no file: any task starts beside it as beside a running holder. At `max_parked_prs` such
  holders no new ordinary task starts (`<n> tasks wait for the owner, max_parked_prs is <m>`) and you get one
  question naming them; after your go the PR merges even when another task now runs in its lane. The board and
  `fanin overview` tell a task that waits as planned (behind PR #n under `max_active_prs`, behind its
  after-task, a fix lane or a slot: it ends by itself) from a stuck one (no driver, a failed or canceled
  predecessor, an open question, a hold, a pause, a PR that waits for you and holds a file the task may touch):
  `fanin overview` lists them in a `waiting as planned (n)` and a
  `stuck (n)` group, each naming the PR or task it waits behind, and the web queue shows the same two counts. When
  the PR a stuck task waits behind waits for you, that PR is itself listed for you: under ready for go with `give the
  go for head <head>`, or under waiting for owner with what to do (`give the go for head <head>: the PR changes a
  guarded path`, or `answer question <id>`). You get one question only for a parked PR that waits
  for you and has no open question of its own, naming it and why it is parked; a PR held by a
  hold or red outside its diff unparks without you. Only PRs that wait for you count toward `max_parked_prs`: a PR
  waiting on a hold or a fix is named in the reason (`not counted, waiting on a hold or fix`) but never fills the
  ceiling. A task that continues a PR (`--branch`, `--pr`), a plan and the fix lane still start; a stack added with
  `--after` counts like any other task. Merge or cancel the task to free its PR.
- The fix lane starts regardless of both limits and `max_parallel`, up to `fix_lane_slots` running tasks per project
  (default 2); a lane task that parks (paused, needs-owner, failed, or gating behind a hold that stops its merge) frees its slot, and the fix task of an active ci hold always starts, on one extra slot past the lane's if need be; a task added with `--fix-for` a running lane task starts without a free lane slot, one level deep (a fix of that fix is refused and you get one question, `fix_blocked` reason `depth`); a lane task that waits for a slot says which lane tasks hold them: the fix task of a ci hold, the
  suspect fix fanind queues (not for a test that passes on main: then the red is the branch's own and its worker is nudged instead), and `fanin task add --project <p> --task "..." --fix-for <task|pr|hold>`. With a task
  or PR, that task waits until the fix merges and is then queued again once. If a fix-lane task parks, you get a
  question naming the chain it blocks and what it waits for (a ci hold, a predecessor, its PR, else you); none while
  it has another open question, so it follows once you answered that. If main's CI goes red on its own, fanind opens the ci hold itself within 5
  minutes (see Holds and pauses); `fanin hold add ci --project <p> --fix <task>` opens one by hand at once.
- A ready lane task that has a lane slot but cannot start (a stop hold, no free physical slot, an unreadable store) is reported at once: one `fix_blocked` event with the reason and one owner question naming the cause and the command that clears it (for a stop hold, `fanin hold lift`). A `no_slot` question stays open while no slot is free and closes when the task starts, which happens on its own as soon as a running task frees a slot; you need not answer it. A lane task that waits for a lane slot behind running lane tasks is not reported. The snapshot's per-project `fix_lane` shows the oldest lane task with its `blocked_reason`.
- A lane task you resume after it parked does not keep its old slot: it waits in lane order and takes the next free lane slot, so two tasks resumed at once never wait on each other. On every pass fanind checks that no lane slot is held by a task that has no active run while other lane tasks wait, and that no tasks wait on each other in a circle (through `after`, the lane or a hold). A stale slot is freed at once and the oldest waiting lane task starts; a circle of `after` edges or holds is left for you to break. Either way you get one note starting `scheduler invariant violated` and the task carries a `sched_invariant_violated` event.
- `go` and `task cancel` act in two steps (ADR-0023). With the owner token (`$FANIN_TOKEN`) they only ask: the
  command checks the task as before (a refusal still exits 1) and prints `<task>: <go|cancel> waits for the owner's
  confirmation <id> until <time>; approve: fanin confirm <id>, deny: fanin deny <id>`. Nothing changes until you run
  `fanin confirm <id>` (or Approve in the web UI) within 15 minutes; `fanin deny <id>` drops it, and a confirmation
  that expired or was already answered is refused with the daemon's message (exit 1). `fanin confirm`, `fanin deny`
  and `--confirm` read the confirm token from `$FANIN_CONFIRM_TOKEN`: set it in your own terminal only, never in an
  agent's or worker's environment. Unset, they print the fix (`export FANIN_CONFIRM_TOKEN=…`), exit 2 and send nothing.
  `--confirm` on `go` and `task cancel` asks and approves in one command; when the approval fails the confirmation
  stays pending and the command names its id.
- `task cancel` ends a queued, running, gating or blocked task: its worker's pane closes and its slot goes to
  the next task. It merges nothing and leaves the PR as it is. A done or merged task is refused.
  `--replacement <id>` moves the waits of the queued tasks that waited on it to that task; a replacement that
  is failed, canceled, of another project or would make the waits circular is refused and nothing changes.
  The replacement is also recorded as the task's `superseded_by`. A title never names a replacement: without one,
  each waiting task drops its wait on the canceled task at once, as the answer `release` would, and runs once
  its other waits are done. No question is asked; each drop is a decision record (`fanin decision list --open`,
  chosen `release`, why `predecessor canceled without replacement`) and a `task_released` event. A question of
  that kind left from an earlier version is released the same way when fanind starts.
  `--cascade` cancels the queued tasks that wait on it too, recursively, with the same reason; it cannot be
  combined with `--replacement`, and without it nothing cascades. The MCP tool `fanin_cancel` takes `cascade`.
- `task supersede <old> <new>` records that the failed or canceled `old` is replaced by `new`, also after the
  cancel. A wait on `old` follows `superseded_by` to the end of the chain (at most 16 hops): a done end counts as
  done, an open end as waiting, and the open stuck questions it answers close. Unknown ids, `old` equal to `new`, a
  done or still open `old`, a canceled `new`, another project or a cycle is refused naming the rule, and nothing
  changes. `task add --replaces <old>`, `replaces` in an import and a last `|replaces=<id>` segment on a chain line
  do the same when the new task is queued. A chain that cannot be resolved (a cycle) shows that task's own waits
  with `after unresolved: <error>` in `fanin task list`; the other tasks are listed as usual.
- `fanin answer <task> <n> --note TEXT` and `fanin task resume <task> --note TEXT` hand the task's next run a note:
  it is stored as an `owner_note` event (visible in `task events`) and the next run's prompt carries it once under
  `Note from the owner:`; the runs after it do not. The note is allowed on every question whose answer queues the
  task for a fresh run (a stuck question's resume, redirect or open pr, any question of a task without a live run),
  whatever `allow_text` says; `allow_text` still governs the free-text answer. An empty note is refused, and so is a
  note where no next run follows (cancel, release dependents, a worker's live question, a parked, milestone, gated
  or mockup answer): the command then changes nothing. The API takes it as `note` of the answer and resume bodies.
  When a run reported `blocked` and you answer `resume` (or run `task resume`) without a note, the next run is told to
  take the option it recommended, record it as its decision and not ask again. Leave a note to say something else.
- `task resume` queues a paused, needs-owner or failed task again: its open run ends, its pane closes and its open
  question closes. The next run skips the picker, continues on the last run's branch and gets its handover, so it
  carries on with an open PR instead of opening a new one. The resumed task has one more run: its next spent
  budget pauses it again. A running task is refused unless its run never started (no terminal was created); that
  one is queued again too. Any other state is refused.
- `task release` lets a queued task run that waits (`--after`) on a failed or canceled task: those waits are
  dropped, waits on other tasks stay. `--drop-after <id>` drops only that wait; a live or unrelated task there is
  refused. A task with no such wait is refused.
- `--after ID` starts the task once `ID` is done. `--after ID@verified` also needs `ID`'s post-merge hook to have
  passed: a failed hook, a hook that never reported or one still running keeps the task queued, and
  `fanin why <task>` says which. Lift the hold and re-run the hook, or edit the wait to plain `ID`, to let it go.
  `task add` refuses `@verified` where it can never be met and names the plain `ID` to write instead: a project
  without `post_merge_hook`, a task that ends without a merge (an analysis, a plan) or an archived task.
  `task add` also refuses a wait that ends in an archived canceled task without a replacement: it is never met.
- `--after ID@started` only orders two tasks: the new one may start as soon as `ID` has started, without waiting for its
  merge. Use it for "do these in this order", and plain `ID` when the task needs the other one's result: a text that says it needs `ID` on main is refused with `@started`. While `ID` is
  queued, in the backlog or paused before its first run, the status shows `after ID (waits for its start)`. Once `ID`
  has started, fanind drops the wait and logs `task_released`, so `task list` no longer shows it, and it does not come back when
  `ID` is queued again. On an `ID` that has already started the wait is met at once and not stored.
- `--after` takes a task of any project, see [A task that waits for another project](#a-task-that-waits-for-another-project).
- A task's priority is `high`, `normal` (the default; `high` for a task added with `--pr`) or `low`. When a slot is
  free, fanind starts the ready tasks of the project by priority, then tasks that continue an open PR (`--pr`), then
  owner tasks, then by rank, so a taken-over PR merges before new work conflicts with it; a task with `--after` still
  waits until its waits are done. Priority and rank only order the queue; they never bypass `max_parallel`, the PR
  limits or a hold.
- Rank is the owner's queue order within a project: a new task goes last, and `task move <task> --before <t2> |
  --after <t2> | --top | --bottom` (owner token needed) moves a queued or paused task among the queued and paused
  tasks of its project. Ranks are spaced 1024 apart; a move takes the midpoint, and when no gap is left fanind
  renumbers the project in one transaction. A running or finished task, another project's task or a missing token is
  refused. fanind logs `task_moved`. The board and `fanin overview` list the next 5 queued tasks of each project in
  start order with priority, position and, for a task that waits, why ("waits on t1"); the order includes the
  milestone, owner-task and fix-lane keys but not the overlap with an active PR, which the scheduler ranks after the
  owner-task key; `--after` waits are not changed by a move.
  A task in the fix lane moves within the lane: `--before`, `--after`, `--top` and `--bottom` change the order of the
  fix tasks, and a move between a lane task and another task is refused and nothing changes. The lane order decides
  which fix task takes the lane's extra slot. In a regular slot the pick goes by priority, open PR, milestone, owner
  task, overlap with an active PR, then lane order, then the queue order: a higher-priority task outside the lane is
  picked first, and a lane task moved to `--top` still waits behind a lane task with a stronger key there.
  `task batch <project> <task>=top|bottom|before:<t>|after:<t>|high|normal ...` applies several moves and priority
  changes of one project at once, all or none (a chain moves as one block: its head first, then each kid
  `after:<the one before>`; leave out a kid on the other side of the fix lane's edge from the head, it keeps its
  place), and prints an `undo:` line: the `fanin task batch` command that puts the queue back. That
  undo carries `--revision N` and is refused ("the queue changed") once anything else changed the project's queue,
  for example a task started or was added; read the queue again and move from there. An `undo:` line can
  carry `rank-top` or `rank-after:<t>`: they restore the queue order around fix-lane tasks without touching the lane.
  `task priority` changes it on a queued task only; a running or finished task is refused. A plan's tasks take the
  plan task's priority. `task list` and `fanin overview` mark the high and low tasks.
- `task edit <task>` changes the text (`--task` or `--task-file`), `--title`, `--model`, `--priority` or the waits
  (`--after`, repeatable; `--after ""` drops them) of a queued or backlog task as long as its first run has not
  started. The id, project and queue place stay; only the flags given change. The intake checks run again (model,
  waits that exist and close no cycle), and a text under eight words is saved with a warning. A task that started
  is refused: queue a replacement and `task cancel <task> --replacement <new>`. fanind logs `task_edited` with the
  changed fields and keeps the old values; the task page lists them under "Edits" and has an Edit button with a
  preview of the change. The queue token edits only the tasks it queued.
- `task scope <task> --add GLOB...` (repeatable, `--reason` optional, owner token needed) adds globs to a live task's
  `allowed_paths`, up to 20 in all: past 20, fanind folds exact files of one directory into globs (`x.go` + `x_test.go` → `x*.go`, then `dir/*.ext`), never over a guard path, workflow or `scripts/check-*`, and refuses only what still does not fit. An invalid glob or a finished task is refused. A scope question the new list covers closes and its task resumes by itself. fanind logs `scope_widened` and posts
  `fanin/scope` again on the PR head, so a PR that was red for files outside the scope turns green without a new
  question. A worker's scope question (`Widen allowed_paths`) does the same with the paths it names.
- `task expedite` starts a queued or paused task at once through the fix lane (owner token needed, `--reason`
  required). The task stays in the lane for good: it passes `max_active_prs` and `max_parked_prs` and takes the lane's
  slot past `max_parallel`, so the next dispatch pass spawns it. A paused task is queued again. It does not pass a
  stop hold or a merge hold and never takes a running task's slot. It does start while a `ci` hold stands (fanind
  logs it and records `hold_passed` once for the task), and its merge passes the `ci` hold too. With every `fix_lane_slots` slot taken, the
  expedite is accepted and the task waits in lane order (the order of the expedites, kept across a daemon restart);
  it starts as soon as a lane task finishes or parks. A running, gating,
  finished or unknown task is refused. It also re-marks an old task that is really a fix, so no separate edit is needed.
  The event is `task_expedited`; `fanin overview`, the board and the snapshot show the task as `fix lane`.
  A replacement keeps the expedite: when an expedited task is superseded (`task supersede`, `--replaces`,
  `task cancel --replacement`, or a scope answer that replaces the task) and the open replacement gets the fix lane,
  it starts past a `ci` hold like the old task did. `start now` is not carried over.
- `task expedite --now` also starts the task at the next dispatch pass, ahead of every other queued task, even past
  `max_parallel`, a full fix lane, a serial project's open task and a pause; only a stop hold still stops it, and a
  task that waits on `after` still waits for its dependency. It works on a task already in the fix lane too. The
  event `task_expedited` carries `(start now)` and the attr `start_now`; the expedite counts as an owner
  intervention. The mark ends when the task starts; a retry later waits in lane order.
- In the web UI every queued (also blocked or parked) or paused task has **Fix lane…** in its Now box (task page,
  pipeline inspector, the phone's task page) and in its Queue view action bar; a task that already waits in the lane
  has **Start now…**. The inline confirm needs a reason, has **Start now** checked by default and shows a refusal or a
  duplicate match (with **Fix lane anyway**, the `--force`) in place; Cancel sends nothing.
- The other queue commands (`task priority`, `task move`, `task lane`) are in the web UI too: a queued task has
  **Queue…** next to **Fix lane…** (task page, pipeline inspector, Queue view action bar). One inline confirm offers
  Priority (high, normal, low), Move (top, bottom, before or after another ready task; a fix-lane task moves only
  among fix-lane tasks) and Lane (only in a project with
  lanes), says in a sentence what changes, and sends only on **Apply**; a refusal (not queued, owner token missing,
  unknown lane) shows in the bar and Cancel sends nothing.
- One fix task per red cause: fanind compares a task that enters the fix lane (`task expedite`, `task add --fix-for`)
  and the fix tasks it would create itself (suspect fix, ci-hold fix) with the project's open lane tasks. A match is
  the same CI cause (check, kind and failing tests), a shared test name (`TestFoo`) or a shared repository file path
  that the task's text names; a check name alone is no match. The new task then does not take a lane slot: it stays
  queued, `task list` shows `duplicate of <task>`, the event is `fix_duplicate`, and the open task's worker gets
  the new text as a note. fanind makes no second fix task for that cause. `task expedite` and `task add --fix-for`
  print the match; `--force` enters the lane anyway. When the open task merges, its duplicates are cancelled as
  superseded; when it fails or is cancelled, the oldest duplicate enters the lane.
- The backlog holds ideas that are not tasks yet: `task add --backlog` files one (not with `--branch`, `--pr` or
  `--fix-for`). The scheduler never picks a backlog task, it has no waiting reason, and it counts in neither the
  owner counter nor the Now page. The one exception is a project with `backlog_pull: fixes`
  ([Configuration](configuration.md)): there a free slot that no queued task can use takes one parked `fix:` or
  `perf:` task that could start at once, one per free slot. Such a task's `task_state` event reads `pulled from the
  backlog by fanin: a slot was free`, where a promote reads `promoted from the backlog by the owner`; from then on it
  is an ordinary queued task. `fanin why <task>` names the pull too: for a parked fix it reads "is in the backlog
  until the owner promotes it or fanin pulls it for a free slot once it could start and no milestone is open
  (backlog_pull: fixes)", and for a pulled task that is still queued it adds "fanin pulled it from the backlog: a
  slot was free." after the reason. A pulled task whose start was refused or failed, or that is paused or waits
  for you before any run of it worked, holds further pulls of the project until it runs or you cancel it, so a
  broken start never empties the backlog.
  `task promote` (owner token, `--reason` optional) queues it; `task drop` cancels it;
  both refuse a task that is not in the backlog (409). `fanin status` lists it as `backlog N` among the open items,
  `fanin overview` in its own `backlog (n):` section, and the pipeline and phone views fold it into one row per
  project (click to unfold). The snapshot shows state and stage `backlog` and `board[].backlog`.
- `answer` refuses free text on a numbered dialog and lists the options; nothing reaches the worker then.
  `--question` and `--revision` (the `id` and `task_revision` of `GET /api/v1/questions` or `fanin_questions`) bind it: when that question was
  answered in the pane, replaced, or the task moved on, the answer is refused as stale and nothing is sent. When
  the answer cannot be delivered, nothing is recorded and the question stays open. A task with two open questions
  (a permission prompt and the dialog it opened) takes the answer for the newest only; answering the dialog closes
  the permission question too.
- On a `loop: fanin` project a worker's dialog (a permission prompt, a question with numbered options) becomes an
  open question with a note to you; `fanin answer t1 2` presses key 2 in the worker's pane. A dialog with
  several questions asks you one after the other, and fanind submits it once all have their answer. A page no single
  number answers (a multi-select, or one fanind cannot read) shows you its screen text: answer it in the pane; the
  options of that question press nothing, and it is asked again while the worker still waits. An answer typed in the pane, or a result the worker reports,
  closes the open question.
- `task add` takes exactly one of `--task`, `--analyze` and `--plan`, plus `--model`, `--worker`, `--fix-for <task|pr|hold>`, `--after <id>` and `--allow <path>` (both repeatable). An
  unknown model or worker, `--worker opencode` for an analysis, a plan or a Gitea project, `--allow` on a plan, or an unknown `--after` task is a
  usage error (exit 2) and queues nothing.
- `task add --found-by <who>` records who found the defect the task fixes: `ci_main` (red on the base after a merge),
  `gate_other` (red outside the diff of another PR), `review_follow_up`, `acceptance`, `owner` or `production`. It needs
  no `--fix-for`; another value is a usage error naming the six. fanind sets it itself on the fix task of a ci hold
  (`ci_main`), on the fix of a test red outside the diff (`gate_other`) and on a review follow-up
  (`review_follow_up`). The task read shows it, and the stats count those tasks as `escaped_defects` and
  `escapes_per_100_merges`.
- A task should be complete when it is created, so `task add`, `task import`, the web form and the MCP tools refuse
  a task text with findings and name each with its fix: no `--allow`, a short text, no line naming tests or docs, no
  `Recommended model:` line, an `--after` task that is done or canceled, an allowed path whose parent directory does
  not exist. `--accept-warnings` queues it anyway with the warnings stored (not under `intake.strict`). The examples
  above are short and need it. `--check` prints the findings and the lane, writes nothing and exits 2 when the add
  would be refused. Analyses, plans and tasks fanind queues itself (webhooks, cron, follow-ups) are never refused.
  The MCP tools cannot accept warnings: complete the text and send `allowed_paths`, or use the CLI.
- `--branch B` (with `--pr N`) makes the task continue the pushed branch `B` instead of starting a new one: the
  worker works on `origin/B` in its own worktree and its PR must be `N` and head `B`. `--pr` needs `--branch`; a
  branch that another worktree has checked out, one origin lacks (with `--pr`), the base branch, `--worker opencode` and
  `--branch` on an analysis or a plan are refused. When the worktree of a `done` or `canceled` task still has `B`
  checked out, fanind removes that worktree and its local branch first, if it is clean and origin has its commits;
  otherwise the spawn fails and names the worktree to commit, push or remove. A `failed` task keeps its worktree.
  Without `--pr`, a `B` that origin no longer has when the task starts is dropped: the task starts on a new branch from
  the base branch, and its events name the missing one. A network error while asking origin is retried and keeps `B`.
- `--allow` limits the files the task's PR may change: a repo-relative path (`internal/gate/` for a directory),
  or a glob (`*` within a directory, `**` across directories), at most 20. A bracket in a segment is a
  character class (`[id]` matches `i` or `d`), so a SvelteKit or Next folder is written `\[id\]`; `task add` refuses an
  unescaped bracket that matches no tracked file and shows the escaped form (SC-13). fanind posts `fanin/scope` on each PR
  head: failure when the PR changes a file outside, success otherwise. On a failure fanind first tries to widen the
  scope itself: when every outside path is an exact file, none is under `quality.guard_paths` or a workflow
  directory, none is held by another started task unless it is a companion of the task's change
  (`scope_companions` in [configuration](configuration.md)), the task stays at 10 self-widened files or fewer in this
  fix round and at 20 entries, and `scope_auto_widen` is on, it adds the files, logs `scope_widened` by `fanind`, records a decision
  (`fanin decision list`) and gates the PR again. Otherwise you get one scope question naming the files and the rule
  that refused: `Widen allowed_paths` widens and goes on, `Leave as is` sends the worker the red `fanin/scope`. In a
  project with `scope_mode: advise` none of this happens for most files: the list is only a hint, and only
  protected files and loosened shared paths outside it are still refused and asked about
  ([configuration](configuration.md)).
  A started task holds a file when its `allowed_paths` name exactly that file or its branch has changed it; a glob or
  directory over the file alone does not hold it (SC-41), except with `serial_parallel: disjoint` or `optimistic`. If both tasks then
  edit the file, the later PR gets a merge conflict and its worker is told to resolve it. A branch fanind cannot read
  counts as a refusal (SC-44), and so does a task whose PR is on another branch than its worktree's (SC-51, SC-53).
  A task that did anything but report nothing or one `done_pr` (a `blocked` or second report, a run that timed out or was replaced) holds all its globs cover until it ends (SC-54).
  A file in `scope_shared_paths` is never widened into: a tightening of it is in scope without an entry, a loosening
  stays red and comes to you as a scope question (SC-34, SC-35), whatever the
  `scope_mode`.
  A worker's own scope question that recommends `Widen allowed_paths` is answered by fanind too when no path is
  protected (a guard path, a CI or workflow file, a verify script, lint or scope config, a secret-like file;
  directories and globs are fine otherwise); a protected path keeps the question for you and its text names the
  protected paths, and a question recommending `Leave as is` is never answered by fanind (SC-30). Each question fanind refuses to answer logs `auto_refused`
  with the rule that refused in its `rule` attribute, and the question's `question_answered` event repeats it (SC-46). A `blocked` report on a red scope and a `blocked` report whose `widen_paths` name the
  files a push was refused on (before or after the PR exists) take the same rule; a widening nudges the worker to
  push again. When no companion rule covers them and every file asked for belongs to the scope of other open tasks, fanind replaces the task instead
  of asking you: it queues the same prompt after those tasks with both scopes, cancels the original with that
  replacement and reason `scope owned by <tasks>` and closes its question. It does so only for a task without PR or
  pushed branch, not `high` priority, without a `release`, `secrets`, `deletion` or `deploy` label, and never for a
  guard path, workflow file or a file on the worker deny list; every other case stays your question.
- An analysis on a `loop: fanin` project ends by its report: a file result (see [Analysis results](#analysis-results))
  or nothing ends it `done` and closes its pane; blocked notifies you and keeps the pane. An issue is a
  contract violation: the task moves to `needs_owner` and names it; a PR is logged as one and stays gated for
  your go.
- A mockup (a UI design, a click-through prototype or screenshots of one) is never merged before you approve it:
  when a run's result names a self-contained `.html` file, or its task is labelled `design`, the PR waits and
  you get the question `approve mockup <path>?`. `fanin answer <id> 1` approves (the PR then merges by the usual
  rules), `fanin answer <id> 2 --text "<changes>"` sends your text to the same worker, and `3` rejects and
  cancels the task. Tasks queued `--after` it stay blocked until you approve.
- A plan explores the repo read-only and asks you one question: 2-3 approaches with risks and non-goals (or, for
  a concrete plan of yours, only its risks and gaps), then the tasks of the recommended one with their paths and
  checks. `fanin answer <id> 1` (approve) queues them as `<id>-<key>`, `2` (drop) ends the plan, and any other text
  is feedback for a revised plan. A plan the planner cannot produce fails the task and notifies you.
- `task import` reads one `model|task` per line; `#` lines and blank lines are skipped but counted. Each task waits
  for the one before it, or for what its own last segments name: `opus|write the page|after=alpha-batch-3@started`
  (repeatable, same entries as `--after`). Importing a changed file again adds only the new lines. Every line is checked first: one
  refused line queues none, and the error names each. `--check` and `--accept-warnings` work as on `task add`.
- `go` records the go as an `owner_go` event; a task outside its gates is refused.
- Lanes (`serial_parallel: lanes`): `task add --lane <name>` puts the task in that lane of the project; without it
  fanind picks the first lane whose `paths` cover all the task's `allowed_paths` apart from `docs/**`,
  `cmd/**/testdata/**` and `quality/**`, else the default lane (the one without `paths`); a task without
  `allowed_paths` goes to the default lane. A lane the project does not have, or `--lane` on a project without
  lanes, is refused (exit 2) and nothing is queued. `task lane <task> <name>` moves a queued task into another lane
  and logs `task_edited` with `edited: lane <old> -> <new>`; a task that is not queued is refused (exit 1). One task
  per lane holds the project; a task of a busy lane waits with `waits on <task>: lane <name> busy` while the other
  lane's highest-priority ready task starts. `task list`, the snapshot and the queue view show each task's lane.
  A task that waits for your answer without a green gate frees its lane, and so does one whose merge fanind gave up
  (its question names the merge error), also with a green gate: the next task of the lane starts, the waiting
  task keeps its branch and PR, and a task you resume is the next one in the lane. A green PR that waits for your
  `go` frees its lane too, until you give the go; a go fanind carries over its own catch-up merge keeps the lane until
  the PR merges, and a go that ends frees it again. At `max_parked_prs` tasks waiting for you no ordinary task starts.
- `wait` prints `<seq> <type> <project> <task> <run>: <detail>`. `--after <seq>` starts after that event instead
  of waiting only for new ones, so a loop of `wait --after <last seq>` misses nothing.

## Choose the limits

`max_parallel`, `max_active_prs`, the worker model and the task size work together. The figures below were measured
on several projects over one week in December 2026: a starting point, not a law.

1. **CI runners bound the merges.** Once they are the bottleneck, more running tasks do not give more merges. A forge
   limits how many jobs run at once, and all projects of an account share that limit. Multiply the jobs of one full CI
   run by the PRs that gate at once, add this up over the projects, and keep the sum below the limit. A gating task
   shows `CI on <head> waits for runners` while the runners are busy.
2. **Set `max_active_prs` to about twice `max_parallel`.** A gating PR takes no slot, but each further one ages, meets
   more merges into the base and needs more catch-ups and reviews.
3. **Lower limits alone save few tokens**, up to a tenth. The cost is in the review rounds: about a quarter of all
   tokens went into repeated rounds, and the PRs with five or more reviews were 14 % of the merges but 36 % of the cost.
4. **Keep tasks small and the worker model cheap.** Aim at about 1000 changed lines at most. Make the cheaper model
   the default (`model`) and give the stronger one to guards, migrations, concurrency and tasks the cheaper one failed
   (`model_rules.paths`, `fanin task add --model`, or `--upgrade` with `model_rules.upgrade`). Do not use
   `worker_model` for the default: it overrides `model_rules`, and only `--model` and `--upgrade` still win over it.
   Keep the review model strong: `review_model` is `sonnet` unless you set it.
   See [the settings](configuration.md#project-keys).
5. **At a third round for the same reason, question the approach** (simplify or split the task) before another round.
6. **Check against your own numbers.** `--range` and `--project` narrow the `fanin stats` commands below:
   - Queue time: `fanin stats breakdown --metric queued_wait --by project` (mean seconds from creation to first
     start). With `--by kind`, each value is the mean time queued for that reason, requeues included, over the
     finished tasks that waited for it.
   - Rounds per PR: the verdicts of one task in `fanin task events <id>`; across tasks, `fanin stats breakdown
     --metric runs_per_merge --by size` (or `--by model`) counts runs, a proxy for rounds. `fanin overview` shows
     the tokens of review and fix rounds apart.
   - Tokens per merge: `fanin stats report`, and `fanin stats breakdown --metric tokens_per_merge --by model` (or
     `--by size`). The web UI's `#stats` page shows runs and tokens per merged PR too.

## Autonomy policy and limits

```sh
fanin autonomy                          # the global value and each project's (also: fanin autonomy show)
fanin autonomy set --policy ask         # for every project without its own setting
fanin autonomy set --project quill --merges-per-run 5
fanin autonomy clear --project quill    # quill follows the global value again
```

The policy is `autopilot` (the built-in) or `ask`. The limits are `--answers-per-task` (4), `--resumes-per-task` (2),
`--new-tasks-per-run` (10) and `--merges-per-run` (30), each at least 1. A project takes its own value, else the
global one, else the built-in one, key by key. `set` changes only what you name, and an invalid value changes nothing.
The settings live in fanin's database, not in a config file.

The policy decides what fanin does with a routine stuck, review blocker or parked question: under `autopilot` it answers it with its
recommendation after `auto_answer_grace` and records each answer as a [decision](#autonomy-decisions), under `ask` it
leaves every question to you (a worker still records its routine choices). If a stored setting cannot be
read, `fanin autonomy` reports the scope and key, and fanin answers no question of the affected project until you set
the value again. `answers_per_task` and
`resumes_per_task` bound what fanind answers by itself; `new_tasks_per_run` and `merges_per_run` are stored and shown,
**not yet enforced**. Widening a worker's scope (`scope_auto_widen`) does not read
these settings and goes on. No project may be named `global`. The former `auto_answer` config key is
[taken over once](configuration.md#moved-keys).

## A task that waits for another project

```sh
fanin task add --project quill --after fanin-12 --task "use the new route"
```

This queues a task of quill that starts when `fanin-12` of project fanin is merged. There is no project prefix: a task
ID names its project. `--after fanin-12@verified` also waits for fanin's post-merge check,
and `--after fanin-12@started` waits only until fanin has started that task. While it waits, the status
shows, for example, `waits for fanin-12 in fanin: in the queue`.

A task text that names the ID of another project's open task after "needs", "after", "requires", "depends on",
"blocked by" or "predecessor" is refused until you give the wait with `--after ID` (or `ID@merged`, `ID@verified`); `ID@started` is refused too, as it
does not wait for the merge. A title of another project's task
is not matched. An approved plan's tasks still wait only on their own project.

Not yet:

- `fanin task edit` cannot add a wait on another project's task.
- When the task waited for fails, the waiting task of the other project shows `it failed` at once, but its question to
  you appears only after the next start of fanind.

## Milestones

A project with a `milestones` block ([configuration](configuration.md#project-keys)) ships in increments. File a
milestone with a title and a goal, put tasks into it with a size (`S`, `M` or `L`), then propose it. You decide
twice:

1. **Start.** The start question shows the goal, the tasks and the forecast; answer start or hold. Only one
   milestone per project is open at a time.
2. **Acceptance.** Once every task is merged, fanin queues an acceptance run with the project's `acceptance`
   instructions. A failure queues one fix task per failure into the milestone and runs the acceptance again once
   they are merged. A pass asks you to approve the report or request changes; your changes become a fix task.

After the approval fanin queues the release task; its PR waits for your `fanin go` like any release PR. Its merge
closes the milestone. Without `release` the milestone closes at the approval.

While a milestone is open, new tasks of the project without a milestone wait in the backlog (`fanin task promote`
queues one anyway); fix tasks and work on an open PR are queued as usual. A task added to a milestone during its
acceptance reopens it. Closing writes a retrospective (tasks done and dropped, CI runs per PR, fix rounds, blockers)
onto the milestone, shown by `fanin milestone show`, and proposes the next planned milestone. `fanin status`,
`fanin overview` and the web UI show the open milestone with its progress and forecast.

## Task states

`fanin status` and the board show one state per task. The transition table and the
scheduler's rules are in the model and sched specs of the fanin repository.

- `queued`: waiting for a worker slot. The task starts when its dependencies are `done` and its project has
  room and is not paused. The web pipeline view says why a queued task waits, short in its row and in full in the
  detail: a predecessor (a chain member names the task at the root of its chain), an open question, a paused project,
  the open PR limit, a parked ceiling, a hold, the fix lane or all slots busy. A project with ready tasks and no
  worker shows one line "why nothing starts here" in its lane head. Only a task with no reason says it starts on the
  next tick.
- `running`: a worker is on it. A worker that stalls or spends its budget gets nudged or handed over to a fresh
  run, and the task goes back to `queued` for that.
- `gating`: the worker reported a PR and fanin checks it, but does not merge. The gate wants CI green,
  a `fanin/verify` verdict when the PR changes a file matching the project's `verify_run.required_for`, a
  `fanin/review` verdict on the PR head and a mergeable PR, in that order. After a ready review, a new head is
  reviewed on what is new since that head: its own commits. The whole PR is
  read instead when anything it builds on is not recorded or not proven: that part is large or over half of the PR,
  holds a binary file, touches guarded or owner paths, a merge since the last whole review is not clean (a file both
  the base and the PR changed, an edit in the merge itself, or more than one merge base), it comes
  third after a whole review (a fix diff in between counts), the `## Decisions (self)` items or the PR's base branch
  changed since the last whole review, the base branch was rewritten under the same name, a head skipped by
  `review_skip_paths` lies in between, the branch was rewritten or merged another branch, or git's answer is
  unreadable; a head that only merges the base still carries the ready review without a run. fanind runs the verify itself, in the
  background and outside the worker slots; a run that cannot end is tried again, and the third failure on one head
  asks you. Verify runs of one project go one at a time: a PR whose verify finds another PR's run going waits for
  it and counts no failure. Each attempt writes its own directory, so a retry (also your "retry gate") never trips over an earlier
  verdict; should fanind ever find an attempt directory already used, that is fanin's bug: it logs the error, counts
  no attempt, sets no hold and tries again on the next gate tick. A failed verify sends the worker a verify nudge with the findings and the evidence directory, and it counts
  as a fix round. A verify that ends `skill_broken` (the skill failed, not the head) nudges nobody: fanind queues one
  maintenance task for the skill and asks you once. A verify the run's permissions refused a call (see
  [Verify run](configuration.md#verify-run)) is fanin's config error, not the skill's: it is not retried, the task
  goes to `needs_owner` with the refused call and the project gets a stop hold until you lift it. A red verdict sends the worker a
  fix, review, verify or conflict nudge within its budgets and the task returns to `running`. Once the budget is spent
  the task is `paused`; a closed PR or a timeout goes to `needs_owner`. A worker that reports its PR again without a push,
  while a check is still red or the review still not ready on that head, is told once what is open and that a push is
  missing. If it reports the same head a second time, the task goes to `needs_owner` with the open checks or findings and
  the worker's last output: `resume` starts a fresh run, `retry gate` reads the same head once more. An edited PR title or
  body counts as a change and is gated. A project merges on GREEN without
  your go: CI (on Gitea with `quality.mirror`, fanind's own run of the mirror on the PR head), a ready review for
  the head and, for a diff that needs one, a passed verify on that head. Five things still wait for `fanin go <task>`: a release PR (a
  head branch `release-please--branches--*` or `merge.release_branches`, not its title), a PR that loosens a `quality.guard_paths` file (RED,
  cause `owner`), a PR that changes a path the repo's `gate.owner_paths_file` lists, or that list itself (RED,
  cause `owner`; a missing list holds every PR; an exact `scope_shared_paths` file the PR only tightens does not count,
  the list itself always does), a PR that changes a workflow or secret file or loosens a build, lint, verify
  or agent file, in every project (RED, cause `owner`, see [configuration](configuration.md#quality)), and every PR of a
  project with `merge.policy: go`. A Gitea project without `quality.mirror`
  keeps its old rule: docs-only merges, code changes or no CI wait for your go. The gate and sched specs have the
  details. Green PRs of a project merge one at a time, in the order they first turned green. Only the first in line is
  updated with the base branch, and it keeps its turn while CI and the review run on the new head; the others wait with
  their green result ("Waits for merge turn"). The turn passes on when the first PR turns red, conflicts, is closed, is
  stopped by a hold that does not stop a waiting PR, or takes over an hour while another PR waits. A PR that waits for your go is not in line.
  When a waiting PR gets a new head, or the project's config changes, your go for it ends: the gate decides anew, and the PR
  merges only if it needs no go or you give it again.
- `post_merge`: the PR is merged and the project's post-merge hook runs. A failed hook leaves a `merge` hold
  and the task still ends `done`.
- `done`: finished. This is terminal. A PR you merge yourself, outside fanind, also ends `done` with
  `merged outside fanind: #<n>`: the gate notices it, and so does the PR hygiene that fails on the head branch your
  merge deleted. Only that hygiene path runs the post-merge hook; a merged PR never needs `Unpark` or `Keep waiting`.
- `paused`: a budget (fix rounds, review nudges, a second conflict) is spent, the worker reported `env_broken`, or
  it reported the same test red outside its diff twice and no open fix task covers it (with one the task is queued behind
  the fix task and starts again after its merge, without a question to you; the fix task and the tasks it waits after
  move to the fix lane). A pause on a review verdict first stops the worker and saves
  its work. If that save leaves a newer PR head than the reviewed one, fanind gates the new head and asks you nothing;
  a not-ready review of that head pauses the task again, now with the question. Read the reason in `fanin status`, fix the cause, then
  `fanin task resume <task>`. A task paused on a test red outside its diff resumes on its own once the fix task
  of that test merges. A PR red only on the checks a ci hold names is paused on that hold
  (`parked on ci hold …`) without a fix round and without a question to you; when the hold lifts its worker gates the PR again, or, if the worker
  is gone, the task is queued again.
- `needs_owner`: the task waits for an answer from you. This is also where `blocked <agent>: <text>` lands, when a
  worker reports `blocked` with `needs_decision` or `needs_secret`, a PR is closed, or a gate times out. Answer it
  and the task goes on or ends. When a worker reports its PR, fanind first pushes the commits the worker left unpushed
  (never forced; uncommitted files stay as they are) and then gates the pushed head. If git cannot read or push them, no
  gate starts and the question reads `unpushed commits of #<n>: <git error>`: fix the cause (for a rejected push,
  usually a branch that diverged on the forge) and answer `retry gate`, which pushes again. A test red outside the worker's diff asks nothing: the PR is opened, the test is
  recorded, and its second naming queues a high-priority task `fix(test): red outside the diff: <test>`.
  One case is not recorded (`reserve_numbers`): the task's branch lacks the number right below its reserved one, so
  the numbered-series check is red there anyway. The worker is told to merge the base; if the number is still missing
  at its next such report, the task is paused with `reserve gap: ...`.
  A run whose fix rounds keep its PR red is first triaged by a short read-only picker-model run: a wrong or vague
  task text (`triage brief: …`) or a broken environment (`triage environment: …`) lands here with the diagnosis,
  the failing step and the fix it recommends; fix the cause, then answer `resume`. A CI red that looks flaky is never
  rerun: it stays red until a new head, and fanind queues a fix lane task for the suspect test with the run, the red
  reads and the shuffle seeds (`triage flaky`). The run is rolled over as before only when the model could not do
  the task (`triage capability`) or the triage gave no answer. The task's `triage` field in the API names the latest class.
- `failed`: the run ended in an error, such as a nudge that could not be delivered. The reason is on the task;
  fix the cause, then `fanin task resume <task>`.
- `canceled`: you ended the task with `fanin task cancel`. This is terminal.

## PRs of ended tasks

fanind closes the open PR of a task that ends without a merge, so no stale PR stays behind. It does so:

- right after a cancel (`fanin task cancel`, with or without a replacement), for the task's project;
- at start and every 10 minutes for every `loop: fanin` project, which also closes the PRs of tasks that ended
  before, or that fanind superseded itself.

A PR counts as the PR of a task when its number is the task's PR, or its head branch is the task's branch or the
branch of one of its runs. It is closed when every task that owns it is `canceled`, superseded (`failed` or
`canceled` with a replacement) or `done` (a done task whose PR is still open was not merged). A `failed` task without
replacement keeps its PR, because it can still be retried. A PR stays open while any live task owns it: a
replacement that adopts the same PR number or branch keeps it.

The comment reads `Closed by fanin: task <id> ended as <state> without a merge
(<reason>). Replaced by task <id>. The branch <branch> is kept.`; the reason and the replacement are left out when there are none. The branch is never deleted. A close the
forge refuses is logged (`prclose: sweep failed`) and tried again at the next sweep.

## Claude usage limit

When the Claude subscription's usage limit is reached, the workers stop with the limit notice (`5-hour limit reached
∙ resets 3pm`). fanind reads the reset from it (without one it probes again after 15 minutes, never waiting longer
than 5 hours at a time) and waits it out: the stopped runs stay `running` and keep their budgets, no new run,
review, verify or arbiter starts in any project, and no nudge is sent. `fanin status` and `fanin overview` show
`claude quota exhausted until HH:MM UTC`, the task log shows `model_quota_limited`, and you get one notification per
backoff, not a question. At the reset each stopped worker is told to carry on and the loop fills its slots again.
A task left in `needs_owner` as `no status` by a fanind without this handling goes back to `running` on the next
start when its worker's screen shows the limit notice.

With a `usage` block on the worker kind ([configuration](configuration.md#quota-aware-dispatch)), fanind also acts
before the limit: a task whose estimated need the 5-hour or weekly window no longer covers stays queued with the
planned wait `waits for model quota` and a `model_quota_planned` event naming the window and the reset, or starts on
the first fitting `quota_fallback` candidate (`model_quota_fallback`). An unreadable usage source holds new runs for
`recheck` and is read again. Past `warn_pct` of a window you get one `model_quota_warning` note per window.

### Measured token budget

Once the ledger holds five finished runs of a project, task shape and model, fanind takes their median billable
tokens as the expected size of the next run. A run that reaches 3x and later 6x of it logs one `token_over_budget`
event per level, counts `fanin_token_over_budget_total{level="3x"|"6x"}` and shows the level in `fanin status`
(`token budget 6x (<task>)`) and as `budget.over_budget` in the snapshot. With fewer than five runs nothing happens.
It is a warning only; `budgets.max_tokens_per_run` stays the hard stop.

## Holds and pauses

A hold stops a task or project until the owner lifts it; `fanin status` lists the active holds under `open:` with
their ids, and the Needs you list of the web UI shows them with a Lift button. Fix the cause the hold names, then
`fanin hold lift <id>`. A refused lift names the reason. Re-pointing a ci hold with `fanin hold fix`, or lifting it, re-gates the held merges at once.

A run that reports the same PR head with the same red check as an earlier run gets no successor. If the base branch
fails that check too, fanind opens a ci hold on the one fix task (an existing `fix red CI on <base>: <checks>` task is
reused) and pauses the task until the fix merges. If only the PR fails it, the worker is told once that a push is
missing; if it reports the same head again, the owner is asked. If the PR title or body was edited since that red, the
head is gated again: the worker gets one more fix round, then the owner is asked. The question names the red step and
its first error line. A red in the PR's own code (failing tests or lint findings in files inside the task's paths)
recommends `resume`, and the resumed run gets the failing lines; any other repeated red (infra, a timeout, an
unreadable log) recommends `retry gate`. A repeated red never recommends `cancel`. Queueing a second fix task for the
same base and checks is refused with the first task's id.
While the hold stands, any PR whose only red checks are the ones the hold names is parked on it at once: no fix
round, no nudge, no automatic answer. When the hold lifts (fix merged or main green), each such PR is caught up with
main and gated again.

A ci hold on a red main that no code fix can clear (a check that reads only the head commit, such as a commit
trailer) heals itself: the fix task lands a commit of its own, such as a dated docs note, and its green PR merges under
the hold. If it reports `nothing` instead, the next PR that is green on every gate merges under the hold, and the hold
lifts when main reads green. If main stays red after that merge, the hold stays and holds the next merge.

A green PR that needs your go (a guard loosening, a release, `merge.policy: go`) waits in `gating` as ready for go and
raises one question naming the PR and the finding; `fanin go <task>`, or the answer `Go`, merges it. The question is
for the PR head it was asked about: a `Go` after the head moved is refused, and fanind gates the new head and asks
again once it is green.

When your second look finds a flaw (a guard loosened on purpose that should not be, a missing failure test), answer
`Send it back` with a text: `fanin answer <task> 3 --text "add the failure test"`, the same option and text through
the API (`answer` and `text`) or the owner MCP's `fanin_answer`, or in the web UI pick `Send it back`, type the text
into the field that opens and send it. An empty text is refused and nothing changes, and so is a send back after you
gave the go for that head (fanin may already merge it), while fanind's merge call of that head runs (a failed call
lets you send it back again), or on a task that is no PR task. fanind closes the question, ends
any go given or asked for that head (a pending `fanin go` confirmation is then refused on approval) and sends the
worker back with your text as a finding; a worker whose session is gone or cold is handed over to a fresh run with it.
That head never merges, nor does any head you sent back earlier: `fanin go` on it is refused, and a merge of it that
waits in line is dropped. The worker's new head goes through the gate in the normal way,
with a fresh review, and you are asked again once it is green. If the head turns red or moves while the worker waits for a
slot, the worker still gets your text (with the red) before anything is asked or merged. If the worker reports the same head again without a push, the
task goes to you as `needs_owner`.

fanind merges the base into a PR that is behind it before it asks, so the question is about an up-to-date head. When
the base moves after your go, fanind merges it in, waits for CI and the review and then merges on the same go: it asks
only once. This holds only for fanind's own merges that change nothing else. A commit by a worker, a hand edit in the
merge, a conflict, a force-push, an answer fanind cannot read or a restart of fanind during the catch-up ends the go, and
you are asked again. So does a reason for asking that your go did not name, for example when a path of the PR was added
to the owner-path list on the base meanwhile. On Gitea, and for a PR from a fork, the forge does not name the merge it made, so there you are
always asked again. To check its merges fanind keeps a bare copy of each such project under `purity/` in its state
directory; it is safe to delete while fanind is stopped. If you point a project's `origin` at another repo, restart
fanind: until then no go of that project is kept across a catch-up. The task's events say which it was:
`go carried from <old head> to <new head>: pure merge of main` or `go for <old head> ended: <reason>`.

If the base moves so that a waiting PR conflicts with it, fanind closes the question by itself and sends the worker to
merge the base; you are asked again for the new head once it is green. A `Go` that crosses with this merges nothing and
its task's events say `go for <head> ended: the PR conflicts with its base`. A PR that is only behind its base keeps its
question.

A gating task that is green but neither merges nor waits for you raises the same question
after `loop_stall_after`, but only after fanind read the PR again and found that same head still green; a newer head
with pending checks is gated instead.

A `ci` hold comes from a failed check on the base branch's head and names its fix task. It needs no lift by hand
once the base is green again: fanind reads the base head before each merge and every 5 minutes, lifts the hold when
its checks are green and cancels a fix task that has not started. A cancelled or superseded run never opens one.
When you cancel the fix task while the base is still red, fanind asks whether to keep the hold or lift it.
A hold takes an open PR as its fix instead of queuing a task only when the PR changes the workflow file of every failing
check, or a file the check is named after. When such a task ends without a merge or its PR turns red, the hold
gets its own `fix red CI on <base>` task within 5 minutes and asks you nothing. A task you named with
`fanin hold fix` or `fanin hold add ci --fix` stays the fix.
A base that goes red on its own, with no merge, gets the same hold: every 5 minutes fanind reads the base head of
each project that has no ci hold and opens one on a red head, with the same fix task a merge would get. It opens
none for a head whose hold you lifted, for a red only on `merge.head_only_checks`, or for a green or still-running
head. If the base cannot be read, you get one note per project until a read works again, and no hold.
While a ci hold stands, only its fix task and expedited fix-lane tasks (`fanin task expedite`) start; the expedited
ones still need a free `fix_lane_slots` slot. A fix lane task that was not expedited (e.g. `task add --fix-for`) does
not start before the lift. The fix task and every fix lane task merge through the ci hold; a `merge` or `stop` hold
still holds them.

A `release` hold freezes a project for its release PR (MG-31). On a busy project every merge to main regenerates the
release-please PR, so its CI never finishes on a stable head. `fanin hold add release --project <p> --pr <n>
[--reason TEXT]` holds every merge of the project except PR `#<n>` itself; workers keep running and finished PRs wait
in `gating`. `fanin status` and `fanin overview` show it as `release hold … (waits for #<n>)`. Give the go on the
release PR as usual; once it is merged, or closed unmerged, the hold lifts itself (fanind reads the PR every 2
minutes and lifts at once when it merged the PR itself) and the held merges start again with a re-gate.
`fanin hold lift <id>` ends it early. With `merge.release_freeze: auto` your go on a release PR opens the hold by
itself. A PR that cannot be read keeps the hold.

While a `ci` or `release` hold stands on a GitHub project, fanind also stops the auto-merge of dependency bots (MG-38):
it switches auto-merge off on every open PR a GitHub App opened (Dependabot, Renovate) into the base branch, and sets
it again as it was once the last such hold lifts. The release PR or fix PR the hold waits for is spared, and so are PRs of people. New bot
PRs are picked up within 2 minutes and can merge until then. A bot that merges by its own API call instead of GitHub's
auto-merge (Renovate without `platformAutomerge`) is not stopped. If GitHub refuses a switch, fanind keeps trying and sends you one note. A bot PR
whose auto-merge you want off for good needs that set again after the lift. A bot that runs under a normal user
account is not recognised, and on Gitea nothing is switched.

A `stop` hold `broken gate #<n>: …` comes from a gate that cannot reach a verdict: fanin's review of the PR failed
on every attempt, or a required status check nobody posts (for example a branch protection that requires a context
no CI produces). fanind starts no new worker of that project and merges nothing there until you lift it, and asks
you once about the task. Post the review or fix the required checks, then `fanin hold lift <id>`, and answer the
task's question (for example `retry gate`).
If a later gate of the same PR comes back green (for example after `retry gate`), fanind lifts this hold itself
and the merge goes on; the `hold_lifted` event says why. A `stop` hold you set, or one for another cause or PR,
is never lifted that way.

A forge that is unreachable during a review, a verify or the branch catch-up before them costs no attempt and sets no
hold: fanind tries again with a growing wait. Only after `gate.network_outage` does it ask you once, with a question
starting `forge unreachable since`. Answer `retry gate` once the forge is back.

A `merge` hold `forge CI outage #<n>: …` comes from GitHub failing to start the PR's workflow runs (they ended in
`startup_failure`). Workers keep starting; only merges wait. fanind polls the forge's status page
(`gate.github.status_url`, every `gate.github.status_interval`) and, once it reports the component operational,
reruns the failed runs once and lifts the hold by itself. If the runs fail to start again after that rerun, the gate
counts as broken and you get the `stop` hold above. The `forge_outage` events of the task trace each step.

A CI run that shows as cancelled on a PR whose review was not ready was most likely stopped by fanind: the worker is
changing the code, so the runners go to other PRs. The task's `ci_cancelled` event names the head and the runs, and
`ci_cancel_accepted` those whose cancel GitHub confirmed; only these are run again. If the same head is found ready
after all, fanind reruns them (`ci_rerun`) and waits for them before it merges. A job that timed out or was cancelled by
hand before that stays a red check, and fanind does not rerun it. A run that ended cancelled without a confirmed cancel
is red too (`CI run 7 ended cancelled`), also when its checks look green: it needs a new commit. Set
`gate.github.cancel_rejected_ci: false` to let them run on.

When a task pauses at `max_runs_per_task`, fanind saves and pushes the stopped run's work the same way, then asks.
If the branch has commits past the base, the question recommends `open pr`: one more short run that only merges
the base, runs the CI mirror, pushes and opens the PR, listing what is unfinished. Runs past the limit that you
granted by resuming show as `1 of 1 runs used, 1 extra granted by the owner`.

`fanin pause <project>` keeps the project from starting its next worker, once; workers already running finish.
`fanin resume <project>` clears it. Once the pause has stopped the project it stays stopped until you resume it,
also across a `fanind` restart.

A pause never holds an expedited fix-lane task: the fix lane still starts its tasks, one at a time, and nothing
else. The pause survives them: a fix task's merge, failure or park does not lift it, only `fanin resume` or the
expiry does. While the lane has an open task, `fanin status` shows `project paused (fix lane open)`.

`fanin pause <project> --for 2h` (any Go duration: `90m`, `36h`) pauses with an expiry: the scheduler resumes the
project at that time and records `project_resumed` with the detail `auto`. A manual `fanin resume` clears the
expiry, and a `fanind` restart keeps it; an expiry that passed while `fanind` was down resumes the project on start.
A pause without `--for` has no end. `fanin status` shows `project paused (since T, resume_at T)` in the `open:`
list, and the web view shows how long the pause has lasted and when it resumes.

## Verify init

`fanin verify init <project> [--app NAME]` sets up the verify skill of a project that has a `verify_run` block
([configuration](configuration.md)). It queues one normal PR task for a worker. The worker runs the
`create-verify-skill` that fanind provisions into its worktree, writes `.claude/skills/verify-<app>/`, proves
it with one real end-to-end run and attaches the evidence summary to the PR body. The task's `allowed_paths` are
`.claude/skills/verify-*/**`, and its prompt forbids touching app code, so a PR that strays fails `fanin/scope`
(with `scope_mode: advise` the review judges it instead).
`--app` defaults to the `verify_run.skill` name without `verify-`; when given, `verify-<app>` must equal
`verify_run.skill`.

It refuses, queueing nothing, and names the fix when:

- the project has no `verify_run` block: add one with `skill: verify-<app>`;
- `--app` does not match `verify_run.skill`: set `verify_run.skill: verify-<app>` or drop `--app`;
- the skill dir is already on `origin/<base>`: edit it in a normal PR or delete it there, then run init again;
- the project is paused: `fanin resume <project>`;
- git cannot read `origin/<base>`: fix the checkout (`git fetch origin`) and retry.

Review and merge the PR like any other; the skill dir is exempt from the verify run itself (bootstrap).

## Verify maintenance

A verify skill needs upkeep as the app changes. fanind queues it itself for every project with a `verify_run`
block: once a week (default Monday 03:00 local time) and after a merge whose PR changes a file that a feature of
the skill's map covers, unless the same PR also changed the map. Each time it queues one task labelled
`verify-maintain` that may only change `.claude/skills/<skill>/**`, and none while such a task is still open (queued,
running or with an open PR). Set the times with `verify_run.maintain` ([configuration](configuration.md#verify-run)).

fanind provisions `maintain-verify-skill` into the worktree. The worker drives every feature live and ships at most
one PR of proven corrections; with nothing to correct it ships none. A behavior that is broken in the product becomes
a fix task, not a note. Like a verify run, the worker finds `EVIDENCE_DIR` set to a fresh directory of its own run,
and fanind first runs `verify_run.maintain.setup` (such as `npm ci`) in the worktree. When the directory cannot be
created or the setup fails, no worker starts and the task pauses `env_broken` with the cause: fix the command or the
dependencies, then resume it. In a project with worker hosts the maintain task runs on the control host, where the
verify run runs.

When the skill dir is not on the base branch yet, the weekly run queues nothing and records a
`verify_maintain_skipped` event, which `fanin wait --owner` shows: run `fanin verify init <project>`, or set
`verify_run.maintain.schedule: off`. To queue an extra run by hand:

```
fanin task add --project alpha --label verify-maintain --allow '.claude/skills/verify-alpha/**' \
  --task "Run maintain-verify-skill on verify-alpha"
```

## Opencode PRs

An opencode worker commits in the sandbox and reports `committed oc/<slug>`. fanind fetches the branch from the
checkout's `aiagent` remote (add it with `git remote add aiagent <sandbox clone>`), pushes it fast-forward only
and opens or reuses its PR. With `review_kind: claude` (the default) the PR then gets the same Claude review as any
other PR once CI is green, with `review_model`; with `review_kind: opencode` opencode reviews it in the sandbox right
after the push. `oc_merge` decides whether a green PR merges. A missing remote, a refused push or a failed sandbox
review makes the task needs-owner with an `ERROR` naming the cause.

## Permission questions

A Claude worker's routine prompts (a tool, a command pattern, a path) are answered by the project's
`permissions.allow` list, which fanind writes into the run's settings. fanind also approves a covered prompt itself
and records a `permission_approved` event with the exact call. A prompt for claude's question tool `AskUserQuestion` gets no verdict and no permission question: its dialog reaches you as the worker's own question. fanind also approves, for every worker, making a temp directory and unzipping a `.zip` into its scratchpad, and one
literal `rm [-f] <path>...`, `rm -r[f] <path>...` or `mv [-n|-f] <path> <path>` whose paths all lie inside the
task's worktree or the run's temp directory, after resolving symlinks on the worker's host; as soon as a symlink to
a directory (or one that does not resolve) is the path, a directory on the way to it, or inside a moved or removed
directory, you are asked instead. `rm -r` of a
directory and `mv` of a directory are approved only after fanind has listed every file below it on the worker's
host and none of them is refused; a listing that fails, is cut short, holds more than 10000 entries or holds a
name with a non-ASCII character (macOS may treat it as another name) is not approved. An `mv` asks you as soon as its destination is an existing directory, its source is a symlink of
any kind (also one to a file), or its source is a directory that holds a symlink of any kind; a plain file, or a
directory without symlinks, moved to a new path is approved. `.git`, the roots themselves, guarded and owner paths,
secret-like files (`.env*`, `*.key`, `*.pem` and the like) and anything in a `.claude/` directory at any depth, release files and lockfiles (`CHANGELOG*`, the release-please manifest, `package-lock.json` and the other lockfiles
the worker settings keep from edits) and any file below a directory of such a name (`CHANGELOG.d/x.md`), each in
any letter case (a guarded glob's character class such as `[A-Z]` counts as any character), a directory that
holds one of them or a nested `.git`, quotes, globs, variables and any other
option are never approved this way. Each prompt no entry covers records a `permission_asked` event, so the dialogs per task are countable. A prompt that no entry covers is never approved
automatically: it becomes an owner question of kind `permission` that shows the exact command or path, and the worker
waits. Answer `Allow` to approve it once; any other answer denies it and tells the worker. Allow nothing you have not read.
Without your answer within 2 minutes of the question, fanin closes it as `denied by rule` and denies the prompt,
telling the worker which form to use instead (a single `rm` or `mv`, the Write or Edit tool, or go on without it and
note it in the PR); the task then runs on, the time never approves, and the deadline holds across a fanind restart.
The owner paths are read from the base branch; while that list cannot be read, no `rm` or `mv` is approved this way.
The question also closes by itself when the run ends; after a timeout it is [asked again](#a-timeout-while-a-task-waits-for-you).
Commands with `;`, `&`, `|`, redirects, substitution or a newline
and paths with `..` never match a pattern, so they are always asked. To stop asking about a routine command, add
an entry to the project's `permissions.allow`; see [configuration](configuration.md#projectsnameyaml).

A worker of a kind in permission mode `dontAsk` (every endpoint kind, see
[configuration](configuration.md#endpoint-kinds)) is never asked about. Claude Code calls no permission hook in that
mode, so fanin checks each such worker's tool calls before they run instead: a single Bash command that no
`permissions.allow` entry matches, and an `Edit`, `Write`, `NotebookEdit`, `WebFetch`, `WebSearch` or MCP call for
whose tool no entry exists at all (an `Edit` entry also counts for `Write` and `NotebookEdit`), is denied at once, with
the same hint which form to use, and no question reaches you; a single `rm` or `mv` inside the worktree or scratch
directory is approved as above. Everything else is left to Claude, which applies your entries itself: read-only tools
such as `Read` and `Grep`, read-only commands such as `cat`, `grep`, `find`, `du`, `cd` or `git log`, commands joined
with `&&` or `|`, and calls an entry for their tool may cover. The deny list is the same. Each such denial records a
`permission_denied` event with the exact call, so the denials per run are countable; many of them mean the project's
`permissions.allow` misses a routine command. A call Claude denies on its own (for example a `Read` outside the
working directory, or any call while fanind is unreachable) is denied too, but not counted. fanin keeps the mode a run
started in, so a config change never changes how a running worker is decided; a handed-over run whose kind no longer
runs `auto` fails instead of starting, and a retry starts it in the new mode.

## Stuck and spent workers

A worker that stalls gets one nudge; at the next stall fanin ends the run and starts a fresh one. A worker idle
while its own background shell, task or monitor runs is not stalled as long as the pane output keeps changing; output silent for `stall_after` is a stall, so a project with long silent commands raises `stall_after` in its project file. The fresh
run's prompt carries a handover: state, open items, branch, last errors and the pane tail. A spent budget
(`budgets` in the config) does the same, and so does a run still working `worker_max_wall` after its start. A worker that stops without a result is waited for while a background
shell runs, then nudged to continue, then to push. After that its task is needs-owner, with the unpushed commits
and the last words in the detail; its pane stays open. Once a task has used `budgets.max_runs_per_task` runs, a
spent budget pauses it and a second stall sets it needs-owner. A pause ends the run and closes its pane, so the slot
goes to the next task; `fanin task resume` continues it. A run that has already reported its result is not
checked against the budget: a reported PR is gated.

A task that ends done or canceled (merge, mark done, cancel, release) ends every open run of it and closes each
worker's pane; the log says `sched: worker closed` with the run id. At start and at every reconciliation pass
(once a minute) fanind also closes any worker still open whose run has ended or whose task is done or canceled. It
finds them by run directory: `runs/<run-id>/mcp.json` next to the store, without a `worker.closed` file. A close
that fails is logged (`close it by hand`, with the run id) and tried again a minute later; the task's state does not
wait for it. A worker of such a task that still reports is refused, naming its ended run.

A run whose worker was never started (every spawn try failed, or fanind stopped inside the spawn) is not left
running: when fanind restarts it ends as failed with `never started`, and its task is queued and spawned again. A
cancel stops a spawn that is still retrying.

When the store lacks a row one task needs at the start, only that task stops: it is paused with `not resumed after the
restart: <error>` (a merged one waits in `needs_owner`) and you get a question to resume or cancel it. All other tasks
start. A store that cannot be read stops the scheduler instead.

A run without a sign of work for `worker_timeout` is handed over to a fresh run while the task has runs left; a
run that had reported a PR before a nudge sent it back to work gets that PR gated instead. Only the last run's
timeout fails the task. A task that waits for you is the exception: see
[below](#a-timeout-while-a-task-waits-for-you).

No task stops silently. A paused or failed task, and a queued task that waits on a failed or canceled one, frees
its slot and gets one owner question (shown in `fanin overview`, the web UI and the push note) with the options resume, release
dependents (or release) and cancel. A task that fanin sets needs-owner keeps its pane and gets the question in the
same step, with the options resume, mark done and cancel; when its run had reported a PR, retry gate comes first
and gates that PR again. Mark done ends the task done and closes the pane, and the tasks that wait on it start.
Answering it with `fanin answer <task> <n>` runs that command. On start fanind asks for every such task that has
no open question. A question whose task is no longer stuck (it ended done, or the task it waited on was resumed)
closes on its own. `fanin overview` lists them under waiting for owner with the reason.

A resume or retry-gate question that nobody answers within `auto_answer_grace` (5 minutes) is answered by fanind
with that recommendation and logged as `auto-answered <task>: <option>` (policy `autopilot`, the default), if the
recommendation fits the kind of stop:

- a failed forge read (`resume` or `retry gate`);
- an unreadable gate (`retry gate` only);
- a spent run budget, a lost or stalled worker, a blocked run that needs a decision or has a broken environment, a
  red run of the task's own tests, and a failed task whose worker was lost or whose read failed (`resume` only). So a
  `needs_owner` task with a PR, which usually recommends `retry gate`, stays with you for these.

A paused, blocked or failed task that nothing waits on and that has no PR usually recommends `cancel`, a failed task
whose worker was lost included: it stays with you. A run resumed after a `needs_decision` report is told to take its
own recommendation and record it. Cancel, release, mark done, a failed task of any other cause, a task labelled
`release`, `high-impact`, `secrets`, `deletion` or `deploy`, every other kind of question but the two below and a stop
past a limit stay with you; a question left to you for one of these reasons is logged once as `auto_refused` after the grace
period. A task waiting on a hold or a fix is skipped: the lift moves it on.

Under the same policy and grace period fanind also answers:

- a review's blocker question with `Fix it in this PR`, never `Accept as it is`: the task is queued again and a fresh
  run fixes the blockers. fanind answers each blocker once: it never answers a later question that names it again,
  whether the review, a stall or the round cap raised it. It answers only while the task's last stop is a blocker's:
  a question left open from before a later stop (spent budget, any other cause) stays yours.
- a parked question with its recommendation (`Keep waiting`, or queue the parked fix task), once per task.

A scope question that names a `scope_shared_paths` file is always yours.

The limits on what fanind answers by itself for one task:

- `answers_per_task` (4) answers and automatic resumes in all, and `resumes_per_task` (2) of them that start a new
  run ([settings](#autonomy-policy-and-limits)). Blocker and unpark answers count among the answers but not against
  `resumes_per_task`, though they start a new run.
- Per kind of stop: twice for a transient failure or a red gate, once per blocker for a review blocker (so up to
  `answers_per_task` blocker answers on one task), once for each other kind.
- A resume that led to the same stop is not tried again.

<a id="autonomy-decisions"></a>Each such answer is also a decision by `fanind` (`fanin decision list`, the task's
**Decisions** section): the question, the option taken and why, such as `routine: transient, 1 of 2`. The task's merge
confirms it, and a task that ends without a merge voids it. `fanin decision overturn` works as for a worker's decision.
An automatic resume of a lost worker (`auto_resumed`) answers no question and records no decision.

At a limit the question stays open, its text names the limit (for example `fanin resumed this task 2 times; the next
one is yours`) and you get one high-priority note.

fanind's own background work (a gate read, review, pre-go check, pick, plan run or merge) holds a lease in the
store: its own time limit plus 10 minutes. Work that runs past it is ended by the next reconciliation pass, which
writes a `reconciled` event `activity lease expired: <kind>`. A gate read is read again, a review counts as a
failed review, a pick spawns without a hint, a plan run fails the task, and a stuck pre-go check or merge sets the
task needs-owner with `ran past its lease` in the detail; nothing merges then. A restart of fanind drops the
leases of the process before it, except what a review or post-merge hook left behind:

- A review that finished before the stop left its verdict in `<run dir>/review-<head>.json`; the restart applies
  it once and reviews nothing again. A review the stop cut off left no verdict: its worktree is removed and it runs
  again on the same head. A result file that cannot be read is no verdict: the task gets a `review_failed` event
  `review result file unreadable, the review runs again` and the review runs again.
- A post-merge hook that ended before the stop left `<run dir>/hook-<pr>.json`; the restart records its end once
  (hold lifted on exit 0, `hook failed: <last line>` hold and a note otherwise). A hook the stop cut off left
  none: its hold stays and the task ends with `the deploy state is unknown`; check the deploy and lift the hold.

A PR task whose worker reports `pushed` instead of `done_pr` gets one nudge to open the PR and report it; only a
second `pushed` goes to you.

A PR task whose worker reports `nothing` ends idle. When the reason names none of the words of the task's title
(or picked item), the task also gets a `nothing_off_topic` event: check that the worker looked at the right task.
A follow-up task a review queued works on its own prompt, never on an item picked from the todo file.

Agent names longer than herdr's 32 characters are shortened to a prefix plus a hash of the task ID. A spawn that
herdr refuses as invalid is not retried, and the tab of a failed spawn is closed.

### A timeout while a task waits for you

The time a run waits for your answer to its own question (`fanin_ask`, a scope or permission question, a dialog)
does not count against its `worker_max_wall`, unless the worker went on working meanwhile. Once you answer, the run
has the rest of its wall time left, as before it asked.

When the run of a needs-owner task reaches `worker_timeout` or `worker_max_wall`, only the run ends. The task stays
needs-owner, whatever runs it has left: nothing is handed over, paused or failed, and no fresh run starts before you
answer. Your question stays open:

- A question about the task itself (stuck, review blocker) stays as it is.
- A question the ended worker asked (`fanin_ask`, a scope or permission question, a dialog) can no longer reach that
  worker. It closes with `worker ended: ...` and is asked again as a new question, and you get a note for it. The
  new question repeats the old text and options, but takes only `cancel` and `redirect` (recommended).

`redirect` starts a fresh run with your text: `fanin answer t1 --text "use the second option"`. The old option
numbers no longer count, so `fanin answer t1 1` is refused and nothing happens. A text without `--text`, as in
`fanin answer t1 "use the second option"`, is refused the same way. To pick `cancel` by its number, name the new
question: `fanin answer t1 --question ID 1`. For a scope question, redirect alone does not widen `allowed_paths`:
first run the `fanin task scope t1 --add ...` command the new question shows, then redirect.

### State budgets

Each project's `budgets.state` bounds how long an open task may sit in one phase of its state without progress (see
[configuration](configuration.md)): a reported run that does not reach the gate (2 minutes), a gate read without an
answer (2 minutes), a PR whose review does not start (10 minutes), started CI checks without progress (2 hours), CI
runs that all wait for a runner (8 hours), a queued task behind a stuck `after` task, a stuck open PR or the parked
ceiling (24 hours; a wait whose blocker moves never counts, a wait that nothing blocks any more counts from when a
task last ended, merged or parked, or a started one was queued again or put back to backlog, and the note names the stuck task). Past the budget fanind writes one
`budget_exceeded` event, counts `fanin_state_budget_exceeded_total{phase}` and sends you one note: the
task, the phase, how long it has lasted, the budget, what it waits for and what to check or run. It asks no question,
there is nothing to answer, and it never recommends a resume, since nothing about the task changed. A task that waits
on you and is not retryable gets the same note after 24 hours. You get another one only after the task made progress and
stalls anew; a restart keeps every deadline. A `budget` question an older version left open is closed at start. A
check that starts, finishes or restarts on a new head (a merge to main updated the branch) is progress. While every
pending check run of the head is queued and none runs, the runners are busy, not the run stuck: the gate shows `CI on
<head> waits for runners since HH:MM UTC` and only the `ci_backlog` budget counts; its note recommends waiting,
never a re-run, which would only add to the queue. A PR waiting for your go has no budget: its age shows in the web UI
and in `fanin_task_state_age_seconds`.

A budget does not count while the task only waits for fanind: a drain that refuses its next step, a verify of its
reported run, or a fix round of a red PR waiting for a worker slot. You get no budget note and no `stalled` question then, and `fanin why` names the wait. After a drain the short budgets
(reported run, gate read, review start, red CI) start anew; the 24-hour queued wait is not restarted. A verify or slot
wait restarts a budget only if it was due during the wait. The wait is bounded: a drain holds
nothing past `drain_timeout` (a deploy drain past its `--for` time), a verify nothing past `push_verify_timeout`.

A reported run whose agent is still seen at work (it is working, was answered in the pane, or has background work) is
not noted either: fanind looks again after another budget. The note comes once the agent has stopped or its status
cannot be read.

## What makes a review not ready

fanin's review answers "not ready" only for a real defect, in every project:

1. wrong behaviour, or a requirement of the task that is not met;
2. a security problem or a possible loss of data;
3. a guard, check, CI rule or test that is weakened without your approval;
4. changed behaviour without a test that fails without the change;
5. user documentation that is wrong after the change.

fanind itself also asks that each decision a PR names links its spec change (see
[Worker MCP server](#worker-mcp-server)), and a question only you can answer still stops the PR. Everything else is
minor, such as style, naming, developer docs or commit order. The review comment names it; the worker fixes it only when
a blocking finding needs a fix round anyway. This holds even when the project's own `/pr-review` skill or `CLAUDE.md` is
stricter. What the gate checks itself (CI, a review of the current head, the guard check, your go) does not change.

The review follows the instructions of the base branch, not those of the PR. While it runs, `CLAUDE.md`,
`CLAUDE.local.md`, `AGENTS.md`, `.claude/`, `.agents/`, `.mcp.json`, `opencode.json`, `opencode.jsonc` and `.opencode/`, in any
directory, are as at the PR's merge base; the review judges the PR's change to them as a diff. A changed review skill or
rule therefore counts from the next PR on. The PR that first adds the review skill has none to be reviewed with: merge
the skill by hand first. A file these only point to, such as an `@import` or a hook's script, is still read from the PR.

## Stuck reviews and the arbiter

When a PR's review makes no progress for two rounds, hits the round cap, or the worker disputes a blocker with a line
`<id>: disputed: <reason>` in its report, fanind starts a fresh `arbiter_model` agent (no worker slot). It rules per
blocker: confirmed with a precise acceptance test, downgraded to a follow-up, or an owner decision. It never
downgrades a critical blocker or one of fanind's own must-fix blockers (ID `fanind-…`, such as
`fanind-feature-map-…` or `fanind-decision-spec`), and never marks the PR ready.

- `arbiter: recommend` (default): the ruling reaches you as a `blocker` question with a recommendation; nothing
  changes until you answer.
- `arbiter: decide`: the arbiter itself downgrades non-critical blockers other than fanind's own. One whose impact the review named (wrong
  behaviour, data loss, security) becomes a `follow-up:` task; any other is dropped. The ruling is logged in the
  `arbiter_ruled` event. Set it only after you decided to trust it.

After the ruling: a fresh worker takes the task with the ledger (on `model_rules.upgrade` where set, within
`max_runs_per_task`); a second stall with independent parts splits the parts with a named impact into follow-up tasks (never a critical blocker or one of fanind's own,
which stay on the PR); the last step pauses
the PR with a question that names the concrete point. If the arbiter fails, the task goes to `needs_owner` with its
error, as before.

## Stopping and draining

A stop drains `fanind` instead of cutting the work it owns:

1. The scheduler takes no new lease and logs one `drain_started` event: no worker spawns, no review, gate read,
   pre-go check, picker, plan or merge starts. A worker result that arrives now is kept and applied after the
   restart.
2. What is in flight runs to completion or to its lease: a review posts, a post-merge hook ends, a `fanin_verify`
   returns. The API keeps serving reads and worker reports. Commands that would start work (`fanin go`, `resume`,
   `promote`, project `resume`, `task add`, `verify init` and a new `fanin_verify`) answer 503 `draining`; retry
   them once `fanind` is back.
3. Once nothing is in flight, the scheduler stops and `fanind` exits. `drain_timeout` (default 40m) bounds the
   wait: on expiry, what is left is cancelled and logged as an `activity_cut` event, and the next start runs it
   again: a cut review runs again on the same head, a cut hook keeps its hold (see the leases above).

`fanin drain` drains without stopping. While verify runs are in flight it first holds new ones only: a new
`fanin_verify` or push answers `draining`, and reviews, gate reads, merges and new workers go on. It then prints
`Holding new verify runs; other work goes on. Waiting for:` with one line per verify run. When the last of them ends,
`fanind` goes into the full drain by itself; run `fanin drain` again to see what that waits for. Without a verify run in
flight the full drain starts at once. The time in which either stage refuses verify runs and pushes does not count
against the `worker_max_wall` of a live run, so waiting for the restart uses up no wall time.
A `fanin_verify` whose run has ended (a final run state, or its task merged, done, failed or canceled) is cancelled at
once, also when the run ends during the drain: a wait for the host's lease gives up its place and a running step's
process group is killed on its host, so neither the drain nor `fanin deploy ready` waits for it. The kill reads the
group from `/proc` and falls back to `ps` where there is no `/proc` (macOS). A step `fanind` cannot kill is logged
(`verify: cannot end the step of an ended run`) and keeps its host's lease until it ends or reaches `verify_timeout`.
The verify of a push in progress (`fanin_push` or the push hook) is never cancelled.

The full drain keeps what a restart cannot leave half-done going: gate reads and the
merge of a PR whose gate is green go on (a gate read is read-only, a merge is one forge call). It starts no worker
run, nudges no worker into a fix round for a red gate (that round starts once the drain ends) and starts no review,
verify run, pre-go check, picker, plan, triage or PR hygiene. It prints `Draining: no new runs. Gates and merges
continue.`, then `drained` when nothing it waits for is in flight, else `waiting for:` and one line per activity or
starting run (`review of task a1 is in flight`); after that `gates and merges continue:` lists the gate reads and
merges in flight and the gating tasks whose gates it still reads. The web UI shows the notice of the stage `fanind` is
in. `fanind` stays in either stage until
it restarts or the drain is ended: `fanin drain --cancel` makes it start new work again (held work resumes at once)
and prints `drain canceled; new work starts again`; when `fanind` does not drain it prints `not draining; nothing to
cancel` and exits 0. A stop cannot be canceled. `scripts/deploy-self.sh deploy` runs the cancel itself on any exit after
its drain other than a finished deploy (a ready timeout, a failed build); if the cancel fails it prints
``run `fanin drain --cancel` by hand`` and keeps the original exit code. Under systemd the unit's `KillMode=mixed` sends SIGTERM to `fanind` alone, so its review and hook
processes are not killed with it, and `TimeoutStopSec=45min` leaves room for `drain_timeout`; see
[Install](install.md#stopping-drains).

### A loop that panics

A panic in one of fanind's long-lived loops (the scheduler, the watchdog ticker, the result watch, self-deploy,
the intake webhooks and cron, the notification queue and relay, the event-rate and database-size watches, the
stats updater, the shadow import, the SIGHUP reload) stops `fanind`: the log names the loop, the panic and its
stack (`fanind: loop panicked; stopping fanind`), `GET /api/v1/health` answers `degraded` with `<loop> loop is not
running: ...` while it drains, and `fanind` exits 1 so the service manager restarts it. A scheduler that ends on a
store error stops it the same way. Report the panic with its stack; the restart only gets the work moving again.

### Draining for a deploy with an expiry

`fanin deploy drain --for 2h` holds new work back for a deploy without stopping what runs: for the given time
`fanind` starts no worker and takes no auto answer (stuck questions) and no auto resume (`fanin pause --for`).
Running workers, gate reads, reviews and merges go on. It prints `deploy drain until <time>` and what is in flight
(`nothing in flight; fanin deploy ready decides the restart` when it is idle). The drain ends by itself at the
deadline, records `drain_ended`, and the held work starts; a `fanind` restart keeps it. A second call moves the
deadline. The API snapshot shows it as `drain.deploy` (`since`, `until`). It is no restart
predicate: restart only when `fanin deploy ready` prints `ready`. Unlike `fanin drain` it is stored and has an end,
so a forgotten drain cannot hold work back for good.

### The deploy record and its lock

`deploy.json` in the state directory records the merged head, the deployed commit and the merged tasks no deploy has
built yet. `fanin deploy merged` and `fanin deploy deployed` change it while they hold a lock on `deploy.lock` beside
it, so a merge recorded during a deploy is not lost. The lock file is empty and stays there; leave it in place, since
deleting it while a command runs lets a second one change the record at the same time. A command that cannot get the
lock within 30 seconds changes nothing and fails with `deploy record <path> is locked by another fanin for 30 s; run
the command again`: do that once the other `fanin deploy` command has ended.

## When fanind cannot gate its own fix

`fanin/review` is a required check, and only a running fanind posts it. When a PR fixes fanind itself and the
running daemon is down or cannot post the check, the PR can never turn green. Only then, merge that one PR by
hand as repo admin:

1. Check that every CI check except `fanin/review` is green.
2. Read the diff yourself; no review gate stands behind this merge.
3. Merge the PR as repo admin, bypassing the required `fanin/review` check.
4. Build `fanind` from the merged main and deploy it.
5. Run `fanin drain`, then wait until `fanin deploy ready` prints `ready` (it names a review, gate read, merge,
   hook, verify run or spawn in flight; live workers, timers and open questions survive the restart) and restart fanind (see [Starting fanind](#starting-fanind)); the
   fixed daemon adopts the live runs and gates the next PRs.
6. Run `fanin doctor` and fix anything it reports.

This is only for a fix of fanind itself. A PR that touches anything else waits for the daemon's review, however
long that takes.

## Deploying the web UI

The web UI is embedded in the `fanind` binary (`internal/api/web`). After every merge that touches
`internal/api/web`, deploy `fanind` yourself: a merged UI change is not live until the daemon is rebuilt and
restarted. Compare the build id in the UI footer, or `commit` in `GET /api/v1/health`, with the merged commit.

Every web and API answer carries `Content-Security-Policy` (own files only, no inline script or style, no
framing) and `X-Content-Type-Options: nosniff`.

After an update the app offers a reload: an open tab or installed app that sees another build than the one it was
loaded with shows "A new version is available" with a **Reload** button (within about a minute while it is visible).
It never reloads by itself, so finish or copy what you are typing first. **Dismiss** hides the banner until the next
build.

## Logs

`fanind` logs to stderr, so under systemd `journalctl -u fanind` reads them (`-f` follows, `--since "1 hour ago"`
narrows). `log.format: json` (default) prints one object per line; `jq` filters it:

```sh
journalctl -u fanind -o cat | jq 'select(.project == "alpha")'
journalctl -u fanind -o cat | jq 'select(.task_id == "t1")'
```

Lines carry `task_id`, `run_id` and `project` where they apply; `log.level` sets the detail. Tokens are never
logged.

`sched: step failed, retrying` with a `project` holds that project for 30 seconds while the others keep moving; the
step is retried on its own. A store event that fails five times in a row is skipped: fanind logs
`sched: event quarantined`, records an `event_quarantined` event on the task (its detail names the event, the run
and the error) and sends you the same text as a note. Look at the named run with `fanin status`; the task's later
events are applied as usual.

## Analysis results

An analysis never writes its answer into a repo: no docs PR, no issue. The worker writes one self-contained HTML
file (inline CSS, no script; a Markdown file is the fallback and is rendered to HTML) and reports it as kind `file`.
fanind stores it with the task and serves it read-only at `GET /api/v1/tasks/<id>/result`, which the task page of the
web UI links ("Result") and which the owner note of a finished analysis names. The answer carries a content security
policy that allows no script and no network and puts the page in a sandbox, so nothing in a result reaches the UI. A
file of more than 2 MiB or without an `.html` or `.md` extension is refused when it is reported. If the worker reports
a file fanind holds no copy of, or opens a PR or an issue, the task goes to `needs_owner` and is never `done`. Work
the analysis recommends is a recommendation in the file; you turn it into tasks (`fanin task add`).

### Mockups and other files of a PR task

A PR task that produces a mockup (a self-contained HTML page, screenshots) attaches the files to its `done_pr` report
(`attachments`: up to 10 `.html`, `.png`, `.jpg`, `.gif` or `.webp` files of at most 2 MiB each). fanind stores them
with the task and serves them read-only at `GET /api/v1/tasks/<id>/files/<name>` under the same safe headers as an
analysis result (no script, no network, sandboxed); the task page lists them. The question `approve mockup <name>?`
names every file's URL, so you open the mockup from the question. A file that is not allowed, too big or too many is
refused when the worker reports.

## Web UI

Open `http://<listen address>/ui/` in a browser. A task page is `#task/<id>`; the push note links to it. The desktop opens on the pipeline view, the phone on Now. "Needs you (n)" is the one counter of what waits for you: open questions (answer with one click; a task with several open questions shows each with its own buttons, and answering one leaves the others open), go and cancel confirmations, PRs ready for go, failed runs, dead waits, holds and paused projects. It opens a review mode that walks them one at a time. Now orders everything by state: Needs you, Running, Being fixed, Merged today, Projects; an empty section says why it is empty in one line, and the tiles at the top jump to a section. The pipeline view draws every task as a node in the columns Queued, Needs you, Running, Gating, Merging and Done, one lane per project, with a detail drawer per task; a project whose running tasks exceed its limit shows its slots in the warning colour. Decisions lists the routine decisions workers took, each with Confirm and Overturn; on a phone it is the end of Projects. The Hosts tab lists every machine of the setup: this host first (named `local`, with its hostname), then each host of `hosts.yaml`, with the agents `hc ls` shows there and the slots in use. Workers of unfinished runs are "managed", every other agent is an owner session; a host marked "observe only" (`observe: true` in `hosts.yaml`) is shown but never runs workers. A host that cannot be reached shows the error and its last-seen time while the rest of the page and the scheduler carry on; each host is asked with a 5 s limit and its answer is reused for 10 s. With `placement.load` observe or enforce each host card has a chip (*Has room*, *Full*, *Settling*, *No reading*, *Unreachable*), the
reason in words ("Full: load 3.1 per core for 2 min, limit 1.0"), the load, memory, disk and workers each next to its limit, the tasks
the host holds ("Holds 4 tasks since 14:02"; in observe mode "Would hold ...") and the age of the reading. *No reading* is never
room: the host has sent nothing usable, and with `enforce` ordinary tasks do not start there. With `enforce` the Queue view shows the chip "host A full" on a task the host holds; a top-ranked project shows "top" in the Projects view on every screen size. With `placement.load: off` none of
this shows. The hosts Times read as "3 h ago"; hover for the exact time. An address the UI does not know shows a short hint and lands on the start view. The theme button (the header on a desktop, the ⋯ menu on a phone) switches between the system scheme, dark and light and is remembered in the browser. The UI has a web manifest and icons, so "Add to Home Screen" opens it as an app without browser bars; there is no service worker and no offline mode.
view lists the workers per host with its slots in use out of its capacity (the sum of `max_parallel` of
its projects) and its projects; an unreachable host is marked stale with its warning and when it was last seen. The
page updates live. A refused command stays on screen, at the question or in the banner, until you dismiss it.

### Install it as an app

Open the HTTPS address of the UI, sign in, then use the browser menu and choose Install (or Add to Home Screen). This also works behind a reverse proxy that asks for a login: the browser fetches the manifest with your session cookie. Plain http is not installable; that is the browser's rule, and the UI stays usable in a tab.

### Deploy status view

**Deploy status** in the ⋯ menu opens `#deploy`, which answers whether main is deployed and whether it is healthy.
It is read only and has no deploy button. It shows:

- **Running fanind** and **Deployed**: the commit of the running build and the commit last recorded as deployed.
- **Main head**: its commit and title, marked *up to date* or *behind* (*n merges behind* when the merges are known).
- **CI of main**: `green`, `red` (with the failing checks), `running` or `unknown`. When the forge cannot be read it
  shows `unknown` and the error.
- **Last deploy**: when it happened, or "not recorded".
- **Self-deploy**: *Not draining*, *Draining* (with the number of verify runs and activities in flight) or *Ready*
  (draining with none of those in flight). Before a restart by hand, still check `fanin deploy ready`.
- **Merged, not deployed**: each merged task that no deploy has built, with its title, merge commit and
  live runs.

A merge that waits for the deploy can wait on `merge`, `post_merge`, `activity`, `spawn`, `build`, `retry` or
`interval` (the `deploy_waiting` event's `reason`). `interval` means `self_deploy.min_interval` holds it: the event
says when the last deploy was and when the next may start, and the merges that arrive meanwhile deploy together.
`fanin status` shows the same as `deploy: waiting (interval): ...`.

The main head and its CI are read again at most every 30 seconds. Without `self_deploy` in `fanin.yaml` the view
only says that self-deploy is off. Setting `self_deploy` takes effect after a restart of fanind.

### Watching a worker live

A running task's page has a **Live** button (with a green dot) in its action row. It shows what the worker's terminal
shows right now: on a phone as a sheet over the lower half of the task page (drag handle: taller; ⤢: full screen),
on a desktop as a panel beside it. The view is read-only: you cannot type into the worker from it. fanind reads the
worker's screen only while a view is open, at most once a second and sends it only when it changed; nothing of it is
stored. Hiding the tab pauses the view, coming back resumes it; it says "Ended" when the run ended and keeps the last
screen. At most `api.live_viewers` views (default 3) are open at once; a further one says "Full" with "Try again".

### Verify evidence

The task page has an Evidence section when the task has verify runs: the verdict, the reasons, the features the verify
drove, its screenshots and terminal captures and its side effects, newest head first, one entry per verify attempt
("run 2, attempt 3"). Each attempt keeps its evidence on the control host in `<store dir>/runs/<run>/evidence/<n>/`
(n = 1, 2, ...); fanind never reuses or deletes an earlier attempt's directory, so every attempt stays listed and
served. Evidence from before attempts sits directly in `runs/<run>/evidence/` and is shown without an attempt. "This
verify is older than the head" means the PR moved on after that run. The stage bar shows `verify` between Working and
Checks. The same data is `GET /api/v1/tasks/<id>/evidence`; the files are served only when the attempt's manifest
lists them. The forge sees only the status `fanin/verify` with a short line; screenshots and captures stay in fanin.

### Verify views

A project with a `verify_run` block shows a "verify" chip on its board lane (the failing feature count, else the last verdict). It opens `#verify/<project>`: counts, the feature tree with each feature's last verdict, the paths no feature covers and a banner when the verify skill is broken. A feature opens `#verify/<project>/<feature>`, its run history with regressions marked; a run links to its task. The task page shows a verify block above the evidence: verdict, features driven, reasons, screenshots, terminal captures and side-effect files. A project without `verify_run` says so; evidence the retention sweep removed says "evidence swept". The views are read-only and update by themselves.

### Approving go and cancel in the web UI

Go and Cancel task in the web UI ask like `fanin go` and `fanin task cancel`: the task then shows the pill "waits for you",
sits in the "Waits for you" band and counts in "Needs you". The Needs you review lists the confirmation as "Approval" with
the buttons Approve (key 1) and Deny (key 2); the task page and the drawer show the same card at the top. The card asks
about the action ("Cancel t1?") and has these rows:

- **Action**: "Merge" or "Cancel".
- **Task**: the task id, which links to its page, and its title.
- **Effect**: which pull request merges, or which tasks are cancelled, replaced or keep waiting, with the cancel's reason.
- **Asked by**: how long ago and from where it was asked; shown only when the daemon says so.

The countdown "expires in m:ss" turns red below 2 minutes. At "expired" the buttons are off. An expired or answered
confirmation disappears with the next refresh; answering one that is no longer pending shows the daemon's message.

The first Approve or Deny in a browser asks for the confirm token (the value of `owner_confirm_token_env`). fanind
checks it and sets its own cookie for approvals only (`fanin_confirm`: HttpOnly, SameSite=Strict, `Secure` over HTTPS,
path `/api/v1/confirmations`, 8 hours, signed with a key derived from the confirm token, so the owner token cannot
forge it). The page never stores the token, and no page file or snapshot contains it. Sign-out drops that cookie too.

### Web sign-in

Every read and every command needs the owner, except `GET /api/v1/health`. The UI signs in through your OIDC
provider (the `oidc` block, [Configuration](configuration.md#web-sign-in-oidc)): open the UI, you are sent to the
provider, and back to the page you asked for (a `#task/<id>` link included). fanind then sets its own cookie
(HttpOnly, SameSite=Lax, `Secure` over HTTPS, 30 days, renewed on use). The header shows who is signed in and a
"Sign out". An action that hit an expired session is repeated once you are back. The CLI, scripts and Prometheus use
the owner token as `Authorization: Bearer <token>`; reports use the run token and webhooks their signature.

Setup: register a confidential client at the provider with the redirect URI `https://<your host>/auth/callback`,
write its secret to a 0600 file, add the `oidc` block, restart `fanind`. A wrong identity gives 403, an unreachable
provider 502 (`provider_down`); both leave you signed out. Sign-out clears the browser's cookie only: a copied cookie
works until it expires, so rotate the owner token (which ends every session) if one leaks. To open the UI in the
LAN, put an HTTPS reverse proxy in front.

Behind a reverse proxy the live view needs the event stream unbuffered. fanind sends `X-Accel-Buffering: no` and
`Cache-Control: no-cache` on `/api/v1/events`, which nginx honours; for another proxy turn response buffering off for
that path and allow an idle read of at least a minute. An idle stream carries a heartbeat every 25 s; when two are
missed the header shows "reconnecting" and the page opens the stream again, so a proxy that holds the stream back
shows as such instead of a quiet "live".

Migration: an unauthenticated `GET` now answers 401. Give Prometheus the metrics token for `/metrics`
([Metrics token and Prometheus](configuration.md#metrics-token-and-prometheus)), and send the owner token from any
script that read `snapshot` or `events`.
Without an `oidc` block the web UI cannot sign in unless a trusted proxy supplies the user; it then shows a notice.

`GET /api/v1/snapshot` lists each project in `project_info`: host, forge, worker kind and runtime, `max_parallel`,
`return_slots` (when set), `serial` (when on), `serial_parallel` (when `disjoint`, `lanes` or `optimistic`, with
`lanes` and `default_lane` for `lanes`), `slots_used` (runs that work), `active_prs` and `parked_prs` (the PR lane, counted apart), whether it is paused, and its colour with `color_source` (`derived` or `override`). A project whose config cannot be
read, or that left the config, keeps its entry with `error` saying why.

## Terminal client

`fanin tui` opens the terminal client on the alternate screen; it needs a terminal on stdin and stdout and otherwise
exits with an error that points to `fanin overview` for a one-shot view. `--view inbox|board|pipeline|hosts|errors|help`
picks the start view (default `inbox`), `--project NAME` filters the lists, `--ascii` draws with ASCII characters;
`NO_COLOR`, `TERM=dumb` and a locale without UTF-8 drop colour and Unicode too. The terminal must be at least 44
columns wide. Every key is one lowercase letter, a digit or Enter: `v` opens the views sheet (then `1`-`6`), `?` the
help, `b` goes back (Esc works too), `q` quits. This first slice has the frame, header, help and views sheet; the
data views follow.

## Driving fanin from Claude Code

The repository ships four skills in `.claude/skills/` for an orchestrating Claude Code session that works against a
running `fanind`. Open Claude Code in a checkout of the repository, or copy the four directories into
`~/.claude/skills/` to use them from any project.

- `overview`: `fanin status`, `fanin overview` and the open questions, owner items first, each with its ready
  `fanin` command.
- `agents`: one line per live run from `/api/v1/snapshot`, runs waiting on you first.
- `decide`: walks the open questions and ready-for-go tasks one at a time with a recommendation and runs the
  command you pick.
- `orchestrate`: queues work with `fanin task add` or `fanin task import`, follows it with
  `fanin wait --owner --after <seq>` and surfaces each owner event.

The skills take the daemon only from the environment: `FANIN_URL` (or `--daemon-url`) and, for commands,
`FANIN_TOKEN` (or `--token`). Export both in the shell that starts Claude Code; a skill stops with a message when
`FANIN_URL` is unset. No skill holds a host, address, port, user name or path, and `make ci` fails when a skill
file contains an IP address or an absolute home path.

## MCP server

`fanin mcp` serves MCP tools over stdio. By default it is read-only: it needs only `FANIN_URL`, holds no token and
cannot change anything. Register it in the session's MCP config:

```json
{"mcpServers": {"fanin": {"command": "fanin", "args": ["mcp"], "env": {"FANIN_URL": "http://127.0.0.1:7420"}}}}
```

Read-only tools (each prints JSON, same as the API and the CLI):

- `fanin_status`: the snapshot of what is open.
- `fanin_tasks` (optional `project`, `status`, `limit`): the open tasks.
- `fanin_task` (`task`): one task, open or closed, with its runs, questions, verdicts and events.
- `fanin_runs` (`task` or `run`): the runs of a task, or one run.
- `fanin_events` (optional `after`, `type`, `task`, `project`, `limit`): one page of the event log; pass `next_cursor` as `after` for the next page.
- `fanin_questions` (optional `project`, `task`): the open questions.
- `fanin_hosts`: the worker hosts with their agents.

A failed call is a tool error with the status, code and message, or the daemon URL when fanind is unreachable.

### Queue tool

`fanin mcp --tier queue` serves only `fanin_task_add` (`project`, one of `task`, `analyze` or `plan`, optional
`priority`, `after`, `model`, `allowed_paths`; a task with findings is refused, complete it), with the queue token from `FANIN_QUEUE_TOKEN` and no owner token. Without the variable
the command exits 2. Setup: [API](api.md#mcp).

### Owner tools

`fanin mcp --tier owner` serves the owner tools instead, so an agent session answers questions without a shell. It needs
`FANIN_TOKEN` too (without it the command exits 2):

```json
{"mcpServers": {"fanin": {"command": "fanin", "args": ["mcp", "--tier", "owner"], "env": {"FANIN_URL": "http://127.0.0.1:7420", "FANIN_TOKEN": "<owner token>"}}}}
```

- `fanin_questions`: the open questions with their options.
- `fanin_answer` (`task`, `answer` and/or `text`, optional `question_id`, `revision`): same rules as `fanin answer`; an invalid option is refused with the options, and with several open questions, or for a number on a question asked again after a timeout, `question_id` is required (the refusal names each question).
- `fanin_go` (`task`, `confirm`): same as `fanin go`: it refuses without `confirm: true`, which the agent passes after you agreed, and then only asks. It answers the pending confirmation and that you must approve it with `fanin confirm <id>` or Approve in the web UI; no MCP tool approves.
- `fanin_cancel` (`task`, optional `replacement`, `reason`, `confirm`): same as `fanin task cancel`; asks like `fanin_go`.
- `fanin_supersede` (`task`, `by`, optional `reason`): same as `fanin task supersede`.
- `fanin_task_add` (`project` and one of `task`, `analyze`, `plan`, plus the optional fields of `fanin task add`): queues a task and answers with it.
- `fanin_task_list` (optional `project`): the open tasks as JSON, same as `fanin task list`.
- `fanin_resume` and `fanin_release` (`task`, optional `reason`; release also `drop_after`): same as `fanin task resume` and `fanin task release`.
- `fanin_priority` (`task`, `priority`): same as `fanin task priority`.
- `fanin_queue_batch` (`project`, `ops` with `task`, `priority`, `place`, `ref`, optional `revision`): same as `fanin task batch`; answers the revision and the undo batch to send back as is.
- `fanin_task_edit` (`task`, optional `text`, `title`, `model`, `priority`, `after`): same as `fanin task edit`.
- `fanin_status` (optional `project`): tasks, runs, questions, holds, locks and the newest events, as JSON.
- `fanin_why` (`task`): what holds the task, as `reason_code`, `sentence`, `since` and, for a gating task, `gate`; same as `fanin why`.

Every tool announces a title and the hints `readOnlyHint`, `destructiveHint`, `idempotentHint` and `openWorldHint`, so a
client can ask before a destructive call. An argument a tool does not know is refused with the JSON-RPC error -32602
naming it; nothing is done.

A daemon that cannot be reached, or a refused call, is a tool error that names the cause, never a success message.

## Worker MCP server

`fanin worker-mcp` serves the worker tools over stdio. fanind sets `FANIN_URL`, `FANIN_RUN_ID` and `FANIN_RUN_TOKEN`
for each run; without them the command refuses to start and names the missing variable.

- `fanin_report` (`kind`, plus `pr`, `branch`, `issue`, `issue_url`, `text`, `reason`, `test` or `widen_paths`): the
  run's result. `kind` is one of `done_pr`, `pushed`, `committed`, `issue`, `file`, `nothing`, `blocked`; a `blocked` report
  names `reason`: `verify_red_outside_diff` (with `test`), `needs_secret`, `needs_decision` or `env_broken`, and
  may name in `widen_paths` the files outside `allowed_paths` a push was refused on. A worker that reports a red its own
  PR caused (red on the PR head, green on the merge base, the test inside `allowed_paths`) is sent back once to fix it,
  and the next such report asks you (stop cause `own_red`). This needs a GitHub forge, which can read the checks of
  a commit. Texts are
  kept as one line of at most 400 characters.
- `fanin_progress` (optional `text`): the heartbeat of a long run; workers call it only during long background waits.
- `fanin_verify` (no arguments): fanind runs the project's `verify` steps in the run's worktree and answers once with
  `pass`, or the failing step with the end of its log (`fail`, `timeout`, or `busy` when another heavy step held the
  host's lease for `verify_timeout`; the run keeps its place in the host's queue for 10 minutes). A step that passed
  on a clean commit is not run again for that commit, by `fanin_verify` or the push hook, and a running step is not
  cut when its caller hangs up. A project without `verify` steps answers with an error, and the worker runs
  its checks itself.
- `fanin_ask` (`question`, 2 to 4 `options` with `label` and optional `description`, `recommended` counted from 1,
  `class` (`secret`, `delete`, `release`, `deploy` or `irreversible`), optional `allow_text`): asks you a decision. It shows up like any other question (`fanin answer <task> 2`, or
  free text when allowed) and your answer goes back to the worker as the tool result; nothing is typed into the
  pane. If the run ends first, the question closes with `worker ended: ...`; after a timeout it is
  [asked again](#a-timeout-while-a-task-waits-for-you).
- `fanin_decide` (same `question` and `options`, `chosen` counted from 1, a one-line `why`, `routine: true` and optional
  `important`): a worker never stops for a question it can answer with its own recommendation. It records the decision
  and works on; it never waits. A choice that leaves the task's scope, contradicts its spec, needs costly rework,
  changes an API or schema incompatibly or has no clear recommendation is decided too, but flagged `important`;
  `fanin decision list` (marked `IMPORTANT`) and the web UI list those first. A task with a
  high-impact label refuses it and the worker uses `fanin_ask`. Only five classes still come to you through
  `fanin_ask`: a secret or credential, deleting data, a release, a prod deploy and an irreversible step outside the
  worker's worktree; a `fanin_ask` for anything else opens no question and tells the worker to use `fanin_decide`.
  Decisions live in the project's spec, not in a decision log: the worker writes the chosen behaviour into the spec
  or concept document of the affected feature in the same PR (an architecture decision with a rationale also gets an
  ADR, which the spec links), and the PR description's `## Decisions (self)` section names every recorded decision with
  a link to the spec section it changed, or with `no spec impact: <reason>`. fanin's review blocks a decision whose
  link names no spec or concept document the PR changes (Markdown below a folder with `docs`, `doc`, `spec` or `specs` as a word of its name, such as `dev-docs/` or `ui-spec/`, or a
  file named `*spec*`, `*concept*` or `*requirements*`), and a PR that names fewer decisions than the worker recorded.
  Only the worker's own decisions count, each question and choice once: what fanin recorded itself (a scope widening) is
  left out. The blocker lists the recorded questions the description does not quote, as candidates.
  You do not review decisions: the merge of the PR confirms them (`resolved_by` `merge`, with the PR number), a task
  that ends without a merge voids them, and neither `fanin wait --owner`, the notifications nor `fanin overview`
  report them; read them in the spec. Decisions still open when this version first starts are confirmed once and
  logged (`decision_reviewed` "by migration"). Your
  own answers to `fanin_ask` that decide behaviour go into the spec the same way, and `fanin decision overturn`
  tells the worker, or the follow-up task, to update the spec to your correction.
- `fanin_reserve` (`series`: the pattern the prompt lists, or a path of a file of the series): in a project with
  `reserve_numbers: true`, the worker takes the number of each new migration or ADR from fanind instead of its
  checkout, so two parallel PRs never take the same one. Calling again returns the number the task already holds, also
  in a later run; `further: true` takes another one for a second file of the series. A host whose `fanin` is older
  cannot send `further`: update it. A task that is canceled or done gives its numbers back; a
  PR whose new numbered file uses a number its task did not reserve is RED `reserve` until the worker renames it.
- `fanin_pr_images` (`pr`, `files`: 1 to 10 `.png` or `.jpg` paths inside the worker's worktree, at most 2 MiB
  each): hosts the images of a PR body. fanind checks that the PR is the run's own, pushes the images in one commit
  to the branch `assets/pr-<n>-<slug>` with its own forge login and answers their raw URLs, so a UI PR never blocks
  on a worker pushing an assets branch. The URLs pin the assets commit. GitHub forges only; fanin never deletes
  these branches, so a merged PR keeps its images.
- `fanin_push` (`branch`, optional `title` and `body` for the PR): fanind pushes the run's own
  branch without force and opens or reuses its PR. Another branch, the base, `main`, `master` or a branch the forge
  protects is refused and nothing is pushed, and a failed delivery is an error, never a PR. Before delivering, fanind
  runs the checks of a worker's `git push`: the test-first order check (below), the merge check, the
  scope check and the verify steps. The run's worktree must have the branch checked out, at the same commit
  before and after. A failed check refuses the call with 403 and the outcome, and
  nothing is pushed. When the PR's description misses a decision recorded with `fanin_decide`, or names one without a
  changed spec document, the answer lists the missing items; the push itself still went through. The call answers only once the checks end, which can take as long as all verify steps together.
  It counts as a verify run in a drain: `fanin deploy ready` names it, and a new push during a drain answers 503. A remote worker must use it; a local one may. For a remote run fanind
  fetches the branch from the host's worktree over ssh into the project's mirror and pushes it from there with the
  control host's git credential; nothing is written to the host. A rejected push (the worker rewrote its branch) is
  a `delivery_failed` error and is never forced; a second call reuses the open PR.
  With a `body`, a call on a branch whose PR is open replaces the PR's body (and its title, if given), also without a
  new commit. So a worker without `gh` corrects a PR text the review rejects by itself. It overwrites edits you made to
  the body by hand; only the lines fanind wrote stay. Without a `body` the PR text stays as it is, and a PR from a fork
  is never touched. A failed update is an error to the worker.

A report counts only with the token of the task's current run; a report from an older run is refused and logged.
A worker without MCP writes `result.json` (the same fields plus `"token"`) into its run directory instead. fanind
looks for it every 5 seconds in each working or stalled run, takes it like a `fanin_report` and then deletes it. A
file that cannot be parsed or carries a wrong token is an error, never a result: it stays and is logged once as
`resultwatch: result.json refused`.

`fanin report <kind> [--pr n] [--branch b] [--issue n] [--issue-url u] [--text t]` is the shell form of both. With
`--dir <run directory>` it writes `result.json` atomically (the run token from `FANIN_RUN_TOKEN`); without it, with
`FANIN_URL`, `FANIN_RUN_ID` and `FANIN_RUN_TOKEN` set, it sends the report to the daemon. An unknown kind or a missing
field is exit 2 and writes nothing; a refused token or an unwritable directory is exit 1.

`fanin worker-usage` is a Claude worker's status line. fanind starts each Claude worker with a settings file whose
`statusLine` runs it with the run's `mcp.json`, where it finds the run token, so a worker shows `fanin <run> · context <n>%` instead of your own status line. It sends the
tokens and the context share of every response to the daemon, which adds them up for `budgets.max_tokens_per_run`
and checks the share against `budgets.rollover_pct`. The token budget weighs tokens as they are billed: cache
reads 0.1, uncached input 1, cache creation 1.25, output 5, so a long cached context does not spend it early; an
update Claude Code cancels is not counted, so the total runs a little low. opencode workers report no usage.

A Claude worker whose context fills up is first told to `/compact` and goes on in the same session, at most twice
per run; after that, or when tokens or fix rounds are spent, it hands over to a fresh run. Before the fresh run
starts, fanind commits and pushes the spent run's uncommitted work to its branch (`chore(wip): ...`) and writes the
handover from facts: the branch's commits, the PR and its checks, red review findings and the last failing verify
step.

`fanin worker-hook` is a Claude worker's hook. The same settings file runs it on every tool call, when the worker
ends its turn and when the session ends. Each tool call is a heartbeat (at most one `progress` event `hook` per
30 s), so a busy worker never stalls even when the model forgets `fanin_progress`, and its quiet pane no longer
counts as a stall. A worker that tries to stop without a result is told once to report with `fanin_report`; its
stop and session end show as `worker_stopped` events. A hook that cannot reach fanind blocks nothing: the stall
timer and, for runs without hooks such as opencode, the pane fingerprint still catch a stuck worker.

The same settings enforce the worker rules instead of only asking for them. Before a `git push` fanind runs the
project's `verify` steps in the worktree and denies the push, with the failing tail, unless they pass; a head that
passed once is not verified again. For a task with `allowed_paths` the same hook, and `fanin_verify`, first check the
branch's diff against `origin/<base>` and deny the push, naming every path outside the scope (a rename or deletion
counts by its old and its new path); the worker reverts the path or reports `blocked` with reason `needs_decision` and
the paths in `widen_paths`. fanind widens exact plain files itself and nudges the worker to push again; otherwise you
get the scope question or widen with `fanin task scope --add`, which takes effect without a restart. In a project with
`scope_mode: advise` the hook and `fanin_verify` do not deny the push for such a path: they name it once and go on, and no
scope question is asked. Still refused there are CI, `Makefile`, lint, check, verify, `.claude/` and secret-like files outside the
scope, a loosened shared path, and every path outside in a learn, webhook or verify-maintain task.

`fanin_verify` (not the push hook or `fanin_push`) also checks the test-first order of the branch before its first
step, in a project on a GitHub forge: while no commit of the branch is pushed, a first source change with no earlier
test-only commit fails at step `test-first` with the reason, so the worker reorders the commits before it pushes.
Once a commit is pushed it only logs a warning, and a change of `review_skip_paths` only is not checked. A history
that cannot be read is an error. Every push has the check below as well.

In a project on a GitHub forge the hook also checks the test-first order of the whole branch before a `git push` of
the task branch. It denies the push when the first commit that changes source has no test-only commit before it, also
when that commit was pushed earlier; the denial names the commit and its files. The worker puts the failing tests in a
commit of their own before it and pushes the rewritten branch with `git push --force-with-lease origin <branch>`. The
only exemption is a commit that is a pure move (whole Go declarations moved unchanged within one package): it carries the
line `Test-First: none (pure move)` in its own message, and fanind proves it from the diff of that commit. The other
commits of the branch still need their test first, `chore(deps)` and `ci` commits too, and the denial says why a
`Test-First` line does not count. An
order that cannot be computed (an unreadable history, an invalid `review_skip_paths` pattern, a forge missing from
`forges.yaml`) denies the push too and names the cause: fix that and push again. Docs-only and tests-only branches,
changes of `review_skip_paths` only, and pushes of other branches, tags or deletions are not held up.

`fanin_push` runs the same check and refuses the same commits, for a run on a worker host in its worktree there; a host
that cannot be reached refuses the push too. It never rewrites a pushed commit. So a local worker pushes a rewritten
branch with `--force-with-lease`, while a remote worker rewrites only what it has not pushed yet and otherwise reports
`blocked` with reason `needs_decision`: then push the rewritten branch yourself, or decide how to go on.

`push_verify_timeout` (default 45m) bounds the push hook: set it above your whole suite. A `git commit` on the base branch is denied. A worker whose PR is open cannot stop with a dirty tree,
unpushed commits or a branch behind its base; it is told once and then ends. The guard hook lets a worker rebase its
own branch and push it with `--force-with-lease` or `--force-if-includes` with an explicit refspec; a plain
`--force`/`-f`, a `+refspec`, a force push to the base branch or to any other branch is denied. A denied plain
force or a lease push without a refspec names the command to run instead (`git push --force-with-lease origin <branch>`),
which the worker prompt also states. The settings also deny
pushes to `main`/`master`, `gh pr merge` and edits to changelogs, lockfiles and the release-please manifest. A new
session is told its branch, base and open PR.

## Thin task warnings

`fanin task add`, `fanin task import` and the API check each new owner task: no `allowed_paths`, a text shorter than
`intake.min_text_chars` (default 600), no line naming the tests, no line naming the docs to update, no
`Recommended model` line, an `--after` task that is done or canceled (`after_done`) and an allowed path whose parent
directory does not exist (`path_missing`). A task with such a finding is refused, naming each with its fix, unless
the warnings are accepted (`--accept-warnings`, `accept_warnings`, the web form's confirm; see the `task add` rules
under [Owner commands](#owner-commands)). An accepted task keeps the list: the CLI prints it on stderr, the API returns it as
`warnings`, the web task view shows it and `fanin overview` counts it as `intake warnings (n)`. A project with
`intake.strict: true` refuses the task even then. A `--fix-for` task follows the same rules; analyses, plans,
webhooks, cron and release tasks are not checked. See [configuration](configuration.md).

### Weak worker kinds

For a [weak kind](configuration.md#weak-kinds) each warning above is an error that `--accept-warnings` does not lift
(`after_done` and `path_missing` stay warnings), and two more apply:

- `too_wide`: more than `intake.weak_max_paths` (default 3) production paths, or one that covers a whole package (a
  directory such as `internal/x/`, or `internal/x/*`, `internal/x/*.go`, `internal/x/**`).
- `no_test_target`: the text names no test file and no scenario id.

If you named the kind (`--worker`) or a model (`--model`), the task is refused: fix the findings, split the task or, when
`claude` is configured and not weak, name it (`--worker claude`). If only the project's `worker_kind` is weak, the task is queued on `claude`
instead, with the findings and a `weak_rerouted` note. It is then checked like any `claude` task: thin task warnings
need `--accept-warnings` and `intake.strict` refuses them; only `too_wide` and `no_test_target` are skipped. It is
refused when `claude` is not configured or is weak too.

On `claude` the project's model settings still apply: `model_rules` (and `--upgrade`), `worker_model` and `model`. A
setting that names a model `claude` lacks never falls back to the default. A task that would be moved to `claude` is
refused instead, with a `reroute_model` finding that names the model and the rule; change that setting or give the kind
that model. With `--worker claude`, or for a model the picker chose, the task does not start and shows the model error.

## Metrics, overview and doctor

- `GET /metrics` on the daemon's `listen` address serves Prometheus text once `metrics.prometheus.enabled` is true
  (default false: 404; reloads live). It takes the metrics token or the owner token
  ([Metrics token and Prometheus](configuration.md#metrics-token-and-prometheus)). It lists `fanin_tasks` and
  `fanin_runs` per project and state, and the counters `fanin_runs_started_total`, `fanin_nudges_total`, `fanin_merges_total` and
  `fanin_adapter_errors_total`. It also lists `fanin_reconcile_repairs_total`, `fanin_late_reports_total`,
  `fanin_pick_fallbacks_total` (picks the model made because the todo file did not parse),
  `fanin_reconcile_loops_total{reason}` (a repair that failed three times went to the owner; restarts at 0 with the daemon),
  `fanin_merge_retries_total{reason}` (a pre-go check or merge retried after an expired lease or a store error;
  restarts at 0 with the daemon),
  `fanin_green_discarded_total` (green results thrown away because the same PR in line was updated with the base again; expected 0),
  `fanin_tasks_without_driver` (open tasks the last reconcile pass found without a driver; one left so for two passes is flagged `undriven`), `fanin_nudges_avoided_total`, `fanin_reconcile_deferrals_total` (passes that waited for unread store events; both restart at 0 with the daemon) and
  `fanin_oldest_gate_episode_seconds`, `fanin_task_state_age_seconds{project,state}` (age of the oldest open task in a state; the web UI shows each task's age and marks it `over` past `worker_max_wall` or `review_timeout`), `fanin_stalled_projects`, `fanin_stall_alarms_total` and `fanin_state_budget_exceeded_total{phase}` (tasks past a `budgets.state` limit);
  `fanin_review_findings_total{project,rule,layer}` counts the findings of posted reviews: the review comment
  carries them in a `fanin-findings` JSON block, fanind stores each as a `review_finding` event, and a comment
  without a readable block is retried once and then fails like a comment without a verdict.
  `fanin_build_info` carries `version` and `commit`. An unreadable store is a 500.
- The unit's `WatchdogSec=180s` restarts fanind when its scheduler loop completes no step and applies no
  finished result for that long; the
  loop feeds the watchdog itself, so a hung loop is restarted and an idle one is not. Keep `WatchdogSec` above
  60 s.
- `fanin overview [project...]` first prints a `Gate` block with the gating tasks of the shown projects, as
  `fanin status` lists them, then each project's board: done this run, next, waiting for owner (with the
  reason: the latest state detail, the failed or canceled task a stranded one waits on, or for a PR in the gate the
  go or the answer it waits for), ready for go (PR
  number, gate verdict line and the head the go is for), holds with the command that lifts them, and decisions. Below it come the
  project's token totals per task shape, model and phase (pick, plan, review, implementation, fix rounds, nudges)
  with cached input apart and a billing-weighted figure (cache creation 1.25, cache read 0.1, output 5). A usage
  reading that never came shows as `MISSING`, never as zero tokens. `GET /api/v1/snapshot` carries the same as `tokens`.
- `fanin doctor` checks config, store (its `store-events` row shows the database size, free pages, WAL, rows per big table and the events of the last hour
  per type, so a runaway writer shows up there), herdr, the forge login and the `fanin/review` branch protection per project,
  and the systemd unit. It adds a `remote-host` row per remote worker host and, per host a `loop: fanin` project lists, the health rows `host-ssh` (a BatchMode ssh call answers), `host-hc` (hc knows the host and does not list it offline), `host-fanin` (`fanin_path` runs and is the build of the `fanin` that runs doctor (fanind's own); another build fails and names the install fix), `host-tools` (`git` and `claude` on the ssh PATH), `host-clone` (per project: its path on the host is a clone with `refs/remotes/origin/<base>`), `host-tunnel` (the reverse tunnel answers the host's probe) and `host-disk` (the `workdir` has 5 GiB free). When ssh fails, `host-fanin`, `host-tools`, `host-clone`, `host-tunnel` and `host-disk` show `skip` and name `host-ssh`. It also adds a `host-toolchain` row per project and
  host (the project's `host_check`; `skip` without one) and a `host-label` row per host that states labels (a warning
  when a stated `docker` or `browser` does not work). The `gh` checks get the forge's `token_env` value as `GH_TOKEN` and nothing else from your shell; with that variable unset `forge-auth` warns by its name and `gh` uses its own login. Per project it also checks that the picker, worker and reviewer model exist for their
  runtime (`models`; an opencode reviewer must be listed by `opencode models`) and, once the project has a
  `render` review check, that the reviewer takes image input (`review-image`; only `review_kind: claude`
  qualifies). A project on `worker_runtime: hc` gets an `hc` row: hc 0.1.22 or newer, and a host hc knows
  (`hc machine ls`); a project with several hosts gets one `hc` row per host. It resolves `hc`, `gh`, `git` and `claude` with the PATH of the fanind unit
  (`systemctl show fanind -p Environment`), not your shell's, one `daemon-path` row each; a tool missing there
  fails with the directory to add to the unit's path (`skip` when the unit sets no PATH). The `unit-tmp` row fails when the unit has a
  private `/tmp`, which hides the [runs' temp directories](#temp-directories-of-runs) from the workers. A project whose workflows
  have jobs without `timeout-minutes` gets a `job-timeouts` row with status `warn` naming them; set one per job so
  a hung job fails instead of keeping the gate pending. A local GitHub project whose repo has `.github/workflows`
  gets a `token-scope` row that fails when the token's `X-OAuth-Scopes` lack `workflow` (GitHub refuses to merge a
  PR that changes a workflow file without it); refresh it with `gh auth refresh -s workflow`. A token that reports no
  scopes is `skip`. At gate start the owner gets one note when a PR changes `.github/workflows/` and the token lacks
  the scope. A merge refused for it asks the owner and recommends `mark done` after merging the PR yourself, never
  `cancel`. It prints a table and exits 1 when any row says `FAIL`. A `skip` row is a check that cannot
  run on this host. No token is printed.
- Every log line about a task carries `project`, `task_id` and `run_id`.

## Lessons memory

Each project keeps a short memory of what its workers learned the hard way, so the next worker does not repeat it.
It runs by itself; you can look at it and remove an entry, but never have to.

- **Where lessons come from.** Every fix nudge asks the worker, after the fix, to add or update a `## Lessons` section
  in its PR description: one entry per fix round, at most 3, with `cause:` (a red-cause key such as `lint` or
  `coverage`), `rule:` (one imperative sentence that would have prevented the red), `check:` (a command or lint rule
  that catches it, or `none`) and optionally `why:`, `trigger:` (the check message that shows the lesson applies),
  `bad:` and `good:` (a short wrong and right example, at most 3 lines each). Each field is one line of at most 300
  characters.
- **What fanind keeps.** When the PR merges, fanind reads the section and stores each well-formed entry with its task,
  PR, merge time and a hit count. A PR without the section merges exactly as before. A malformed entry (an unknown
  cause or field, a missing rule or check, a field that is too long, a fourth entry) is dropped and counted. Every
  field is redacted, and an entry that tells a worker to ignore rules, change permissions, push, fetch a URL, touch
  secrets or loosen tests, coverage, lint, CI or guards is rejected and counted. An entry whose rule says the same as
  a kept one of the same cause adds a hit to it instead. Past `lessons.memory_chars`
  ([configuration](configuration.md), default 1500) the entry with the fewest hits, then the oldest, is dropped.
- **Where workers see it.** Every new PR worker and every fix nudge gets the memory as one section right after the
  recent red causes, most-hit first, with the line: before pushing, check your diff against these lessons; when a
  check message matches a lesson's trigger, apply its good example.
- **Looking at it.** `fanin lessons` (also `fanin stats lessons`; `--project P` for one project) prints each
  project's entries with id, cause, rule, every field, hits, PR, task and merge date, and the counts of added,
  strengthened, malformed, rejected and evicted lessons. The Stats view shows the same in its Lessons memory card;
  `GET /api/v1/stats/lessons` answers it as JSON.
- **Removing an entry.** `fanin lessons rm <project> <id>` removes one entry at once; the next worker prompt goes
  without it. A later PR may teach it again.

## Database size

fanind measures the database every minute and lists `fanin_db_bytes`, `fanin_db_wal_bytes`, `fanin_db_free_bytes`
and `fanin_db_rows{table}` in `/metrics`. When the file, the WAL or the growth per day passes its `store_budget`,
you get one notice (again at most once a day) and `GET /api/v1/health` answers `degraded` with the number. What to do:

1. Run `fanin doctor`: its `store-events` row prints the file, free pages, WAL, rows per big table (and bytes per
   table where the build allows) and the events of the last hour per type. The table or event type that dominates
   is the writer to look for; a type far above the others usually comes with an `event-rate` notice.
2. A big WAL with a normal file means a long-running reader that keeps the WAL from being checkpointed: find and stop it (an open `sqlite3`
   shell or a stuck backup), or restart `fanind`. Free pages in the file are given back by the daily pass ([Storage maintenance](#storage-maintenance)).
3. Fix the writer, then see the number fall back under the budget; health turns `ok` at the next sample. If the
   data is simply bigger now, raise `store_budget` and restart `fanind`.

## Metrics facts

fanind derives one `task_facts` row per task and one `run_facts` row per run from the event log and the token
ledger (cycle times, nudges, questions, reviews, red gates, tokens and their USD equivalent, zero-touch). The facts
hold nothing the log does not: after committed transitions (at most once every 10 seconds) fanind re-derives the
tasks they touched, on a read snapshot so the scheduler never waits for it, and a
watermark (`stats_state.last_seq`) records the last event they include. A new facts version, and every database
before this feature, is rebuilt at the next start; old events without typed attributes are read from their text and
marked `legacy`. `fanin stats rebuild` re-derives every fact on demand, for example after fixing the ledger. It is
safe at any time and changes nothing but the fact tables. fanind also records each host's slots (the `max_parallel`
of its projects) as a `capacity_changed` event at start and after each config reload; from these events and the
runs it derives busy and available slot-seconds per hour and host (`slot_hourly`). From the facts it keeps hourly sums (`stats_hourly`: finished tasks, zero-touch, nudges, questions, red gates, tokens, slot-seconds).
Retention: facts 400 days, hourly sums 90 days, then one row per day (`stats_daily`) without limit; the fold happens by
itself once per day. Event pruning, once enabled, never deletes an event the stats layer has not consumed.
The owner reads the numbers through `GET /api/v1/stats/summary`, `series`, `breakdown` and `tasks` with
`range=today|1h|12h|24h|2d|7d|30d` (rolling windows ending now, UTC). `GET /api/v1/stats/health` shows whether the
facts are behind the event log, out of date or missing prices; `fanin stats rebuild` fixes stale facts.
`GET /api/v1/stats/view` answers what the `#stats` page shows (summary, health and its breakdowns) in one read.
fanind keeps the rows of its last stats read until the next write, so a repeated read answers in milliseconds. `fanin stats report [--range 7d] [--project p]` prints the same numbers as a
report: every metric with its previous value, change, target and status (tokens with their USD list-price
equivalent), merges per project, tokens per model and the data gaps.
Each owner workaround (hold add, lift or fix, task resume, cancel with a replacement, scope --add, expedite, an answer
that is not the recommended option) is logged as an `owner_intervened` event with a kind key; the metric
`owner_interventions` counts them, and `fanin stats breakdown --by kind` (or `--by project`) shows how often each
workaround was needed. Answers and steps by fanin itself are not counted.
`touch_free_ratio` is the share of merged tasks nobody but fanin touched: a touch is an answer, go, resume, retry,
release, mark-done, scope widening, edit or workaround by anyone who is not fanin (owner key, confirmed action, queue
key or signed-in person); events within 15 s are one touch. Steering is not a touch: priority, move and expedite at
any time, and, before the task's first run, a task edit, a scope widening or a hold added, lifted or changed. The
measure has a default target of at least 40 % (`stats.targets.touch_free_ratio`).
`owner_touches` counts the touches: `fanin stats breakdown --metric owner_touches --by cause|kind|project`.
To tune what fanin decides by itself, `auto_answers` counts the questions it answered with its own
recommendation, `auto_refusals` the questions it left to you (not the scope questions its widening rules
refused), and `owner_wait` is the mean time a real question waited for you. All three break down by `project`
and by `class`, the autopilot class of the stop, and `auto_refusals` also by the `limit` that was hit: `fanin
stats breakdown --metric auto_refusals --by class|limit`. Under `by limit`, `none` is a refusal that hit no
limit. Events from before this version count under `other`. The numbers come from the event log, so pruned
events drop out of them.
To tune model choice, `tokens_per_merge`, `first_review_ready_ratio` and `runs_per_merge` break down by worker model
and by task size class (`fanin stats breakdown --metric runs_per_merge --by model|size [--project p]`, the Stats view's
Routing card). Tokens count for the model of the run that used them, review and
arbiter tokens of that run included (they count for the worker's model, not the reviewer's); first review and runs count for the model the task
started on.
How often the owner follows the arbiter (duty 10: switching it from `recommend` to `decide` waits on this) shows in the
Stats view's Arbiter card and per project through `arbiter_rulings` (questions raised from an arbiter ruling),
`arbiter_answered`, `arbiter_agreed` and `arbiter_agreement` (agreed over answered): `fanin stats breakdown --metric
arbiter_agreement`. Only the owner's own answers count; fanin never switches the arbiter setting from these numbers.
Whether stacking a dependant on its parent's branch would pay shows in the overlap windows of the after-edges:
`fanin stats after-windows [--project p] [--since 14d]` (or `GET /api/v1/stats/after-windows`, `project` and `since`
as whole days or hours, default 14d). It is read from the event log and the tasks' `after` lists; nothing is stored.
For every edge whose parent merged after the child existed, it prints the seconds from the parent's first green gate
verdict to its merge (the window), whether the parent's head changed after that verdict (a new run, a red verdict or a
new review), and whether the project had another ready task or a free PR lane in the window (a PR lane is free while
fewer tasks than `max_active_prs` run or gate). Per project it sums the gross window, the part not covered by other
ready work, and both again over the parents whose head did not change. A parent merged outside fanin, or merged
with no green verdict, is listed without a window and left out of the sums; a multi-parent child has one row per
parent. Events older than 30 days before `--since` are not read, and pruned events leave their edges out. An event
row fanind cannot read fails the report; it never counts as zero.
Details: `docs/dev/spec/stats.md`.

### Learning from recurring reds

A project with `learn.allowed_paths` learns from its own red gate verdicts. When one cause (`lint`, `test`, `coverage`,
`review`, ...; never `infra` or `other`) is red in `learn.threshold` different tasks (default 10) within
`lessons.window`, fanind queues one task `learn: prevent recurring <cause> reds` with label `learn` and priority `high`.
Several reds of one task count once, and learn and curate tasks count nowhere. Owner workarounds (`hold_add`,
`task_resume`, ...) are counted the same way. With several causes over the threshold, the one hitting the most tasks goes
first. Its text carries the cause, the number of tasks and the
newest verdict texts as fenced data, and asks for the smallest durable prevention: a check before prose, never a
loosened guard, workflow, coverage ratchet or branch protection. Such a finding comes back to you as a `blocked` report;
everything else merges through the normal gate and review without you. The learn PR's body must end with a
`## Learned` section (cause, evidence, what now prevents it, `Expected effect: <cause> hits fewer than <n> tasks per
window`) and the trailer `Learned-Cause: <cause>`; the gate holds the PR red until it has them, so the merge commit
names the cause. `fanin stats learn` (or `GET /api/v1/stats/learn`, the Stats view's Learning card) lists each learn
task with the reds of its cause counted when it was queued, the reds since the merge and a verdict. With `learn.enabled: true` and no
`allowed_paths` the task waits in the backlog and one question names the missing key; set it and the next red of the
cause queues the task. Details: `docs/dev/spec/learn.md`.

Limits keep learning small: `learn.max_open` (default 1) open learn tasks, `learn.max_per_week` (3) new ones in 7 days
and `learn.max_tokens_per_week` (20000000) billable tokens in 7 days, curate tasks included. A breaker stops it when the
last two learn fixes failed, were canceled or did not help: nothing is queued for 4 windows and you get one note. A learn
task passes neither the parked ceiling nor a full host. The keys are in [configuration](configuration.md).

A learn fix is judged once a full `lessons.window` has passed since its merge and at least `learn.min_tasks` tasks ran
in the project since (default 5): the cause's reds per task before and after are compared. The verdict is `effective`
(the rate fell by at least `learn.min_drop`, default 50 percent), `ineffective`, or `inconclusive` (too few tasks; judged
again a window later, at most 3 times). An `ineffective` fix queues one follow-up learn task for the same cause that
names the first fix and asks for a mechanical check instead, or for the rule that did not help to be removed. While
a cap is reached the fix is judged again later; while the breaker is open the verdict is recorded and no follow-up is
queued. If the
follow-up is `ineffective` as well, fanind queues one task that reverts both fixes' instruction changes and keeps only
mechanical checks, and sends you a note, and another once fanind merged it; no limit refuses it, and it asks no question. Entries of the project's lessons memory are judged the
same way, and an entry whose cause did not drop is removed from the memory, with the reason in the log. All of these
tasks pass the normal gate, review and merge like any learn task.

`fanin stats learn` also lists the check tasks of review rules (cause `review:<rule>`, kind `check` or `follow_up`);
they are judged as [configuration](configuration.md) says under Lessons, need no `## Learned` section and are no part
of a curate task.

Learned rules pile up, so fanind keeps them short with a curate task (`learn: curate the learned project
instructions`, labels `learn` and `curate`). It is queued once `learn.curate_after` learn tasks (default 5) merged since
the last curate task, or once the instruction and skill files under `learn.allowed_paths` exceed
`learn.instruction_budget` characters and a learn task merged since; never two at once. Its text lists those merges
(cause, merge commit, verdict) and the lessons memory. The worker merges duplicate rules, replaces prose by checks where
it can, and removes a learned rule only when a check now enforces it or its learn task was `ineffective`; lines no learn
task added stay untouched. The PR body lists each removed rule under `## Removed rules` and each memory entry it
folded under `## Folded lessons`; fanind drops those entries after the merge. It merges on green like any learn task.

`fanin stats causes [--range 7d] [--project p]` (or `GET /api/v1/stats/causes`) says which costs recur and whether
they moved:

```
gated tasks 50, before 40; answers counted since 2026-11-20 09:30
Key              Tasks  Per 100  Before  Per 100  Status
red:lint         20     40.0     10      25.0     regressed
red:test         5      10.0     12      30.0     improved
owner:hold_lift  1      2.0      0       0.0      steady
```

A key is a red cause (`red:`), an owner workaround (`owner:`) or an answer to an owner question (`answer:<question
kind>:<option>`, `text` for a free-text answer). `Tasks` counts the distinct tasks with that cost in the window, `Per
100` the same per 100 tasks that got a gate verdict; `Before` and its rate are the window of the same length before.
`regressed` and `improved` mean the rate moved by more than the `stats.regression` limit (20 percent); a key new in
this window stays `steady`, so read the two rates. `too_little_data` means a window has fewer than 20 gated tasks or
reaches back before the recorded history (for answers: before answers were counted). Archived tasks stay counted;
learn tasks count nowhere. The
weekly report (`fanin stats report`) ends with the first five rows.

## Worktrees and logs

fanind records every worktree, review worktree, pane, local branch and run directory it creates, before it creates
it, and its reaper is the only thing that removes them: after a merge, after a restart and in each reconcile pass.
There is no separate sweep.

Each reconcile pass (every minute) removes those of a `done` or `canceled` task, run directories after 7
days, and the panes and review worktrees of a `failed` task or of an ended run that is not the task's latest. A
worktree with uncommitted files stays: the task's feed shows one `resource_kept` event with its path; commit or clean
the files and a later pass removes it. A removal that fails is logged as a warning once, until its error changes, and tried
again after a minute, then after twice as long each time, up to an hour; `fanin sweep --now` tries it at once. The metric
`fanin_resources_open{kind}` counts the resources still open per kind; a count that only grows points at a removal
that keeps failing.

On a [remote worker host](install.md#remote-worker-hosts) the same rules hold. While the host is not `up`, nothing there
is removed or reported; the resource shows `unreachable` in `fanin sweep` and goes in the first pass after the host is
back.

The same pass deletes `wip/<task>` branches on the forge: those of a `done`, `canceled`, superseded or finally
`failed` task (no automatic resume pending) with no live run and no open PR, including branches left from earlier
versions. This also removes the work fanind saved for a task you cancel without a replacement. To keep it, name a replacement
in that same cancel (`fanin task cancel --replacement`): a task that is queued, has not run yet and names no `--branch`
continues the saved branch, and one that names the canceled run's own branch gets the work pushed there. For a branch
left by an earlier version, open a PR from it before you upgrade. Branches of `paused` or `needs_owner` tasks and of task ids fanin does
not know stay. The feed shows one `wip_branch_deleted` event per branch; a failed delete shows as a `resource_kept`
event and is retried with the same growing pause.

`fanin --config DIR sweep` lists the resources the reaper could not remove, with the error it kept (`dirty` for
uncommitted files, `unreachable` for a worker host that is not `up`); it deletes nothing and prints `nothing is stuck` when no resource carries an error. `fanin sweep
--now` (with `$FANIN_URL` and the owner token, like `fanin drain`) asks fanind for one reaper pass instead of
waiting for the next minute; it also tries the removals that failed before and wait for their next try. A worktree that existed before the resource table has no row and stays; list it with
`worktrees`.

`fanin --config DIR worktrees [PROJECT...]` lists every linked worktree with its path, branch, task state (`orphan`
when no task owns it) and whether its HEAD is pushed. It deletes nothing. Use it to review an old backlog, then
remove trees by hand with `git worktree remove`.

## Temp directories of runs

Each run of a Claude worker has one temp directory, `/tmp/fanin-run-<uid>/<run id>`, where `<uid>` is the user fanind
runs as. The worker, its reviews and its verify runs get it as `TMPDIR`, so their temp files and the session's scratchpad
land there. When `TMPDIR` is set for fanind, that directory takes the place of `/tmp`. An opencode worker runs as
another user and keeps the host's temp directory.

fanind deletes the directory with all its content once the run has ended for good: its worker is closed, no review or
verify of the task runs, and the task is `done`, `canceled` or `failed` or a newer run replaced this one. A paused run keeps its
directory. At its start and once a day fanind also deletes every run directory there whose run has ended **or is not
in its store**; age plays no role. Keep nothing in `fanin-run-<uid>` that you still need. A symlink, a file, a name that is no
run ID and another user's directory are left alone and logged once. A failed removal is logged with its path and tried
again by the next sweep.

**A second fanind of the same user on one host** (a test instance, a second config) needs its own `TMPDIR`: it does not
know the runs of the first one and would delete their directories while they work. Start it with, for example,
`TMPDIR=/var/tmp/fanin-test`, a directory that exists. As a systemd unit it needs `Environment=TMPDIR=...` and the same path in
`ReadWritePaths=`, because `ProtectSystem=strict` leaves everything else read-only.

The herdr or hc server must see the same directory, so fanind's unit must not set `PrivateTmp=true` (see
[Install](install.md#enable-the-unit)).

## The CLI never migrates the database

Only `fanind` migrates the database. A `fanin` command that reads it directly (such as `worktrees`) opens it
read-only and refuses a schema that is not the one its own build expects:
`store: schema version mismatch: database schema is version N, this build needs M`.

- Older schema (`start fanind once to migrate`): the CLI is newer than the running `fanind`. Upgrade and restart
  `fanind`; it migrates on start.
- Newer schema (`upgrade fanin and fanind together`): the CLI is older than the database. Upgrade `fanin`.

Install `fanin` and `fanind` from the same build, so a rollback of the binaries never meets a schema it refuses.

## Storage maintenance

The daily retention pass of `fanind` ends by truncating the `-wal` file and, in a database with `auto_vacuum =
INCREMENTAL`, giving up to 2000 freed pages back to the file system per pass. It logs one line `sched: storage
maintained` with `wal_before`, `wal_after` and `pages_freed`. A reader that holds the WAL makes it log
`sched: wal checkpoint busy, retrying` and run again after an hour.

A database created by an older build has `auto_vacuum` mode 0 (see the `store-events` row of `fanin doctor`): freed pages
stay in the file. `fanind` compacts such a file once when it starts; no manual `VACUUM` is needed. It logs one of:

- `store: compacted` with `bytes_before`, `bytes_after` and `seconds`: done, later starts skip it.
- `store: compaction skipped` with `need` and `free`: free that much disk space in `dir`, then restart `fanind`.
- `store: compaction failed` with the `error`: fanind runs on with the file as it was; fix the cause, then restart.

**First start after this upgrade.** Once, `fanind` backs up the database, removes repeated `queue_waiting` events and
compacts the file before it answers: about 20 seconds per million event rows, with free disk space of about three times
the database file. Give `scripts/upgrade.sh` a `--timeout` above that time (its default is 60 seconds), or it rolls back
during the first start. With the shipped `WatchdogSec=180s`, start a store above roughly 8 million event rows once with
the watchdog raised. The migration and the compaction run only in `fanind`: the `fanin doctor` that `upgrade.sh` runs
before the restart opens the store read-only and shows the pending migration as a `warn` row.

## Backup and restore

The store is one SQLite file in WAL mode. Never copy it with `cp` while `fanind` runs: the copy can miss the
`-wal` file and be inconsistent. Take a backup with the CLI instead; it is safe while `fanind` runs:

```sh
fanin --config /etc/fanin backup                       # /var/lib/fanin/backups/fanin-<UTC time>.db
fanin --config /etc/fanin backup --dir /srv/b --keep 30
```

- `fanin backup` opens the store read-only, writes a consistent copy with `VACUUM INTO`, checks it with
  `PRAGMA integrity_check` and only then renames it to `fanin-<UTC time>.db` (for example
  `fanin-20261205T030405Z.db`). A failed backup leaves no file.
- `--dir` defaults to `backups/` next to the store file. `--keep N` (default 7, at least 1) then deletes all but
  the newest N `fanin-<UTC time>.db` files in that directory; other files there are left alone.
- The backup holds the store only. A run's pane tail is the file `tail.txt` in its run directory
  (`runs/<run id>/` next to the store), not a database row, so tails are not part of a backup; a restored store
  shows a run without its file as an empty tail. fanind reads these files itself for the task view and the
  handover, so the API and the run directories must be on the same host.
- Finished tasks older than `archive_after` (default 14 days) live in `archive/` next to the store file
  (`<project>-<YYYY-MM>.jsonl.gz`, see [Configuration](configuration.md)), not in the database. After the store copy
  `fanin backup` copies every archive file into `archive/` of the backup directory; an archive file only ever grows,
  so that one copy serves every kept store backup. `fanin archive verify` re-reads every archive file, prints its
  size, tasks and rows per table and fails on an unreadable file or an archived task its file lacks; `fanin doctor`
  shows the archive in its `store-archive` row. A task page that answers "the store could not be read" naming an
  archive file means that file is damaged: restore it from `archive/` of a backup.
- `fanin-backup.timer` runs it daily, and after a missed run at the next boot (`Persistent=true`); see
  [Install](install.md#enable-the-unit). Copy the backups off the host yourself if you need that.
- Before `fanind` applies pending migrations it writes `<store>.pre-<from>-to-<to>.bak` next to the store (for
  example `fanin.db.pre-41-to-42.bak`). If that backup fails, no migration runs and `fanind` does not start. Before it
  writes the backup, `fanind` checks that the directory has free space for the database plus 64 MiB; with less, it
  stops with `store: migration failed` naming both sizes: free disk space and start again. After a migration
  `fanind` keeps the newest two `pre-N-to-M.bak` files and deletes older ones (it logs each deletion); other files are
  never touched. `fanin doctor` lists them in its `store-backups` row with their total size.
- On every start `fanind` runs `PRAGMA quick_check`. A damaged file stops the start with
  `store: corrupt data: <file>: ...; stop fanind and restore a backup, see
  docs/user/operation.md#backup-and-restore`.

Restore a backup (a `fanin-*.db` or a `.pre-*.bak`):

```sh
sudo systemctl stop fanind
sudo -u fanin cp /var/lib/fanin/backups/fanin-20261205T030405Z.db /var/lib/fanin/fanin.db
sudo rm -f /var/lib/fanin/fanin.db-wal /var/lib/fanin/fanin.db-shm
sudo systemctl start fanind
```

Remove the `-wal` and `-shm` files: they belong to the replaced database, and SQLite would apply the old WAL to the
restored file. Everything written after the backup's time is lost. A `.pre-*.bak` holds the older schema, so restore it only together with the `fanind` build that
matches it.

To restore the archive, copy the files from `archive/` of the backup directory back into `archive/` next to the
store, then run `fanin archive verify`. A store older than the archive is fine: its tasks are live again and the
next archive pass writes their lines again.

## What an ended run keeps of its pane

While a run lives, fanind stores the worker's last pane output in full. When the run ends, it keeps only the last 40
non-blank lines (the same lines a handover carries), and the task view marks that tail with `tail_truncated`. The
first start after an upgrade trims the tails of runs that ended over a day ago. The run directory keeps no
transcript of the pane (it holds `mcp.json`, results and review files, and is removed after 7 days), so the screens
before those last lines are gone for a post-mortem; the worker's own Claude Code session log stays where Claude Code
wrote it. The `hint` of a run is capped at 8 KiB when it is stored.
