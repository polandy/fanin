-- The PR head of the last gate turn started for the task (see SCENARIOS GH-38, GH-42).

ALTER TABLE task_loop ADD COLUMN gated_head TEXT NOT NULL DEFAULT '';
