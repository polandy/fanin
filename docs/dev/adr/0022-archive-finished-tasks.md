# ADR-0022: Archive finished tasks out of the live store

Status: proposed

## Context

fanind keeps every finished task with all its events, runs and timers in `fanin.db`
([`spec/store.md`](../spec/store.md#retention): "never deleted or rewritten"). The file only grows, `VACUUM INTO`
backups and the migration backup copy all of it, and the snapshot and scheduler passes scan tasks, runs and events
that no decision reads any more. Retention ([`spec/store.md`](../spec/store.md#retention): telemetry, CI detail,
`PruneEvents` below the stats watermark) and the cleanup tasks trim parts, not the task itself. The Retention section
already names this step: archiving needs its own ADR and an explicit, owner-visible mechanism.

Constraints already decided:

- The event log is the audit trail that status, overview and the per-project log render from, and
  `GET /api/v1/tasks/{id}` serves a task in any state so a link to a done task keeps working (UI-10).
- Statistics read derived rows (`task_facts`, `run_facts`, `stats_*`), not the raw log, once the stats watermark
  passed a task ([`spec/stats.md`](../spec/stats.md)). Archiving must not change a statistic.
- A task's `after_ids` name other tasks; a done predecessor satisfies the wait, a canceled one makes it dead
  (`internal/api/board.go`: `openWaits`, `deadWaits`).
- WAL gives atomic commits per database file, not across two files.
- Task states: `done` and `canceled` are terminal. `failed` can be requeued or canceled (`internal/model/transition.go`).

## Options

- **A. Separate SQLite file (`fanin-archive.db`).** The live file shrinks for real; backup, `quick_check` and
  migration backups of the live file get cheaper; the archive is written rarely and can be backed up on its own.
  Costs: no atomic move across two files, a second schema to migrate, and a read path that must reach two files.
- **B. Archive tables in the same file.** One transaction moves a task, one backup covers both. But the file does
  not shrink (freed pages stay or need `incremental_vacuum`), the write lock and WAL stay shared, and `VACUUM INTO`
  still copies everything. It fixes the scans, not the size.
- **C. Delete the old rows, keep only facts and a tombstone.** Smallest and simplest. It loses the audit trail and
  the task detail page for good, against UI-10 and the Retention text.
- **D. Export each task to a JSON file under a directory.** Cheap to write and to back up with `rsync`. No query,
  no listing and no filter across tasks, and a second reader format to maintain.

## Decision

Option A: a second SQLite file next to the live one, `fanin-archive.db` (same directory, same WAL pragmas), holding
the full rows of archived tasks. The live store keeps a tombstone.

**Who qualifies.** A task in state `done` or `canceled`, whose last state change is older than
`archive_after` (default `168h`, 7 days; `0` or absent keeps the default, a new key `archive: false` turns archiving
off), and which nothing live still points at:

- no active hold, open question, lease or armed timer of the task;
- the stats watermark is at or past the task's last event (its facts are final), and its `task_loop` row holds no loop state (`has_loop = 0`);
- no `queued`/`paused`/`backlog` task names it in `after_ids` unresolved (a satisfied wait is fine, the tombstone
  answers it);
- the project is not mid-merge for it (project lock not held for the task).

`failed` stays live: it can be requeued. A `failed` or `canceled` task with `superseded_by` follows the same rule as
`canceled`. The grace period is the owner's window to reopen or inspect a task without any archive read.

**What moves.** Per task: its `tasks` row, `runs`, `run_progress`, `events`, `owner_questions`, `holds` (lifted),
`task_edits`, `task_files`, `task_attachments`, `verify_runs`, `run_transcript`, `decisions`, `plans`,
`blocker_ledgers` and `formal_results`. The facts-only `task_loop` row (`has_loop = 0`) is moved with them and
deleted from the live file with the tombstone. Rows
that are project-scoped aggregates or that stats, learn, CI and explore read stay live: `explore_*`, `task_facts`,
`run_facts`, `stats_*`, `ci_*`, `learn_*`, `milestones`, `token_usage`/`telemetry*`, `suspect_*`.

**What stays live: the tombstone.** A new table `task_tombstones(id PK, project, title, state, pr, merge_commit,
superseded_by, after_ids, finished_at, archived_at, archive_file)`, written in the same live transaction that
deletes the task's rows. `id` is never reused: task creation checks the tombstone. The tombstone is the only thing
a dependency check, a `fanin task` listing or the board needs; it is a few hundred bytes per task.

**Move protocol (crash-safe without a cross-file transaction).** Per task, in order:

1. Read the task's rows in one live read transaction.
2. In one archive-file transaction, upsert every row (keyed by the live primary keys, so a repeat is a no-op) and
   record `archived_task(id, copied_at, event_count, run_count)`.
3. Verify: re-read the counts from the archive and compare with step 1. A mismatch aborts, leaves the live rows and
   logs `archive: copy mismatch` with `task_id`.
4. In one live `Transition`: re-check the qualification (the task may have been reopened since step 1, then
   abort), insert the tombstone and delete the task's rows, and append one `task_archived` project event.

A crash after 2 leaves a harmless duplicate that the next pass overwrites. A crash after 4 is complete. The live
rows are the authority until the tombstone exists. The pass runs in the daily retention pass, after `PruneEvents`,
outside any scheduler step, with a batch cap (`ArchiveBatch`, 200 tasks) so the write lock stays short, and ends
with the existing `Store.Maintain`. The pass logs `archived`, `bytes_live_before/after` with `project`.

**Reads (read-only).** Reads go live first, then the tombstone, then the archive:

- `Store.Task(id)`, the task detail read (`GET /api/v1/tasks/{id}`) and `fanin task show` open the archive file
  read-only (`mode=ro`, a lazy second pool, never ATTACHed to the write connection) when the tombstone exists, and
  answer the same `wire.TaskDetail`, with `archived: true` and `archived_at`. An unreadable or missing archive file
  is a 500 `internal` naming the file and the restore doc, never a 404 and never a partial task (fail closed).
- Lists (snapshot, board, `fanin ls`, search by default) show the tombstone fields only, as done/canceled cards.
  `fanin ls --archived` and `?archived=1` read the tombstones; no list scans the archive.
- Event feed and SSE read the live log only: an archived task's events are not replayed after archiving, and the
  seqs stay as gaps like after migration 0046. The per-task `/events` page for an archived task reads the archive.
- The web task page shows an "archived" badge and hides the actions (reopen, edit, retry): every write on an
  archived task is `ErrInvalid` with the fix named ("restore it first: `fanin archive restore <id>`").

**Dependencies.** Resolution reads the tombstone's `state`: `done` satisfies the wait, `canceled` is a dead wait,
exactly as the live row does today, so no scheduler or board outcome changes. The qualification rule above keeps
an unresolved wait from ever pointing at a vanished row; `after_ids` of the tombstone's own task are kept for the
detail view. A plain id in `after_ids` that is neither live nor tombstoned stays the existing "unknown id" error.

**Restore.** `fanin archive restore <id>` (owner command, owner token) copies the task's rows from the archive back
into the live file in one `Transition`, deletes the tombstone and the archive copy marker, appends `task_restored`,
and sets `last state change` to now so the grace period starts over. Reopening an archived `done` or `canceled` task
by any other path is refused.

**Existing backlog.** Migration only adds `task_tombstones`, creates no archive file and moves nothing. The first
pass after the upgrade archives the backlog in batches of `ArchiveBatch` per retention pass; `fanin archive run
[--limit N] [--dry-run]` runs passes on demand (owner token) and `--dry-run` prints the count and the bytes it would
move. After the backlog is moved the owner runs the one-off `VACUUM` described in
[Storage maintenance](../../user/operation.md#storage-maintenance), once; `fanin doctor` shows the live file size, the
archive file size and the tombstone count.

**Backups and restore path.** `fanin backup` writes the live file as today and the archive file as
`fanin-archive-<UTC time>.db` next to it (one `VACUUM INTO` each, `integrity_check` on both), with the same `--keep`
rotation per name pattern. Archive backups are rarely different, so a backup copy is skipped when the archive's
`data_version` and `archived_task` max `copied_at` did not change since the last one. A restore needs both files of
one pair: restoring the live file alone leaves tombstones whose archive is missing, which `Open` reports as an
error naming the file and the missing ids (`ErrArchiveMissing`) and `fanind` starts without the archive reads (the
tasks answer 500, the rest runs, `doctor` is red). Restoring the live file from before an archive pass is safe: the
tasks are live again and the next pass re-copies them over the stale archive rows (step 2 is an upsert). Restoring
the archive alone is safe at any time. `Open` of the archive migrates it with its own pre-migration backup, like the live
file ([`spec/store.md`](../spec/store.md#migrations)).

## Consequences

- The live file stops growing with finished work: tasks, runs and events are bounded by the open tasks plus 7
  days. Snapshot, board and scheduler scans, `quick_check`, `VACUUM INTO` and the migration backup shrink with it.
- Statistics, the CI history and the lessons memory are unchanged: they read rows that stay live.
- Two files to back up and restore as a pair; the doc and `doctor` must say so. The archive grows without bound by
  design, but it is read rarely and is a plain SQLite file the owner can prune or move.
- A task read can now fail on an archive problem while the rest of the daemon runs. That is deliberate (fail
  closed) but needs the clear error above.
- The event log no longer holds an archived task's events, so anything that scans the log for old events (reports,
  the per-project Markdown log, a future audit) must read the archive or the facts. Revisit if such a reader appears.
- The Retention text of `spec/store.md` ("never deleted or rewritten") is replaced by this decision when the
  implementation lands.

## Follow-up tasks (not queued)

1. **Store: archive file and schema.** `internal/store` opens `fanin-archive.db` (pragmas, migrations with its own
   pre-migration backup, `ErrArchiveMissing`), migration `task_tombstones`, tombstone-aware task id check. Scenarios
   in a new area (store).
2. **Store: archive pass.** `Store.ArchiveTasks(ctx, before, limit)` with the qualification query, the copy,
   verify and delete protocol, crash-injection tests at each step, `task_archived` event; `archive_after` and
   `archive` config keys with schema and `docs/user/configuration.md`.
3. **Scheduler: run the pass.** Daily retention pass calls it after `PruneEvents`, batch cap, log line,
   dependency resolution through the tombstone (`openWaits`, `deadWaits`, `after_ids` checks on task add and edit).
4. **Reads: store and API.** Tombstone-first `Task` read, read-only archive pool, `archived` fields in
   `wire.TaskDetail`, the OpenAPI spec and the Go client, `?archived=1` lists, task events page from the archive,
   writes on an archived task refused.
5. **CLI and web UI.** `fanin ls --archived`, `fanin task show` for archived tasks, the "archived" badge and hidden
   actions on the task page, board cards from tombstones.
6. **Owner commands.** `fanin archive run [--dry-run]` and `fanin archive restore <id>` with their API routes,
   owner-token gate and scenarios.
7. **Backup and doctor.** `fanin backup` writes and rotates the archive copy, `fanin doctor` rows for sizes and
   tombstone count and a red row for a missing archive; `docs/user/operation.md` backup, restore and
   storage-maintenance sections, including the one-off `VACUUM` after the first backlog move.
8. **Spec and scenario sync.** Replace the Retention paragraph and the tables list of `spec/store.md`, add the
   archive section to `spec/api.md`, `spec/stats.md` (facts stay live) and `docs/dev/scenarios/`, and flip this ADR to
   `accepted`.
