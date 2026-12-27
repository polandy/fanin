-- The worker kind a run started with, so the sessions of an endpoint are counted after a restart or a config change
-- (SCENARIOS LD-34); empty for a run started before.
ALTER TABLE runs ADD COLUMN worker_kind TEXT NOT NULL DEFAULT '';
