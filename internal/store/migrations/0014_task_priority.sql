-- A task's dispatch priority: high tasks start before normal ones (SCENARIOS CH-6).
ALTER TABLE tasks ADD COLUMN priority TEXT NOT NULL DEFAULT 'normal';
