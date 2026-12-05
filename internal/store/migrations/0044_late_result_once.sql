-- A run keeps at most one late_result event per result kind (SCENARIOS WD-20); older duplicates go first.
DELETE FROM events WHERE type = 'late_result' AND seq NOT IN (
    SELECT MIN(seq) FROM events WHERE type = 'late_result' GROUP BY run_id, detail);

CREATE UNIQUE INDEX events_late_result_once ON events (run_id, detail) WHERE type = 'late_result';
