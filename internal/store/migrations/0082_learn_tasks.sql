-- The learn tasks fanind queued for a recurring red cause, with what queued them and their merge (SCENARIOS LR-1, LR-5).

CREATE TABLE learn_tasks (
  task_id        TEXT    NOT NULL PRIMARY KEY REFERENCES tasks (id),
  project        TEXT    NOT NULL,
  cause          TEXT    NOT NULL,
  count          INTEGER NOT NULL,
  threshold      INTEGER NOT NULL,
  window_seconds INTEGER NOT NULL,
  dropped        INTEGER NOT NULL DEFAULT 0,
  created_at     INTEGER NOT NULL,
  merge_commit   TEXT    NOT NULL DEFAULT '',
  merged_at      INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX learn_tasks_cause ON learn_tasks (project, cause);
