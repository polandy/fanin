-- Token use per call or worker phase, and the phase each run is in (SCENARIOS OB-6).

CREATE TABLE token_usage (
    id                    INTEGER PRIMARY KEY,
    project               TEXT    NOT NULL,
    task_id               TEXT    NOT NULL,
    run_id                TEXT    NOT NULL,
    shape                 TEXT    NOT NULL,
    model                 TEXT    NOT NULL,
    phase                 TEXT    NOT NULL,
    label                 TEXT    NOT NULL,
    input_tokens          INTEGER NOT NULL,
    cache_creation_tokens INTEGER NOT NULL,
    cache_read_tokens     INTEGER NOT NULL,
    output_tokens         INTEGER NOT NULL,
    missing               INTEGER NOT NULL,
    at                    INTEGER NOT NULL
) STRICT;

CREATE INDEX token_usage_group ON token_usage (project, shape, model, phase);

-- A worker's entries grow in place: one row per run, phase and label.
CREATE UNIQUE INDEX token_usage_worker ON token_usage (run_id, phase, label)
    WHERE phase IN ('implementation', 'fix', 'nudge');

CREATE TABLE run_phase (
    run_id TEXT    PRIMARY KEY,
    phase  TEXT    NOT NULL,
    label  TEXT    NOT NULL,
    read   INTEGER NOT NULL
) STRICT;
