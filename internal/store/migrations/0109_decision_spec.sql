-- Where a decision stands in the spec: the file and the section anchor (SCENARIOS AC-36).
ALTER TABLE decisions ADD COLUMN spec_path TEXT NOT NULL DEFAULT '';
ALTER TABLE decisions ADD COLUMN spec_anchor TEXT NOT NULL DEFAULT '';
