-- Who asked for a confirmation, and what was done about it (SCENARIOS UT-1).
ALTER TABLE confirmations ADD COLUMN requested_by TEXT NOT NULL DEFAULT 'api';
ALTER TABLE confirmations ADD COLUMN approves_now INTEGER NOT NULL DEFAULT 0;
ALTER TABLE confirmations ADD COLUMN reminded_at INTEGER;
ALTER TABLE confirmations ADD COLUMN dismissed_at INTEGER;
