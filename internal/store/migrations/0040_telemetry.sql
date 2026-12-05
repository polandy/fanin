-- Heartbeats, hook beats and headless token readings leave the event log for telemetry, which a daily pass rolls
-- into telemetry_daily and prunes (SCENARIOS SQ-14..SQ-17). The moved events leave seq gaps; nothing renumbers.

CREATE TABLE telemetry (
  id      INTEGER PRIMARY KEY,
  at      INTEGER NOT NULL,
  project TEXT NOT NULL,
  task_id TEXT,
  run_id  TEXT,
  kind    TEXT NOT NULL,
  attrs   TEXT NOT NULL DEFAULT '{}'
) STRICT;

CREATE INDEX telemetry_run_at ON telemetry (run_id, at);
CREATE INDEX telemetry_at ON telemetry (at);
CREATE INDEX telemetry_task ON telemetry (task_id);

CREATE TABLE telemetry_daily (
  day                   TEXT NOT NULL,
  kind                  TEXT NOT NULL,
  project               TEXT NOT NULL,
  run_id                TEXT NOT NULL DEFAULT '',
  model                 TEXT NOT NULL DEFAULT '',
  count                 INTEGER NOT NULL DEFAULT 0,
  input_tokens          INTEGER NOT NULL DEFAULT 0,
  cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
  cache_read_tokens     INTEGER NOT NULL DEFAULT 0,
  output_tokens         INTEGER NOT NULL DEFAULT 0,
  missing               INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (day, kind, project, run_id, model)
) STRICT;

INSERT INTO telemetry (at, project, task_id, run_id, kind, attrs)
SELECT at, project, NULLIF(task_id, ''), NULLIF(run_id, ''),
       CASE WHEN type = 'token_usage' THEN 'token_usage' WHEN detail = 'hook' THEN 'hook_progress' ELSE 'heartbeat' END,
       CASE WHEN type = 'token_usage' THEN json_object('detail', detail) ELSE '{}' END
FROM events
WHERE type = 'token_usage' OR (type = 'progress' AND detail IN ('hook', 'heartbeat'))
ORDER BY seq;

DELETE FROM events WHERE type = 'token_usage' OR (type = 'progress' AND detail IN ('hook', 'heartbeat'));
