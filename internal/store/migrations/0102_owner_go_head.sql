-- The head the newest owner_go was given for, kept with go_seq so the restart reads no event (SCENARIOS RP-51).

ALTER TABLE task_loop ADD COLUMN owner_go_head TEXT NOT NULL DEFAULT '';

UPDATE task_loop SET owner_go_head = COALESCE((SELECT json_extract(e.attrs, '$.head') FROM events e
    WHERE e.seq = task_loop.go_seq AND e.attrs <> ''), '')
WHERE go_seq > 0;
