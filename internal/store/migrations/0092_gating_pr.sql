-- A task in gating or later carries its PR; backfill it from the newest gate_started event (SCENARIOS GH-81).
UPDATE tasks SET pr = CAST(substr((SELECT e.detail FROM events e WHERE e.task_id = tasks.id AND e.type = 'gate_started'
  AND e.detail LIKE '#%' ORDER BY e.seq DESC LIMIT 1), 2) AS INTEGER)
WHERE pr = 0 AND state IN ('gating', 'post_merge')
  AND EXISTS (SELECT 1 FROM events e WHERE e.task_id = tasks.id AND e.type = 'gate_started' AND e.detail LIKE '#%');
