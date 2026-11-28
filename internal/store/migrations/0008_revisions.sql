-- Optimistic writes: a task row's revision, and the task revision an owner question was asked at (see SCENARIOS OA-9, OA-10).

ALTER TABLE tasks ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE owner_questions ADD COLUMN task_revision INTEGER NOT NULL DEFAULT 0;
