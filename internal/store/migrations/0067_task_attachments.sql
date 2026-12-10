-- The html and image files a PR task reported: fanind stores and serves them under the task (SCENARIOS AF-5).
CREATE TABLE task_attachments (
    task_id   TEXT    NOT NULL,
    name      TEXT    NOT NULL,
    run_id    TEXT    NOT NULL,
    body      BLOB    NOT NULL,
    stored_at INTEGER NOT NULL,
    PRIMARY KEY (task_id, name)
) STRICT;
