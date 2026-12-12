-- The wait kind last recorded for a queued task: one row per task keeps queue_waiting events from repeating (SCENARIOS SF-31).
CREATE TABLE queue_wait (
    task_id TEXT NOT NULL PRIMARY KEY,
    project TEXT NOT NULL,
    kind    TEXT NOT NULL,
    detail  TEXT NOT NULL
) STRICT;
