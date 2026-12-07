-- A task's place in its project's queue: sparse, gap 1024; existing tasks rank in creation order (SCENARIOS CH-42).
ALTER TABLE tasks ADD COLUMN rank INTEGER NOT NULL DEFAULT 0;
UPDATE tasks SET rank = 1024 * (SELECT COUNT(*) FROM tasks o WHERE o.project = tasks.project
    AND (o.created_at < tasks.created_at OR (o.created_at = tasks.created_at AND o.id <= tasks.id)));
