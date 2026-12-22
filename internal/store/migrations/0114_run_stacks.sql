-- The runs whose branch builds on the PR branch of a task that has not merged yet, with the predecessor head each
-- branch holds (SCENARIOS CH-78, CH-88).
CREATE TABLE run_stacks (
    run_id         TEXT    PRIMARY KEY,
    task_id        TEXT    NOT NULL,
    project        TEXT    NOT NULL,
    on_task        TEXT    NOT NULL,
    branch         TEXT    NOT NULL,
    pr             INTEGER NOT NULL,
    synced_head    TEXT    NOT NULL,
    head           TEXT    NOT NULL,
    told_head      TEXT    NOT NULL,
    sent_back_head TEXT    NOT NULL,
    done_head      TEXT    NOT NULL,
    ended          TEXT    NOT NULL,
    created_at     INTEGER NOT NULL
) STRICT;

CREATE INDEX run_stacks_project ON run_stacks (project, ended);
CREATE INDEX run_stacks_task ON run_stacks (task_id);
