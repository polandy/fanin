-- The PR head of the last gate turn started for the task (see SCENARIOS GH-34, GH-38).

ALTER TABLE task_loop ADD COLUMN gated_head TEXT NOT NULL DEFAULT '';
