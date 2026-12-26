-- 0121 left a task without a host when its newest run had none: a run on the control host, or one that never launched.
-- A task with a worktree or local branch left keeps the host of its newest run that launched, the one with a pane, and
-- local where that run has no host. Without a launched run it stays free (SCENARIOS LD-14).
UPDATE tasks SET host = COALESCE(NULLIF((SELECT r.host FROM runs r WHERE r.task_id = tasks.id AND r.pane != ''
        ORDER BY r.number DESC LIMIT 1), ''), 'local')
    WHERE host = ''
        AND id IN (SELECT task_id FROM resources WHERE kind IN ('worktree', 'local_branch') AND released_at IS NULL
            AND task_id IS NOT NULL)
        AND id IN (SELECT task_id FROM runs WHERE pane != '');
