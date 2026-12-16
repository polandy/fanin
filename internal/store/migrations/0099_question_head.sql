-- The PR head a gated question was asked for; its Go binds to that head and is refused once the head moved
-- (see SCENARIOS MG-16, MG-34).

ALTER TABLE owner_questions ADD COLUMN head TEXT NOT NULL DEFAULT '';
