-- The scheduler's resume state of an open task, so a restart at any moment changes no task (see SCENARIOS SP-18).

CREATE TABLE task_loop (
    task_id     TEXT    PRIMARY KEY REFERENCES tasks (id),
    gate_state  TEXT    NOT NULL DEFAULT '',
    gate_phase  TEXT    NOT NULL DEFAULT '',
    review_head TEXT    NOT NULL DEFAULT '',
    held        TEXT    NOT NULL DEFAULT '',
    go_stands   INTEGER NOT NULL DEFAULT 0,
    merging     INTEGER NOT NULL DEFAULT 0,
    updated_at  INTEGER NOT NULL
) STRICT;
