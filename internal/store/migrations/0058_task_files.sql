-- The result file of an analysis task: fanind stores and serves it, never a repo (SCENARIOS AF-1).
CREATE TABLE task_files (
    task_id   TEXT    NOT NULL PRIMARY KEY,
    run_id    TEXT    NOT NULL,
    name      TEXT    NOT NULL,
    body      TEXT    NOT NULL,
    stored_at INTEGER NOT NULL
) STRICT;
