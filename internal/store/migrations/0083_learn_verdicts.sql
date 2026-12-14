-- The verdict of a merged learn fix and the lineage of follow-up learn tasks (SCENARIOS LR-10 to LR-13).

ALTER TABLE learn_tasks ADD COLUMN kind TEXT NOT NULL DEFAULT 'fix';
ALTER TABLE learn_tasks ADD COLUMN parent TEXT NOT NULL DEFAULT '';
ALTER TABLE learn_tasks ADD COLUMN verdict TEXT NOT NULL DEFAULT '';
ALTER TABLE learn_tasks ADD COLUMN evaluations INTEGER NOT NULL DEFAULT 0;
ALTER TABLE learn_tasks ADD COLUMN evaluated_at INTEGER NOT NULL DEFAULT 0;

ALTER TABLE learn_entries ADD COLUMN evaluations INTEGER NOT NULL DEFAULT 0;
ALTER TABLE learn_entries ADD COLUMN evaluated_at INTEGER NOT NULL DEFAULT 0;
