-- A ci hold remembers the base head it opened for, so a lifted hold does not re-open for the same red run
-- (see SCENARIOS MG-8).

ALTER TABLE holds ADD COLUMN base_sha TEXT NOT NULL DEFAULT '';
