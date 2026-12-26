-- A go confirmation binds to its PR and head; an open go without a head is ended as stale (SCENARIOS OA-106, OA-109).
ALTER TABLE confirmations ADD COLUMN pr INTEGER NOT NULL DEFAULT 0;
ALTER TABLE confirmations ADD COLUMN head TEXT NOT NULL DEFAULT '';
UPDATE confirmations SET status = 'denied', closed_reason = 'stale: the go names no PR head; ask for a new go'
  WHERE status = 'pending' AND action = 'go' AND head = '';
-- Whether the newest go was given on the ready verdict of its head; a go from before covers no owner finding (SCENARIOS MG-51).
ALTER TABLE task_loop ADD COLUMN go_covers INTEGER NOT NULL DEFAULT 0;
