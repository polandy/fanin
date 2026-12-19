-- The task's lane in a serial_parallel lanes project: the owner's, else the one intake derived from its allowed_paths;
-- empty elsewhere (see SCENARIOS CH-64, CH-65).

ALTER TABLE tasks ADD COLUMN lane TEXT NOT NULL DEFAULT '';
