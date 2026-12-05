-- A usage report moves the run's running total and queues one budget check instead of appending a token_usage event
-- (SCENARIOS UI-R09). The old per-report events of runs go; a headless call's event ("label: ...") stays.

CREATE TABLE budget_checks (
  run_id  TEXT PRIMARY KEY,
  project TEXT NOT NULL,
  task_id TEXT NOT NULL,
  rev     INTEGER NOT NULL
) STRICT;

DELETE FROM events WHERE type = 'token_usage' AND run_id <> '' AND detail NOT LIKE '%: %';
