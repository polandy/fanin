-- A go or cancel of the owner token waits here until the confirm token approves it (SCENARIOS OA-68).
CREATE TABLE confirmations (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  action        TEXT    NOT NULL CHECK (action IN ('go', 'cancel')),
  task_id       TEXT    NOT NULL,
  requested_at  INTEGER NOT NULL,
  expires_at    INTEGER NOT NULL,
  status        TEXT    NOT NULL CHECK (status IN ('pending', 'approved', 'denied', 'expired')),
  reason        TEXT    NOT NULL DEFAULT '',
  replacement   TEXT    NOT NULL DEFAULT '',
  cascade       INTEGER NOT NULL DEFAULT 0,
  closed_reason TEXT    NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX confirmations_status ON confirmations (status, requested_at);
