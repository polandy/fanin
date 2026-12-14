-- The formal-verification result of a run per area (SCENARIOS FV-12, FV-13).

CREATE TABLE formal_results (
  run_id         TEXT    NOT NULL,
  area           TEXT    NOT NULL,
  project        TEXT    NOT NULL,
  outcome        TEXT    NOT NULL,
  tool           TEXT    NOT NULL,
  tool_version   TEXT    NOT NULL,
  bounds         TEXT    NOT NULL,
  counterexample TEXT    NOT NULL,
  state_graph    TEXT    NOT NULL,
  sync_commit    TEXT    NOT NULL,
  head_sha       TEXT    NOT NULL,
  checked_at     INTEGER NOT NULL,
  PRIMARY KEY (run_id, area)
) STRICT;

CREATE INDEX formal_results_project ON formal_results (project, area, checked_at);
