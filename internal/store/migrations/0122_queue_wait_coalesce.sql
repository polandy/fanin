-- A queue_waiting event that repeats the wait before it goes; each change and the newest per task stay (SCENARIOS SQ-53).
DELETE FROM events WHERE seq IN (SELECT seq FROM (
    SELECT seq, attrs, detail,
           lag(attrs)  OVER w AS prev_attrs,
           lag(detail) OVER w AS prev_detail,
           max(seq) OVER (PARTITION BY task_id) AS newest
    FROM events
    WHERE type_id = (SELECT id FROM event_types WHERE name = 'queue_waiting')
    WINDOW w AS (PARTITION BY task_id ORDER BY seq))
    WHERE prev_attrs IS attrs AND prev_detail IS detail AND seq <> newest);
DELETE FROM event_run_ids WHERE seq NOT IN (SELECT seq FROM events);
