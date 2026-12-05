-- The globs a scope question names for the task's allowed_paths, as a JSON array (see SCENARIOS SC-3).

ALTER TABLE owner_questions ADD COLUMN widen_paths TEXT NOT NULL DEFAULT '[]';
