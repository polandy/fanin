-- The billable-weighted token budget and the compaction count of a run (SCENARIOS AW-37, AW-38).

ALTER TABLE runs ADD COLUMN billable_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN compactions INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN compacting INTEGER NOT NULL DEFAULT 0;
