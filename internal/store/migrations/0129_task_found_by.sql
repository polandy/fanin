-- Who found the defect a task fixes (SCENARIOS SF-100). Existing tasks keep an empty value and count nowhere; the
-- stats name where the column starts: just after the newest task created before it (SCENARIOS SF-104).
ALTER TABLE tasks ADD COLUMN found_by TEXT NOT NULL DEFAULT '';
ALTER TABLE stats_state ADD COLUMN found_by_from INTEGER NOT NULL DEFAULT 0;
UPDATE stats_state SET found_by_from = (SELECT COALESCE(MAX(created_at), 0) FROM tasks);
CREATE INDEX tasks_found_by_created ON tasks (created_at) WHERE found_by != '';
