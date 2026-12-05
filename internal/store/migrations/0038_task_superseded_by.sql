-- The task that replaces a failed or canceled one; waits on it follow the chain (SCENARIOS OA-48, CH-17).

ALTER TABLE tasks ADD COLUMN superseded_by TEXT NOT NULL DEFAULT '';
