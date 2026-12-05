-- Routine questions a worker decided itself, for the owner's review (see SCENARIOS OA-40..OA-44).

CREATE TABLE decisions (
  id          TEXT PRIMARY KEY,
  task_id     TEXT NOT NULL,
  run_id      TEXT NOT NULL,
  project     TEXT NOT NULL,
  question    TEXT NOT NULL,
  options     TEXT NOT NULL,
  chosen      INTEGER NOT NULL,
  why         TEXT NOT NULL,
  state       TEXT NOT NULL DEFAULT 'open',
  text        TEXT NOT NULL DEFAULT '',
  follow_up   TEXT NOT NULL DEFAULT '',
  decided_at  INTEGER NOT NULL,
  resolved_at INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX decisions_state ON decisions (state, decided_at);
CREATE INDEX decisions_task ON decisions (task_id);
