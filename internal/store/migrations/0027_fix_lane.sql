-- Marks the tasks of the fix lane, which pass the PR limits and max_parallel (SCENARIOS CH-8).

ALTER TABLE tasks ADD COLUMN fix_lane INTEGER NOT NULL DEFAULT 0;
