-- The facts the gate and review steps decide on, kept per task next to its loop state (see SCENARIOS RP-29, RP-30).

ALTER TABLE task_loop ADD COLUMN has_loop INTEGER NOT NULL DEFAULT 0;
UPDATE task_loop SET has_loop = 1;
ALTER TABLE task_loop ADD COLUMN verdict_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_loop ADD COLUMN verdict_detail TEXT NOT NULL DEFAULT '';
ALTER TABLE task_loop ADD COLUMN verdict_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_loop ADD COLUMN review_rounds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_loop ADD COLUMN nudges TEXT NOT NULL DEFAULT '';
ALTER TABLE task_loop ADD COLUMN reported_runs TEXT NOT NULL DEFAULT '';

INSERT INTO task_loop (task_id, updated_at)
SELECT id, 0 FROM tasks WHERE id NOT IN (SELECT task_id FROM task_loop);

UPDATE task_loop SET verdict_seq = COALESCE((SELECT MAX(seq) FROM events e
    WHERE e.task_id = task_loop.task_id AND e.type = 'gate_verdict'), 0);

UPDATE task_loop SET
    verdict_detail = (SELECT detail FROM events e WHERE e.seq = task_loop.verdict_seq),
    verdict_at = (SELECT at FROM events e WHERE e.seq = task_loop.verdict_seq)
WHERE verdict_seq > 0;

UPDATE task_loop SET review_rounds = (SELECT COUNT(*) FROM events e
    WHERE e.task_id = task_loop.task_id AND e.type = 'review_result');

UPDATE task_loop SET nudges = COALESCE((SELECT json_group_object(detail, n) FROM (SELECT e.detail, COUNT(*) AS n
    FROM events e WHERE e.task_id = task_loop.task_id AND e.type = 'worker_nudged' GROUP BY e.detail)), '');

UPDATE task_loop SET reported_runs = (SELECT json_group_array(run_id) FROM (SELECT e.run_id, MAX(e.seq) AS last
    FROM events e WHERE e.task_id = task_loop.task_id AND e.type = 'result_reported'
    AND e.seq > COALESCE((SELECT MAX(s.seq) FROM events s
        WHERE s.task_id = task_loop.task_id AND s.type = 'task_state'), 0)
    GROUP BY e.run_id ORDER BY last));

UPDATE task_loop SET nudges = '' WHERE nudges = '{}';
UPDATE task_loop SET reported_runs = '' WHERE reported_runs = '[]';
