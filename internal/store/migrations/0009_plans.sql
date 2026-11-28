-- The revisions of a plan task: the plan JSON, the owner's feedback it answers and its owner question (see SCENARIOS PL-3, PL-4).

CREATE TABLE plans (
    task_id     TEXT    NOT NULL REFERENCES tasks (id),
    revision    INTEGER NOT NULL,
    plan        TEXT    NOT NULL,
    feedback    TEXT    NOT NULL,
    question_id TEXT    NOT NULL,
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (task_id, revision)
) STRICT;
