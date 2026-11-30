-- The PR head a ready verdict under merge.policy go is for, and the head the owner's go was given for (see
-- SCENARIOS MG-12).

ALTER TABLE task_loop ADD COLUMN ready_head TEXT NOT NULL DEFAULT '';
ALTER TABLE task_loop ADD COLUMN go_head TEXT NOT NULL DEFAULT '';
