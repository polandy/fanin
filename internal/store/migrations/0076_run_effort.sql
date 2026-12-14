-- The reasoning effort a run was raised to in its warm session (SCENARIOS AW-58); empty before the step.
ALTER TABLE runs ADD COLUMN effort TEXT NOT NULL DEFAULT '';
