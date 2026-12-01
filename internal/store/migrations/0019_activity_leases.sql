-- One lease per background activity of a task, so an activity that never returns is found once its lease expires
-- (see SCENARIOS WD-9).

CREATE TABLE leases (
    task_id    TEXT    NOT NULL REFERENCES tasks (id),
    kind       TEXT    NOT NULL,
    project    TEXT    NOT NULL,
    token      TEXT    NOT NULL,
    subject    TEXT    NOT NULL DEFAULT '',
    taken_at   INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    PRIMARY KEY (task_id, kind)
) STRICT;
