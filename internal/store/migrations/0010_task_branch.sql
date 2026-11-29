-- The branch (and optionally the PR) a task continues; empty and 0 mean a fresh branch (see SCENARIOS SP-17).

ALTER TABLE tasks ADD COLUMN branch TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN pr INTEGER NOT NULL DEFAULT 0;
