-- The PR head of the last gate turn started for the task (see SCENARIOS GH-39, GH-43).

ALTER TABLE task_loop ADD COLUMN gated_head TEXT NOT NULL DEFAULT '';
