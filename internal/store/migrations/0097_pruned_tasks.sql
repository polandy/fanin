-- One row per task whose events the retention prune deleted, so readers say so and the stats keep its facts
-- (see ADR-0025, SCENARIOS SF-17, OB-39).

CREATE TABLE pruned_tasks (
    task_id     TEXT PRIMARY KEY,
    events      INTEGER NOT NULL,
    through_seq INTEGER NOT NULL,
    pruned_at   INTEGER NOT NULL
);
