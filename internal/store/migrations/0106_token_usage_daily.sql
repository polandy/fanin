-- Daily sums of the token ledger per UTC day, project, shape, model and phase (SCENARIOS SQ-47). Triggers on
-- token_usage keep it exact in the ledger write's own statement, so every writer and a failed rollup write rolls back.

CREATE TABLE token_usage_daily (
    day                   TEXT    NOT NULL,
    project               TEXT    NOT NULL,
    shape                 TEXT    NOT NULL,
    model                 TEXT    NOT NULL,
    phase                 TEXT    NOT NULL,
    calls                 INTEGER NOT NULL,
    missing               INTEGER NOT NULL,
    model_calls           INTEGER NOT NULL,
    late_calls            INTEGER NOT NULL,
    subagent_tokens       INTEGER NOT NULL,
    input_tokens          INTEGER NOT NULL,
    cache_creation_tokens INTEGER NOT NULL,
    cache_read_tokens     INTEGER NOT NULL,
    output_tokens         INTEGER NOT NULL,
    usd_eq                REAL    NOT NULL,
    usd_unpriced          INTEGER NOT NULL,
    PRIMARY KEY (day, project, shape, model, phase)
) STRICT;

INSERT INTO token_usage_daily
SELECT date(at / 1000000000, 'unixepoch'), project, shape, model, phase, COUNT(*), SUM(missing), SUM(model_calls),
    SUM(late_calls),
    SUM(CASE WHEN subagent THEN input_tokens + cache_creation_tokens + cache_read_tokens + output_tokens ELSE 0 END),
    SUM(input_tokens), SUM(cache_creation_tokens), SUM(cache_read_tokens), SUM(output_tokens),
    COALESCE(SUM(usd_eq), 0), COUNT(*) - COUNT(usd_eq)
FROM token_usage GROUP BY 1, 2, 3, 4, 5;

CREATE TRIGGER token_usage_daily_insert AFTER INSERT ON token_usage
BEGIN
    INSERT INTO token_usage_daily VALUES (date(NEW.at / 1000000000, 'unixepoch'), NEW.project, NEW.shape, NEW.model,
        NEW.phase, 1, NEW.missing, NEW.model_calls, NEW.late_calls,
        CASE WHEN NEW.subagent THEN NEW.input_tokens + NEW.cache_creation_tokens + NEW.cache_read_tokens + NEW.output_tokens ELSE 0 END,
        NEW.input_tokens, NEW.cache_creation_tokens, NEW.cache_read_tokens, NEW.output_tokens,
        COALESCE(NEW.usd_eq, 0), NEW.usd_eq IS NULL)
    ON CONFLICT (day, project, shape, model, phase) DO UPDATE SET calls = calls + 1,
        missing = missing + excluded.missing, model_calls = model_calls + excluded.model_calls,
        late_calls = late_calls + excluded.late_calls, subagent_tokens = subagent_tokens + excluded.subagent_tokens,
        input_tokens = input_tokens + excluded.input_tokens,
        cache_creation_tokens = cache_creation_tokens + excluded.cache_creation_tokens,
        cache_read_tokens = cache_read_tokens + excluded.cache_read_tokens,
        output_tokens = output_tokens + excluded.output_tokens, usd_eq = usd_eq + excluded.usd_eq,
        usd_unpriced = usd_unpriced + excluded.usd_unpriced;
END;

CREATE TRIGGER token_usage_daily_delete AFTER DELETE ON token_usage
BEGIN
    UPDATE token_usage_daily SET calls = calls - 1, missing = missing - OLD.missing,
        model_calls = model_calls - OLD.model_calls, late_calls = late_calls - OLD.late_calls,
        subagent_tokens = subagent_tokens - CASE WHEN OLD.subagent THEN OLD.input_tokens + OLD.cache_creation_tokens + OLD.cache_read_tokens + OLD.output_tokens ELSE 0 END,
        input_tokens = input_tokens - OLD.input_tokens,
        cache_creation_tokens = cache_creation_tokens - OLD.cache_creation_tokens,
        cache_read_tokens = cache_read_tokens - OLD.cache_read_tokens,
        output_tokens = output_tokens - OLD.output_tokens, usd_eq = usd_eq - COALESCE(OLD.usd_eq, 0),
        usd_unpriced = usd_unpriced - (OLD.usd_eq IS NULL)
    WHERE day = date(OLD.at / 1000000000, 'unixepoch') AND project = OLD.project AND shape = OLD.shape
        AND model = OLD.model AND phase = OLD.phase;
END;

-- An update is the delete of the old row and the insert of the new one, so a row that grows past midnight, changes
-- model or is repriced moves between rollup rows.
CREATE TRIGGER token_usage_daily_update AFTER UPDATE ON token_usage
BEGIN
    UPDATE token_usage_daily SET calls = calls - 1, missing = missing - OLD.missing,
        model_calls = model_calls - OLD.model_calls, late_calls = late_calls - OLD.late_calls,
        subagent_tokens = subagent_tokens - CASE WHEN OLD.subagent THEN OLD.input_tokens + OLD.cache_creation_tokens + OLD.cache_read_tokens + OLD.output_tokens ELSE 0 END,
        input_tokens = input_tokens - OLD.input_tokens,
        cache_creation_tokens = cache_creation_tokens - OLD.cache_creation_tokens,
        cache_read_tokens = cache_read_tokens - OLD.cache_read_tokens,
        output_tokens = output_tokens - OLD.output_tokens, usd_eq = usd_eq - COALESCE(OLD.usd_eq, 0),
        usd_unpriced = usd_unpriced - (OLD.usd_eq IS NULL)
    WHERE day = date(OLD.at / 1000000000, 'unixepoch') AND project = OLD.project AND shape = OLD.shape
        AND model = OLD.model AND phase = OLD.phase;
    INSERT INTO token_usage_daily VALUES (date(NEW.at / 1000000000, 'unixepoch'), NEW.project, NEW.shape, NEW.model,
        NEW.phase, 1, NEW.missing, NEW.model_calls, NEW.late_calls,
        CASE WHEN NEW.subagent THEN NEW.input_tokens + NEW.cache_creation_tokens + NEW.cache_read_tokens + NEW.output_tokens ELSE 0 END,
        NEW.input_tokens, NEW.cache_creation_tokens, NEW.cache_read_tokens, NEW.output_tokens,
        COALESCE(NEW.usd_eq, 0), NEW.usd_eq IS NULL)
    ON CONFLICT (day, project, shape, model, phase) DO UPDATE SET calls = calls + 1,
        missing = missing + excluded.missing, model_calls = model_calls + excluded.model_calls,
        late_calls = late_calls + excluded.late_calls, subagent_tokens = subagent_tokens + excluded.subagent_tokens,
        input_tokens = input_tokens + excluded.input_tokens,
        cache_creation_tokens = cache_creation_tokens + excluded.cache_creation_tokens,
        cache_read_tokens = cache_read_tokens + excluded.cache_read_tokens,
        output_tokens = output_tokens + excluded.output_tokens, usd_eq = usd_eq + excluded.usd_eq,
        usd_unpriced = usd_unpriced + excluded.usd_unpriced;
END;
