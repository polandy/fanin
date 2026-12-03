-- The typed attributes of an event as JSON with sorted keys, empty for an event without any (SCENARIOS EA-1).
ALTER TABLE events ADD COLUMN attrs TEXT NOT NULL DEFAULT '';
