-- The scheduler's event cursor per project: every event up to seq is applied (see SCENARIOS FP-10).

CREATE TABLE event_cursors (
    project TEXT    PRIMARY KEY,
    seq     INTEGER NOT NULL
) STRICT;
