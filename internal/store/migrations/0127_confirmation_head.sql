-- A go confirmation binds to the PR head it was asked for; an open go without one is ended (SCENARIOS OA-105, OA-108).
ALTER TABLE confirmations ADD COLUMN pr INTEGER NOT NULL DEFAULT 0;
ALTER TABLE confirmations ADD COLUMN head TEXT NOT NULL DEFAULT '';
UPDATE confirmations SET status = 'denied', closed_reason = 'stale: the go names no PR head; ask for a new go'
  WHERE status = 'pending' AND action = 'go' AND head = '';
