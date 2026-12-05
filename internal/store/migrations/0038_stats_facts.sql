-- Derived metrics facts, one row per task and per run, and the watermark they were derived up to
-- (SCENARIOS SF-5, SF-6). Times are Unix nanoseconds in UTC; 0 means unset.

CREATE TABLE task_facts (
    task_id            TEXT    PRIMARY KEY,
    project            TEXT    NOT NULL,
    created_at         INTEGER NOT NULL,
    first_started_at   INTEGER NOT NULL,
    first_gating_at    INTEGER NOT NULL,
    finished_at        INTEGER NOT NULL,
    outcome            TEXT    NOT NULL,
    runs               INTEGER NOT NULL,
    nudges             TEXT    NOT NULL,
    reviews            INTEGER NOT NULL,
    first_review       TEXT    NOT NULL,
    real_questions     INTEGER NOT NULL,
    artefact_questions INTEGER NOT NULL,
    owner_wait_seconds INTEGER NOT NULL,
    red_gates          INTEGER NOT NULL,
    billable_tokens    INTEGER NOT NULL,
    nudge_tokens       INTEGER NOT NULL,
    usd_eq             REAL,
    zero_touch         INTEGER NOT NULL,
    legacy             INTEGER NOT NULL,
    facts_version      INTEGER NOT NULL
) STRICT;

CREATE INDEX task_facts_finished ON task_facts (project, finished_at);

CREATE TABLE run_facts (
    run_id                TEXT    PRIMARY KEY,
    task_id               TEXT    NOT NULL,
    project               TEXT    NOT NULL,
    host                  TEXT    NOT NULL,
    model                 TEXT    NOT NULL,
    started_at            INTEGER NOT NULL,
    ended_at              INTEGER NOT NULL,
    state                 TEXT    NOT NULL,
    implementation_tokens INTEGER NOT NULL,
    fix_tokens            INTEGER NOT NULL,
    nudge_tokens          INTEGER NOT NULL,
    billable_tokens       INTEGER NOT NULL,
    usd_eq                REAL,
    facts_version         INTEGER NOT NULL
) STRICT;

CREATE INDEX run_facts_task ON run_facts (task_id);

-- One row; facts_version 0 makes the first update rebuild every fact.
CREATE TABLE stats_state (
    id            INTEGER PRIMARY KEY CHECK (id = 1),
    last_seq      INTEGER NOT NULL,
    facts_version INTEGER NOT NULL
) STRICT;

INSERT INTO stats_state (id, last_seq, facts_version) VALUES (1, 0, 0);

-- Tasks whose ledger rows changed since the last update; worker-phase rows are booked without an event, so the
-- event watermark alone would miss them (and a cost backfill that re-prices rows).
CREATE TABLE stats_dirty (
    task_id TEXT PRIMARY KEY
) STRICT;

CREATE TRIGGER stats_dirty_insert AFTER INSERT ON token_usage WHEN NEW.task_id != ''
BEGIN
    INSERT INTO stats_dirty (task_id) VALUES (NEW.task_id) ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER stats_dirty_update AFTER UPDATE ON token_usage WHEN NEW.task_id != ''
BEGIN
    INSERT INTO stats_dirty (task_id) VALUES (NEW.task_id) ON CONFLICT DO NOTHING;
END;
