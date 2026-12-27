-- The permission mode a run started in and the calls fanind denied at once in it (SCENARIOS PM-18, PM-15). Older runs
-- keep an empty mode, which ran auto.
ALTER TABLE runs ADD COLUMN permission_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN permission_denials INTEGER NOT NULL DEFAULT 0;
