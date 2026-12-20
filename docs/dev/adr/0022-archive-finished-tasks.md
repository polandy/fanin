# ADR-0022: Archive finished tasks out of the live store

Status: accepted

## Context

Every per-task table grows with the number of tasks ever run: tasks, runs, events, questions, decisions, plans, the
loop and gate rows, the token ledger and the facts. Even a lean schema costs about 12 MB per 1 000 tasks; at 100
tasks a day the live file grows by about 36 MB a month for rows that nothing but a history view reads. `VACUUM INTO`
backups, `quick_check` and the migration backup copy all of it, and the snapshot and scheduler scans read it.
[ADR-0025](0025-event-retention.md) thins the event log of old tasks; it does not move the task itself.

Constraints already decided:

- `GET /api/v1/tasks/{id}` serves a task in any state, so a link to a done task keeps working (UI-10).
- Statistics read derived rows (`task_facts`, `run_facts`, `slot_spans`, `stats_*`), not the raw log, once the stats
  watermark passed a task; facts of a task whose events are gone stay final (ADR-0025, [stats](../spec/stats.md)).
- A task's `after_ids` name other tasks; a done predecessor satisfies the wait, a canceled one is followed along its
  `superseded_by` chain (CH-17). Task ids are `<project>-<n>` from the project's task count.
- SQLite commits atomically per file, not across a database and a second file.
- `done` and `canceled` are terminal; `failed` can be requeued.

## Options

- **A. A second SQLite file (`fanin-archive.db`).** Queryable, but a second schema to migrate with its own
  pre-migration backups, a read pool, two files to restore as a pair, and still no atomic move across them.
- **B. Archive tables in the same file.** One transaction moves a task, but the file does not shrink and
  `VACUUM INTO` still copies everything. It fixes the scans, not the size.
- **C. Delete the rows, keep facts and a tombstone.** Smallest, but the task page is gone for good, against UI-10.
- **D. Compressed JSON lines per project and month.** One line per task with all its rows. No schema to migrate (a
  line is read back into the current schema), backed up by a file copy, cheap to verify. No cross-task query.

## Decision

Option D. The owner's task named this format, and a history read never needs a cross-task query.

**Hot window.** A task leaves the live store once it finished more than `archive_after` ago (config, default 336h,
14 days, `model.DefaultArchiveAfter`; `0s` turns archiving off, the key is live). It qualifies only when:

- its state is `done` or `canceled` (`failed` stays: it can be requeued);
- `task_facts.finished_at` is set and before the window, the stored facts version is current, and every event of
  the task lies at or below the stats watermark (its facts are final);
- it belongs to no milestone (the milestone views and retro read their tasks), and no learn task, lease, armed
  timer, open question, active hold (`fix_task`) or project lock names it.

**What stays hot forever.** The daily rollups and `stats_*`, `task_facts`, `run_facts` and `slot_spans` for the
stats window (`model.FactsRetention`), the token ledger `token_usage` (cost reports and `TokenTotals` sum it),
`verify_runs` (the project's verify history), `pruned_tasks`, `task_quality`, `fix_causes`, the CI, learn, suspect
and telemetry tables. A stats rebuild never needs archived rows: it derives only tasks that have events or a
`stats_dirty` mark, and `deriveTask` keeps the stored facts of a tombstoned task as it does for a pruned one.

**Tombstone.** `task_tombstones(id, project, title, state, pr, superseded_by, after_ids, created_at, finished_at,
archived_at, archive_file)` (migration 0107), written in the transaction that deletes the rows. Waits, chains and id
checks read it through `TaskRef`: the ready check, `ResolveAfter`, `DoneIDsOf` and the intake's wait check see an
archived task like its live row. `NextTaskID` counts tombstones, and a trigger refuses an insert of an archived id,
which `CreateTask` reports as `ErrInvalid`; ids are never reused.

**Archive format.** `archive/` beside the store file. One file per project and month the task finished (UTC):
`<project>-<YYYY-MM>.jsonl.gz`, gzip without name or time. One line per task, sorted by id:
`{"task", "project", "finished_at", "tables": {<table>: [<row>...]}}`, each row its column names and values;
integers and reals as JSON numbers, text as strings, bytes as `{"blob": <base64>}` and text that is not UTF-8 as
`{"raw_text": <base64>}`. The line holds the moved tables (`tasks`, `runs`, `run_progress`, `run_transcript`,
`run_phase`, `events`, `owner_questions`, `decisions`, `plans`, `task_edits`, `task_files`, `task_attachments`,
`blocker_ledgers`, `task_loop`, `task_gate`, `number_reservations`, `queue_wait`, `scope_self_widened`,
`budget_checks`) and copies of the ledger, verify run and prune mark rows, which stay live. Events are written by
name, as `events_v` shows them (`seq`, `type`, `project`, `task_id`, `run_id`, ...), never with the dictionary ids
and run numbers of the lean event row (SQ-45): those ids belong to one store file, so a line keeps its meaning in any
store, and putting it back maps the names onto that store's ids. Equal input gives equal bytes.

**Write, verify, delete.** The daily retention pass runs it after the event prune, in batches of
`store.ArchiveBatchTasks` (100), until a batch is not full:

1. Read the qualifying tasks' rows on one read snapshot.
2. For each file: read it (a corrupt file stops the batch and is never written over), replace the batch's tasks in
   it, write it atomically (`atomicfile`), read it back and compare every line byte for byte (`archive.ErrVerify`).
3. In one live transaction per batch: re-check each task's qualification and that its rows still encode to the
   archived line; then write its tombstone and delete its moved rows. A task that changed stays live (`changed`)
   and a later batch takes it again.

A write or verify failure deletes nothing. A crash between 2 and 3 leaves the task live, and the next pass writes
the same line again: the same bytes, no second line. `PruneEvents` (ADR-0025) and this pass are the only paths that
delete events.

**Reads.** `GET /api/v1/tasks/{id}`, and so `fanin task show` and the task page, read the live row first. For a
tombstone they load its archive line into a throwaway store (a fresh file in the temp directory, migrated per read, about
0.1 s, removed after) and run the same detail builder, so the answer is the same as before archiving. A missing or corrupt file,
or a file without the line, is a 500 naming the file, never a 404 and never an empty history. Lists (snapshot,
board, ended tasks, the task lists, metrics counts) show the live store only; an archived task is reached by id.
The event feed and SSE read the live log; an archived task's seqs stay as gaps.

**Operation.** `fanin archive verify` re-reads every file, prints its size, tasks and rows per table, and checks
that each tombstone's file holds its line; any problem fails it. `fanin doctor` shows a `store-archive` row with the
archived task count, the files and their size. `fanin backup` copies the archive files into `archive/` of the
backup directory after the store copy; since a file is only ever extended, that one copy serves every kept store
backup. Restoring a store older than the archive is safe: its tasks are live again and the next pass rewrites their
lines.

## Consequences

- The live file weighs the open work plus about 14 days of finished tasks plus the facts and ledger rows.
- No statistic and no cost report changes: facts, rollups and the ledger stay live.
- Readers that list or count tasks over all time see the hot window: the ended-task list, the per-state task
  counts of `/metrics`, `TaskTokens`. None of them steers a decision.
- History is split across two places. A future cross-task reader of old rows must read the archive files (they are
  plain JSON lines) or the facts.
- A task read of an archived task can fail on an archive problem while the rest of the daemon runs; that is
  deliberate (fail closed), and `fanin archive verify` and the backup copy are the remedies.
- There is no restore command: an archived task is terminal and is not reopened. Add one when a need appears.
