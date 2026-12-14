-- Explore runs and their findings (SCENARIOS EX-11 to EX-13, EX-15, EX-24).

CREATE TABLE explore_runs (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  project      TEXT    NOT NULL,
  started_at   INTEGER NOT NULL,
  finished_at  INTEGER NOT NULL DEFAULT 0,
  status       TEXT    NOT NULL,
  seed         TEXT    NOT NULL DEFAULT '',
  tool_version TEXT    NOT NULL DEFAULT '',
  duration_ns  INTEGER NOT NULL DEFAULT 0,
  exit_reason  TEXT    NOT NULL DEFAULT '',
  artifact_dir TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX explore_runs_project ON explore_runs (project, id);

CREATE TABLE explore_findings (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  project     TEXT    NOT NULL,
  run_id      INTEGER NOT NULL REFERENCES explore_runs (id),
  last_run_id INTEGER NOT NULL REFERENCES explore_runs (id),
  property    TEXT    NOT NULL,
  fingerprint TEXT    NOT NULL,
  trace_path  TEXT    NOT NULL DEFAULT '',
  screenshots TEXT    NOT NULL DEFAULT '[]',
  repro_cmd   TEXT    NOT NULL DEFAULT '',
  status      TEXT    NOT NULL,
  task_id     TEXT    NOT NULL DEFAULT '',
  first_seen  INTEGER NOT NULL,
  last_seen   INTEGER NOT NULL,
  seen_count  INTEGER NOT NULL DEFAULT 1,
  UNIQUE (project, fingerprint)
) STRICT;
