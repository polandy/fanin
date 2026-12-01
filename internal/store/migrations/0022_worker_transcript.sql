-- Worker tokens from the Claude Code transcript and the per-task quality record (SCENARIOS OB-8, OB-10).

-- model_calls and late_calls count transcript calls; subagent marks the subagents' row of a model.
ALTER TABLE token_usage ADD COLUMN model_calls INTEGER NOT NULL DEFAULT 0;
ALTER TABLE token_usage ADD COLUMN late_calls INTEGER NOT NULL DEFAULT 0;
ALTER TABLE token_usage ADD COLUMN subagent INTEGER NOT NULL DEFAULT 0;

-- A worker's entries grow in place: one row per run, phase, label, model and thread.
DROP INDEX token_usage_worker;
CREATE UNIQUE INDEX token_usage_worker ON token_usage (run_id, phase, label, model, subagent)
    WHERE phase IN ('implementation', 'fix', 'nudge');

CREATE INDEX token_usage_task ON token_usage (task_id);

-- The last cumulative transcript reading per run, session, model and thread; the next books what grew.
CREATE TABLE run_transcript (
    run_id                TEXT    NOT NULL,
    session               TEXT    NOT NULL,
    model                 TEXT    NOT NULL,
    subagent              INTEGER NOT NULL,
    calls                 INTEGER NOT NULL,
    late_calls            INTEGER NOT NULL,
    input_tokens          INTEGER NOT NULL,
    cache_creation_tokens INTEGER NOT NULL,
    cache_read_tokens     INTEGER NOT NULL,
    output_tokens         INTEGER NOT NULL,
    PRIMARY KEY (run_id, session, model, subagent)
) STRICT;

-- first_review is empty until the first review answers; red_ci counts the red CI runs the gate saw.
CREATE TABLE task_quality (
    task_id      TEXT    PRIMARY KEY,
    first_review TEXT    NOT NULL DEFAULT '',
    red_ci       INTEGER NOT NULL DEFAULT 0
) STRICT;
