-- A project's lessons memory: structured lessons workers wrote into their PRs' Lessons section (SCENARIOS RC-7 to RC-14).

CREATE TABLE learn_entries (
  id          INTEGER PRIMARY KEY,
  project     TEXT    NOT NULL,
  cause       TEXT    NOT NULL,
  rule        TEXT    NOT NULL,
  why         TEXT    NOT NULL DEFAULT '',
  bad         TEXT    NOT NULL DEFAULT '',
  good        TEXT    NOT NULL DEFAULT '',
  trigger     TEXT    NOT NULL DEFAULT '',
  check_cmd   TEXT    NOT NULL DEFAULT '',
  task_id     TEXT    NOT NULL,
  pr          INTEGER NOT NULL,
  merged_at   INTEGER NOT NULL,
  hits        INTEGER NOT NULL,
  last_hit_at INTEGER NOT NULL
) STRICT;

CREATE INDEX learn_entries_project ON learn_entries (project, cause);

-- What the lessons memory of a project did with the lessons it was given, per outcome (SCENARIOS RC-8, RC-14).
CREATE TABLE learn_counts (
  project TEXT    NOT NULL,
  outcome TEXT    NOT NULL,
  n       INTEGER NOT NULL,
  PRIMARY KEY (project, outcome)
) STRICT;
