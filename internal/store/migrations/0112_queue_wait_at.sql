-- When each wait kind of a queued task was last recorded, so a returning kind is held back (SCENARIOS SF-31).
CREATE TABLE queue_wait_at (
    task_id TEXT NOT NULL,
    kind    TEXT NOT NULL,
    project TEXT NOT NULL,
    at      INTEGER NOT NULL,
    PRIMARY KEY (task_id, kind)
) STRICT;
