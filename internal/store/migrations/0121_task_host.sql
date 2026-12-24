-- The host a task runs on, kept from its first run until its worktree there is removed; empty is not chosen yet
-- (see SCENARIOS LD-14). A live task and one with a worktree left take the host of their newest run.

ALTER TABLE tasks ADD COLUMN host TEXT NOT NULL DEFAULT '';

UPDATE tasks SET host = COALESCE((SELECT r.host FROM runs r WHERE r.task_id = tasks.id ORDER BY r.number DESC LIMIT 1), '')
    WHERE state NOT IN ('done', 'failed', 'canceled')
        OR id IN (SELECT task_id FROM resources WHERE kind = 'worktree' AND released_at IS NULL AND task_id IS NOT NULL);
