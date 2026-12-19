-- merging and held fold into tasks.phase (merging, merge_locked); the store reads them back from it (SCENARIOS RP-52).
-- A stored merging or merge_locked the columns no longer give is cleared for the start's backfill to derive.

UPDATE tasks SET phase = CASE
        WHEN EXISTS (SELECT 1 FROM task_loop l WHERE l.task_id = tasks.id AND l.has_loop = 1 AND l.merging = 1)
            THEN 'merging'
        WHEN EXISTS (SELECT 1 FROM task_loop l WHERE l.task_id = tasks.id AND l.has_loop = 1 AND l.held <> '')
            THEN 'merge_locked'
        ELSE '' END
WHERE state = 'gating' AND (phase IN ('merging', 'merge_locked') OR EXISTS (SELECT 1 FROM task_loop l
    WHERE l.task_id = tasks.id AND l.has_loop = 1 AND (l.merging = 1 OR l.held <> '')));

ALTER TABLE task_loop DROP COLUMN merging;
ALTER TABLE task_loop DROP COLUMN held;
