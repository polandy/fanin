-- The blocker ledger of a PR and its review budget state (see SCENARIOS OC-25 to OC-29).

CREATE TABLE blocker_ledgers (
  project    TEXT NOT NULL,
  pr         INTEGER NOT NULL,
  task_id    TEXT NOT NULL,
  ledger     TEXT NOT NULL,
  rounds     INTEGER NOT NULL,
  stalled    INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (project, pr)
);
