-- One late_result per run and result kind (SCENARIOS WD-20); the duplicates the retries wrote go, the first stays.
DELETE FROM events WHERE type = 'late_result' AND run_id <> '' AND seq NOT IN (
    SELECT MIN(seq) FROM events WHERE type = 'late_result' AND run_id <> '' GROUP BY run_id, detail);

CREATE UNIQUE INDEX events_late_result_once ON events (run_id, detail) WHERE type = 'late_result' AND run_id <> '';
