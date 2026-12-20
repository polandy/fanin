# ADR-0025: Event retention

Status: accepted

## Context

The event log is append-only. `Store.PruneEvents` existed, was tested and clamped to the stats watermark (SF-17), but
nothing called it. The store spec said "rows are small, so one file holds years". One runaway writer disproved that
margin, and at normal load the log still gains about 7 000 rows a day, each with three index entries.

What the log is still for once a task's facts are final:

- **Audit**: who did what to a task and when. People read it on the task page, in `fanin task events` and in
  `GET /api/v1/tasks/{id}` and its event page.
- **Stats**: `UpdateStats` derives `task_facts`, `run_facts`, `slot_spans` and the rollups from the events up to the
  watermark. Once a task is past the watermark and finished, its facts are complete and the rollups read the facts,
  not the events.
- **The per-project Markdown log** (`internal/render`): it shows open tasks, holds and the owner decisions of the
  last 7 days. It lists no task events, so pruning changes nothing there.
- **Decisions**: the scheduler, owner and arbiter packages decide on state rows (`task_loop`, `runs` facts), and
  the guard OA-93 stops new event reads in decisions. The files still on its shrinking list read the events of
  live tasks only, and the prune never touches a live task.

## Decision

A daily pass prunes the events of finished tasks and old daemon events. `Store.PruneEvents` stays the only path that
deletes events (SF-17), besides the later archive pass of [ADR-0022](0022-archive-finished-tasks.md), which deletes
a whole task's rows only after a verified archive write.

- **Window.** A `done` or `canceled` task loses its events once it finished more than `event_retention` ago
  (config, default 90 days, `model.DefaultEventRetention`; `0s` turns the pass off). Events without a task go after
  the shorter of `event_retention` and 30 days (`model.DaemonEventRetention`).
- **A task goes whole or not at all.** The batch takes a task only when its current state is terminal (a `failed`
  task can be requeued, so it stays), its facts say it finished before the window, and every one of its events lies
  at or below the stats watermark and before the window. A task with a late event inside the window waits until
  that event ages out. In the same transaction it writes a `pruned_tasks` row: the number of events pruned, the
  newest pruned seq and when.
- **Kept forever:** `capacity_changed` (the slot hours carry a host's slots forward from it), and the newest daemon
  event of each project and type, since `Store.LastProjectEvent` readers need it. Self-deploy, for example, compares
  the newest `merged` with the newest `deploy_*` event. If it lost the deploy events while the merge was still in
  the log, it would deploy again.
- **Facts are final.** A pruned task's `task_facts`, `run_facts` and `slot_spans` are never derived again: a
  rebuild, a `FactsVersion` bump and a later ledger mark (`stats_dirty`) all keep the stored rows. A `FactsVersion`
  bump therefore improves only the tasks whose events are still in the log. While the stored facts version differs
  from `model.FactsVersion`, nothing is pruned, so a pending rebuild still sees every event.
- **Batches.** One `PruneEvents` call is one transaction of at most `store.EventPruneTasks` (100) tasks and
  `store.EventPruneDaemon` (5 000) daemon events. The pass calls it until a batch is not full and logs
  `sched: events pruned` with the counts. A failed batch rolls back whole: no task is left half pruned. The pass logs
  `sched: event retention failed` and runs again after `sched.RetentionRetry`.
- **Readers say so.** `GET /api/v1/tasks/{id}` and its JSON event page carry `events_pruned`, `fanin task events`
  prints `older events pruned: N`, and the task page shows "Older events pruned (N)". Past the window, a task's
  history is its task row, runs, questions and `task_facts`.

## Consequences

- The log stops growing without bound: in steady state it holds about 90 days of task events.
- Readers that count events over all time now count the retained window: the `review_result` and question-wait
  series of `/metrics` (Prometheus reads the drop as a counter reset), `FindingCounts` (QL-15) and the milestone
  retro of a milestone whose tasks finished long before. Moving them onto facts is follow-up work. None of them
  steers a decision.
- A task requeued after pruning is not possible, since only terminal tasks are pruned. If a row is still edited back
  by hand, its old facts stay and its new events show after the notice.
- [ADR-0022](0022-archive-finished-tasks.md) (archive) is a separate decision: it moves whole tasks out of
  the live file. This ADR only thins the event log.
