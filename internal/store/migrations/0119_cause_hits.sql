-- The recurring cost events per task, kept when its events are archived or pruned (SCENARIOS SF-89).
CREATE TABLE cause_hits (
    task_id TEXT    NOT NULL,
    seq     INTEGER NOT NULL,
    project TEXT    NOT NULL,
    key     TEXT    NOT NULL,
    gated   INTEGER NOT NULL,
    at      INTEGER NOT NULL,
    PRIMARY KEY (task_id, seq)
);
CREATE INDEX cause_hits_at ON cause_hits (at);
-- From when the hits are complete: after the last task that already left the live events; 0 until the first update.
CREATE TABLE cause_since (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    at INTEGER NOT NULL
);
INSERT INTO cause_since (id, at) SELECT 1, COALESCE(MAX(finished_at), 0) FROM task_facts
    WHERE task_id IN (SELECT id FROM task_tombstones UNION SELECT task_id FROM pruned_tasks);
-- The next update rebuilds, which fills cause_hits from the live events.
UPDATE stats_state SET facts_version = 0;
