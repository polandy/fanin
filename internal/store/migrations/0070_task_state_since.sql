-- When the task entered its current state; only a state change moves it, 0 reads as created_at (SCENARIOS OB-37).
ALTER TABLE tasks ADD COLUMN state_since INTEGER NOT NULL DEFAULT 0;
UPDATE tasks SET state_since = updated_at;
