-- Whether the owner gave a question's answer; 0 for fanin's own closes and for rows written before
-- (see SCENARIOS AW-23).

ALTER TABLE owner_questions ADD COLUMN by_owner INTEGER NOT NULL DEFAULT 0;
