-- The task's newest event when fanind added the file: the cap counts the files of one fix round (SCENARIOS SC-39).
ALTER TABLE scope_self_widened ADD COLUMN seq INTEGER NOT NULL DEFAULT 0;
