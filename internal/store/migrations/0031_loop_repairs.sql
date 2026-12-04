-- The reconcile repairs of a task per reason as JSON, so a restart keeps the bound (see SCENARIOS WD-16).

ALTER TABLE task_loop ADD COLUMN repairs TEXT NOT NULL DEFAULT '';
