-- The owner's "start now" on a fix-lane task: it dispatches ahead of every queued task, past the serial rule and a
-- full fix lane; cleared once the task leaves queued (see SCENARIOS CH-63, OA-95).

ALTER TABLE tasks ADD COLUMN start_now INTEGER NOT NULL DEFAULT 0;
