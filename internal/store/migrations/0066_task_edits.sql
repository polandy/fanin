-- One row per edit of a never-started task: who edited, the changed fields and their values before (SCENARIOS IN-7).
CREATE TABLE task_edits (
    seq        INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id    TEXT    NOT NULL REFERENCES tasks (id),
    at         INTEGER NOT NULL,
    actor      TEXT    NOT NULL DEFAULT '',
    fields     TEXT    NOT NULL,
    title      TEXT    NOT NULL,
    prompt     TEXT    NOT NULL,
    model      TEXT    NOT NULL,
    priority   TEXT    NOT NULL,
    after_ids  TEXT    NOT NULL
);
CREATE INDEX task_edits_task ON task_edits (task_id, seq);
