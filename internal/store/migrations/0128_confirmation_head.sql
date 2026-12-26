-- A go confirmation binds to its PR and head; an open go without a head is ended as stale (SCENARIOS OA-106, OA-109).
ALTER TABLE confirmations ADD COLUMN pr INTEGER NOT NULL DEFAULT 0;
ALTER TABLE confirmations ADD COLUMN head TEXT NOT NULL DEFAULT '';
UPDATE confirmations SET status = 'denied', closed_reason = 'stale: the go names no PR head; ask for a new go'
  WHERE status = 'pending' AND action = 'go' AND head = '';
