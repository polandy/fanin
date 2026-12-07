-- Each ledger change gets its own stats_dirty row with a growing id, so an update that derived on a snapshot
-- clears only the marks it saw (SCENARIOS SF-35). Indexes for the capacity events and the open runs it reads.

DROP TRIGGER stats_dirty_insert;
DROP TRIGGER stats_dirty_update;

CREATE TABLE stats_dirty_new (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id TEXT    NOT NULL
) STRICT;

INSERT INTO stats_dirty_new (task_id) SELECT task_id FROM stats_dirty;
DROP TABLE stats_dirty;
ALTER TABLE stats_dirty_new RENAME TO stats_dirty;

CREATE TRIGGER stats_dirty_insert AFTER INSERT ON token_usage WHEN NEW.task_id != ''
BEGIN
    INSERT INTO stats_dirty (task_id) VALUES (NEW.task_id);
END;

CREATE TRIGGER stats_dirty_update AFTER UPDATE ON token_usage WHEN NEW.task_id != ''
BEGIN
    INSERT INTO stats_dirty (task_id) VALUES (NEW.task_id);
END;

CREATE INDEX events_type ON events (type, seq);
CREATE INDEX run_facts_ended ON run_facts (ended_at);
