-- The newest event of a type per task is one index seek (SCENARIOS SQ-48).
CREATE INDEX events_task_type ON events (task_id, type_id, seq);
