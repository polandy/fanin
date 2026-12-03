-- The caller a command acted for: owner, a proxy user, or empty for fanin's own events (SCENARIOS PA-2).
ALTER TABLE events ADD COLUMN actor TEXT NOT NULL DEFAULT '';
