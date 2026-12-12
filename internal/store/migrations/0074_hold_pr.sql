-- The release PR a release hold waits for; 0 for the other kinds (SCENARIOS MG-31).
ALTER TABLE holds ADD COLUMN pr INTEGER NOT NULL DEFAULT 0;
