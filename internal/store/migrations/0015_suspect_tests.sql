-- Tests that workers found red for a cause outside their diff, one row per report (SCENARIOS BR-2).

CREATE TABLE suspect_tests (
    project     TEXT    NOT NULL,
    test        TEXT    NOT NULL,
    task_id     TEXT    NOT NULL,
    run_id      TEXT    NOT NULL,
    fix_task    TEXT    NOT NULL,
    reported_at INTEGER NOT NULL
) STRICT;

CREATE INDEX suspect_tests_test ON suspect_tests (project, test, reported_at);
