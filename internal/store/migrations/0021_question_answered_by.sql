-- Who closed an owner question: owner, pane or fanin; empty while open and for rows answered before
-- (see SCENARIOS UI-10).

ALTER TABLE owner_questions ADD COLUMN answered_by TEXT NOT NULL DEFAULT '';
