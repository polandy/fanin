-- One progress record per run, updated in place by each note instead of a progress event (SCENARIOS OB-15).
CREATE TABLE run_progress (
  run_id             TEXT    PRIMARY KEY,
  at                 INTEGER NOT NULL,
  note               TEXT    NOT NULL,
  verify_step        TEXT    NOT NULL DEFAULT '',
  verify_failed_step TEXT    NOT NULL DEFAULT '',
  verify_outcome     TEXT    NOT NULL DEFAULT '',
  notes              INTEGER NOT NULL DEFAULT 0,
  recent             TEXT    NOT NULL DEFAULT '[]'
) STRICT;
