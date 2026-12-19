-- Lean event rows (SCENARIOS SQ-21, SQ-43): type and project become dictionary ids, run_id a run number. The rows move
-- from events_old in batches after this migration (Store.rebuildEvents, watermark in event_rebuild).

ALTER TABLE events RENAME TO events_old;
DROP INDEX events_task;
DROP INDEX events_project;
DROP INDEX events_type;
DROP INDEX events_late_result_once;

CREATE TABLE event_types (
    id   INTEGER PRIMARY KEY,
    name TEXT    NOT NULL UNIQUE
) STRICT;

CREATE TABLE projects (
    id   INTEGER PRIMARY KEY,
    name TEXT    NOT NULL UNIQUE
) STRICT;

-- run_no is the run's number within the event's task, 0 for none and -1 for a run id kept in event_run_ids.
CREATE TABLE events (
    seq        INTEGER PRIMARY KEY AUTOINCREMENT,
    type_id    INTEGER NOT NULL,
    project_id INTEGER NOT NULL,
    task_id    TEXT    NOT NULL,
    run_no     INTEGER NOT NULL,
    at         INTEGER NOT NULL,
    detail     TEXT    NOT NULL,
    from_state TEXT    NOT NULL DEFAULT '',
    to_state   TEXT    NOT NULL DEFAULT '',
    actor      TEXT    NOT NULL DEFAULT '',
    attrs      TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX events_task ON events (task_id, seq);
CREATE INDEX events_type ON events (type_id, seq);

-- A run id that names no run of the event's own task.
CREATE TABLE event_run_ids (
    seq    INTEGER PRIMARY KEY,
    run_id TEXT    NOT NULL
) STRICT;

-- The newest event of each project, kept by the append.
CREATE TABLE project_latest (
    project_id INTEGER PRIMARY KEY,
    seq        INTEGER NOT NULL
) STRICT;

-- The highest seq of events_old already copied; the row and events_old go when the copy ends.
CREATE TABLE event_rebuild (
    id       INTEGER PRIMARY KEY CHECK (id = 1),
    done_seq INTEGER NOT NULL
) STRICT;

INSERT INTO event_rebuild (id, done_seq) VALUES (1, 0);

-- New events never take a seq the old table handed out.
INSERT INTO sqlite_sequence (name, seq) SELECT 'events', seq FROM sqlite_sequence WHERE name = 'events_old';

-- The old column names, for people and tools.
CREATE VIEW events_v AS
SELECT e.seq,
       (SELECT name FROM event_types WHERE id = e.type_id) AS type,
       (SELECT name FROM projects WHERE id = e.project_id) AS project,
       e.task_id,
       CASE
           WHEN e.run_no = 0 THEN ''
           WHEN e.run_no < 0 THEN (SELECT run_id FROM event_run_ids WHERE seq = e.seq)
           ELSE (SELECT id FROM runs WHERE task_id = e.task_id AND number = e.run_no)
       END AS run_id,
       e.at, e.detail, e.from_state, e.to_state, e.actor, e.attrs
FROM events e;
