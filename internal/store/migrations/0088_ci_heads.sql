-- CI runs keep each PR head and check name once; runs past the detail window fold into ci_daily (SCENARIOS CI-1 to CI-5).
-- Open moves the rows of ci_runs_v1 into the new tables in batches and drops it.

DROP INDEX ci_runs_finished;
ALTER TABLE ci_runs RENAME TO ci_runs_v1;

CREATE TABLE ci_heads (
  id      INTEGER PRIMARY KEY,
  project TEXT    NOT NULL,
  task_id TEXT    NOT NULL,
  pr      INTEGER NOT NULL,
  head    TEXT    NOT NULL,
  branch  TEXT    NOT NULL,
  UNIQUE (project, head)
);

CREATE TABLE ci_checks (
  id   INTEGER PRIMARY KEY,
  name TEXT    NOT NULL UNIQUE
);

CREATE TABLE ci_runs (
  head_id     INTEGER NOT NULL REFERENCES ci_heads (id),
  check_id    INTEGER NOT NULL REFERENCES ci_checks (id),
  finished_at INTEGER NOT NULL,
  started_at  INTEGER NOT NULL,
  duration_ns INTEGER NOT NULL,
  conclusion  INTEGER NOT NULL,
  reason      INTEGER NOT NULL,
  flake       INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (head_id, check_id, finished_at)
) WITHOUT ROWID;
CREATE INDEX ci_runs_finished ON ci_runs (finished_at);

CREATE TABLE ci_daily (
  day             INTEGER NOT NULL,
  project         TEXT    NOT NULL,
  check_id        INTEGER NOT NULL REFERENCES ci_checks (id),
  conclusion      INTEGER NOT NULL,
  reason          INTEGER NOT NULL,
  runs            INTEGER NOT NULL,
  flakes          INTEGER NOT NULL,
  duration_sum_ns INTEGER NOT NULL,
  PRIMARY KEY (day, project, check_id, conclusion, reason)
) WITHOUT ROWID;
CREATE INDEX ci_daily_project ON ci_daily (project, day);
