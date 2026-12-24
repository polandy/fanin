-- Where an archived task came from; empty for one archived before this column (SCENARIOS SF-88).
ALTER TABLE task_tombstones ADD COLUMN origin TEXT NOT NULL DEFAULT '';
