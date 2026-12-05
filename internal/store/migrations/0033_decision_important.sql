-- Decisions a worker flagged for the owner's review first (see SCENARIOS OA-46).

ALTER TABLE decisions ADD COLUMN important INTEGER NOT NULL DEFAULT 0;
