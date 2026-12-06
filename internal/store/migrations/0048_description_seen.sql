-- The fingerprint of the PR description a description-only review saw, so a restart keeps it (see SCENARIOS OC-30).

ALTER TABLE blocker_ledgers ADD COLUMN desc_seen TEXT NOT NULL DEFAULT '';
