-- The result file a review or post-merge hook leaves for the next fanind start (see SCENARIOS RP-21 to RP-25).

ALTER TABLE leases ADD COLUMN result TEXT NOT NULL DEFAULT '';
