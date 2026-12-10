-- One row per verify run of a PR head: the verdict, the per-feature results and where the evidence is (SCENARIOS VU-4).
CREATE TABLE verify_runs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    project      TEXT    NOT NULL,
    task_id      TEXT    NOT NULL,
    run_id       TEXT    NOT NULL,
    pr           INTEGER NOT NULL,
    head         TEXT    NOT NULL,
    base_sha     TEXT    NOT NULL,
    verdict      TEXT    NOT NULL,
    features     TEXT    NOT NULL,
    evidence_dir TEXT    NOT NULL,
    created_at   INTEGER NOT NULL
);
CREATE INDEX verify_runs_project ON verify_runs (project, created_at DESC, id DESC);
CREATE INDEX verify_runs_task ON verify_runs (task_id, created_at DESC, id DESC);
