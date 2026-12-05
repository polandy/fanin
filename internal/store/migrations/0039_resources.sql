-- Resources fanin creates outside the store: worktrees, panes, branches, run directories (see SCENARIOS SW-6 to SW-11).

CREATE TABLE resources (
  id          INTEGER PRIMARY KEY,
  kind        TEXT    NOT NULL,
  locator     TEXT    NOT NULL,
  project     TEXT    NOT NULL,
  task_id     TEXT,
  run_id      TEXT,
  created_at  INTEGER NOT NULL,
  released_at INTEGER,
  last_error  TEXT    NOT NULL DEFAULT '',
  UNIQUE (kind, locator)
);
CREATE INDEX resources_open ON resources (project) WHERE released_at IS NULL;
