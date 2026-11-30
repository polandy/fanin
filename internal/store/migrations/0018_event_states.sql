-- The states a task_state event moves its task between; empty for other events and for rows written before
-- (see SCENARIOS OB-7).

ALTER TABLE events ADD COLUMN from_state TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN to_state TEXT NOT NULL DEFAULT '';
