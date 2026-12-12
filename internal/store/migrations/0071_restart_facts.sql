-- The facts the timers, the handover and the restart decide on, per task and per run (see SCENARIOS RP-32, RP-33).

ALTER TABLE task_loop ADD COLUMN asked_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_loop ADD COLUMN go_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_loop ADD COLUMN merged_head TEXT NOT NULL DEFAULT '';
ALTER TABLE task_loop ADD COLUMN hook_starts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_loop ADD COLUMN hook_status TEXT NOT NULL DEFAULT '';
ALTER TABLE task_loop ADD COLUMN hook_detail TEXT NOT NULL DEFAULT '';
ALTER TABLE task_loop ADD COLUMN verify_step TEXT NOT NULL DEFAULT '';
ALTER TABLE task_loop ADD COLUMN failed_step TEXT NOT NULL DEFAULT '';
ALTER TABLE task_loop ADD COLUMN failed_outcome TEXT NOT NULL DEFAULT '';
ALTER TABLE task_loop ADD COLUMN run_errors TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN result_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN state_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN progress TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN verify_outcome TEXT NOT NULL DEFAULT '';

UPDATE task_loop SET
    asked_seq = COALESCE((SELECT MAX(seq) FROM events e WHERE e.task_id = task_loop.task_id
        AND e.type IN ('result_reported', 'gate_retried')), 0),
    go_seq = COALESCE((SELECT MAX(seq) FROM events e WHERE e.task_id = task_loop.task_id AND e.type = 'owner_go'), 0);

CREATE TEMP TABLE merged_last AS SELECT task_id, MAX(seq) AS seq FROM events WHERE type = 'merged' GROUP BY task_id;

UPDATE task_loop SET merged_head = COALESCE((SELECT json_extract(e.attrs, '$.head') FROM events e
    JOIN merged_last m ON m.seq = e.seq WHERE m.task_id = task_loop.task_id AND e.attrs <> ''), '');

UPDATE task_loop SET hook_starts = (SELECT COUNT(*) FROM events e WHERE e.task_id = task_loop.task_id
    AND e.type = 'hook_started'
    AND e.seq > COALESCE((SELECT seq FROM merged_last m WHERE m.task_id = task_loop.task_id), 0));

UPDATE task_loop SET (hook_status, hook_detail) = (SELECT e.type, e.detail FROM events e
    WHERE e.task_id = task_loop.task_id AND e.type IN ('hook_started', 'hook_finished', 'hook_failed')
    AND e.seq > COALESCE((SELECT seq FROM merged_last m WHERE m.task_id = task_loop.task_id), 0)
    ORDER BY e.seq DESC LIMIT 1)
WHERE EXISTS (SELECT 1 FROM events e WHERE e.task_id = task_loop.task_id
    AND e.type IN ('hook_started', 'hook_finished', 'hook_failed')
    AND e.seq > COALESCE((SELECT seq FROM merged_last m WHERE m.task_id = task_loop.task_id), 0));

DROP TABLE merged_last;

-- Each verify note: a step or an outcome, from the attrs or, without attrs, from the legacy "verify: " detail.
CREATE TEMP TABLE verify_notes AS
SELECT seq, task_id, run_id, step, outcome FROM (
    SELECT seq, task_id, run_id,
        CASE WHEN attrs <> '' THEN json_extract(attrs, '$.verify_step')
            WHEN detail GLOB 'verify: *' AND substr(detail, 9) NOT IN ('pass', 'fail', 'timeout', 'busy')
            THEN substr(detail, 9) END AS step,
        CASE WHEN attrs <> '' THEN json_extract(attrs, '$.verify_outcome')
            WHEN detail GLOB 'verify: *' AND substr(detail, 9) IN ('pass', 'fail', 'timeout', 'busy')
            THEN substr(detail, 9) END AS outcome
    FROM events WHERE type = 'progress')
WHERE (step IS NULL) <> (outcome IS NULL)
    AND (outcome IS NULL OR outcome IN ('pass', 'fail', 'timeout', 'busy'));

UPDATE task_loop SET verify_step = COALESCE((SELECT v.step FROM verify_notes v
    WHERE v.task_id = task_loop.task_id AND v.step IS NOT NULL
    AND v.seq > COALESCE((SELECT MAX(o.seq) FROM verify_notes o
        WHERE o.task_id = task_loop.task_id AND o.outcome IS NOT NULL), 0)
    ORDER BY v.seq DESC LIMIT 1), '');

CREATE TEMP TABLE verify_ends AS
SELECT v.task_id, v.seq, v.outcome FROM verify_notes v
WHERE v.outcome IN ('pass', 'fail', 'timeout') AND v.seq = (SELECT MAX(o.seq) FROM verify_notes o
    WHERE o.task_id = v.task_id AND o.outcome IN ('pass', 'fail', 'timeout'));

UPDATE task_loop SET
    failed_outcome = (SELECT d.outcome FROM verify_ends d WHERE d.task_id = task_loop.task_id),
    failed_step = COALESCE((SELECT v.step FROM verify_notes v JOIN verify_ends d ON d.task_id = v.task_id
        WHERE v.task_id = task_loop.task_id AND v.step IS NOT NULL AND v.seq < d.seq
        AND v.seq > COALESCE((SELECT MAX(o.seq) FROM verify_notes o WHERE o.task_id = d.task_id
            AND o.outcome IS NOT NULL AND o.seq < d.seq), 0)
        ORDER BY v.seq DESC LIMIT 1), '')
WHERE task_id IN (SELECT task_id FROM verify_ends WHERE outcome IN ('fail', 'timeout'));

DROP TABLE verify_ends;

UPDATE runs SET verify_outcome = COALESCE((SELECT v.outcome FROM verify_notes v
    WHERE v.run_id = runs.id AND v.outcome IS NOT NULL ORDER BY v.seq DESC LIMIT 1), '');

DROP TABLE verify_notes;

UPDATE task_loop SET run_errors = (SELECT json_group_array(json_object('run', run_id, 'detail', detail)) FROM (
    SELECT * FROM (SELECT seq, run_id, detail FROM events e WHERE e.task_id = task_loop.task_id
        AND e.type = 'run_state' AND (detail GLOB 'stalled: *' OR detail GLOB 'spawn failed *'
            OR detail GLOB 'worker timeout: no heartbeat or result for *' OR detail GLOB 'rolled over: *'
            OR detail GLOB 'nudge to *')
        ORDER BY seq DESC LIMIT 5) ORDER BY seq));
UPDATE task_loop SET run_errors = '' WHERE run_errors = '[]';

UPDATE runs SET
    result_seq = COALESCE((SELECT MAX(seq) FROM events e WHERE e.task_id = runs.task_id AND e.run_id = runs.id AND e.type = 'result_reported'), 0),
    state_seq = COALESCE((SELECT MAX(seq) FROM events e WHERE e.task_id = runs.task_id AND e.run_id = runs.id AND e.type = 'run_state'), 0),
    progress = COALESCE((SELECT detail FROM events e WHERE e.task_id = runs.task_id AND e.run_id = runs.id AND e.type = 'progress'
        ORDER BY seq DESC LIMIT 1), '');
