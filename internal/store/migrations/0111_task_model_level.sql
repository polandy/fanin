-- A task's rung on its model_ladder: 0 at the start, raised by each model_escalated and never lowered, so a restart
-- or a hand-over keeps it (SCENARIOS MC-9).
ALTER TABLE tasks ADD COLUMN model_level INTEGER NOT NULL DEFAULT 0;
