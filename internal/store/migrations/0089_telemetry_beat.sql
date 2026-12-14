-- Liveness beats (heartbeat, hook_progress) become one row per run, kind and UTC day instead of one row per beat
-- (SCENARIOS SQ-17..SQ-20, OB-15..OB-17). token_usage rows stay in telemetry.

CREATE TABLE telemetry_beat (
  run_id  TEXT    NOT NULL,
  kind    TEXT    NOT NULL,
  day     TEXT    NOT NULL,
  project TEXT    NOT NULL,
  task_id TEXT    NOT NULL DEFAULT '',
  last_at INTEGER NOT NULL,
  beats   INTEGER NOT NULL,
  PRIMARY KEY (run_id, kind, day)
) STRICT;

INSERT INTO telemetry_beat (run_id, kind, day, project, task_id, last_at, beats)
SELECT COALESCE(run_id, ''), kind, date(at / 1000000000, 'unixepoch'), project, COALESCE(MAX(task_id), ''),
       MAX(at), COUNT(*)
FROM telemetry
WHERE kind IN ('heartbeat', 'hook_progress')
GROUP BY 1, 2, 3, 4;

DELETE FROM telemetry WHERE kind IN ('heartbeat', 'hook_progress');

-- Only LastSeen read (run_id, at); it now reads telemetry_beat's primary key.
DROP INDEX telemetry_run_at;
