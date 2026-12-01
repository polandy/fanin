-- The terminal runtime a run's worker lives in; empty is herdr, as for rows written before (see SCENARIOS HC-17).

ALTER TABLE runs ADD COLUMN runtime TEXT NOT NULL DEFAULT '';
