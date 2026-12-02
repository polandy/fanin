-- Tasks paused on a test that is red outside their diff, until the fix task of that test merges (SCENARIOS BR-6).

CREATE TABLE suspect_waits (
    project   TEXT    NOT NULL,
    test      TEXT    NOT NULL,
    task_id   TEXT    NOT NULL,
    waited_at INTEGER NOT NULL,
    PRIMARY KEY (task_id, test)
) STRICT;

CREATE INDEX suspect_waits_test ON suspect_waits (project, test);
