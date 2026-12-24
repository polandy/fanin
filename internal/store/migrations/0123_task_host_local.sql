-- A task whose newest run was on the control host got no host from 0121, since runs.host is empty for a local run. While
-- its worktree or local branch is still there it keeps local, as a run started since would (SCENARIOS LD-14).
UPDATE tasks SET host = 'local' WHERE host = ''
    AND (SELECT u.host FROM runs u WHERE u.task_id = tasks.id ORDER BY u.number DESC LIMIT 1) = ''
    AND EXISTS (SELECT 1 FROM resources r WHERE r.task_id = tasks.id AND r.kind IN ('worktree', 'local_branch')
        AND r.released_at IS NULL);
