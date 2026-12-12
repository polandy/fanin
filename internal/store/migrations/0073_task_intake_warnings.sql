-- The thin-task findings intake recorded for the task, a JSON list of {code, message} (SCENARIOS IN-14).
ALTER TABLE tasks ADD COLUMN intake_warnings TEXT NOT NULL DEFAULT '[]';
