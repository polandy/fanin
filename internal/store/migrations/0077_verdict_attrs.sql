-- The attrs of the newest gate_verdict, kept with its detail: a new verdict holds its fields there (SCENARIOS EA-15).

ALTER TABLE task_loop ADD COLUMN verdict_attrs TEXT NOT NULL DEFAULT '';

UPDATE task_loop SET verdict_attrs = COALESCE((SELECT attrs FROM events e WHERE e.seq = task_loop.verdict_seq), '')
WHERE verdict_seq > 0;
