-- What resolved a worker decision (merge, task end, migration or the owner) and the merged PR (SCENARIOS OA-96..OA-98).

ALTER TABLE decisions ADD COLUMN resolved_by TEXT NOT NULL DEFAULT '';
ALTER TABLE decisions ADD COLUMN pr INTEGER NOT NULL DEFAULT 0;
