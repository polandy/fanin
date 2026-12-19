-- One row per task the archive pass moved to the archive directory: what keeps its id, its waits and its
-- superseded_by resolvable and names the file that holds its rows (see ADR-0022, SCENARIOS OB-40 to OB-44).

CREATE TABLE task_tombstones (
    id            TEXT    PRIMARY KEY,
    project       TEXT    NOT NULL,
    title         TEXT    NOT NULL,
    state         TEXT    NOT NULL,
    pr            INTEGER NOT NULL,
    superseded_by TEXT    NOT NULL,
    after_ids     TEXT    NOT NULL,
    created_at    INTEGER NOT NULL,
    finished_at   INTEGER NOT NULL,
    archived_at   INTEGER NOT NULL,
    archive_file  TEXT    NOT NULL
) STRICT;

CREATE INDEX task_tombstones_project ON task_tombstones (project);

-- An archived task's id is never taken again.
CREATE TRIGGER tasks_archived_id BEFORE INSERT ON tasks
WHEN EXISTS (SELECT 1 FROM task_tombstones WHERE id = NEW.id)
BEGIN
    SELECT RAISE(ABORT, 'task id belongs to an archived task');
END;
