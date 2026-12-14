-- A run whose hint is its task's prompt keeps no copy; Open empties the equal hints once, after this migration (SCENARIOS SQ-40).
ALTER TABLE runs ADD COLUMN hint_is_prompt INTEGER NOT NULL DEFAULT 0;
