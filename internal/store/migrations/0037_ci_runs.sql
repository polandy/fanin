-- CI runs the gate read on PR heads and the reverts seen on PR titles (see SCENARIOS CI-1 to CI-5).

CREATE TABLE ci_runs (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  project     TEXT    NOT NULL,
  task_id     TEXT    NOT NULL,
  pr          INTEGER NOT NULL,
  head        TEXT    NOT NULL,
  check_name  TEXT    NOT NULL,
  conclusion  TEXT    NOT NULL,
  reason      TEXT    NOT NULL,
  branch      TEXT    NOT NULL,
  started_at  INTEGER NOT NULL,
  finished_at INTEGER NOT NULL,
  duration_ns INTEGER NOT NULL,
  flake       INTEGER NOT NULL DEFAULT 0,
  UNIQUE (project, head, check_name, finished_at)
);
CREATE INDEX ci_runs_finished ON ci_runs (finished_at);

CREATE TABLE ci_reverts (
  project       TEXT    NOT NULL,
  pr            INTEGER NOT NULL,
  task_id       TEXT    NOT NULL,
  reverted_pr   INTEGER NOT NULL,
  reverted_task TEXT    NOT NULL,
  merged_at     INTEGER NOT NULL,
  seen_at       INTEGER NOT NULL,
  PRIMARY KEY (project, pr)
);
