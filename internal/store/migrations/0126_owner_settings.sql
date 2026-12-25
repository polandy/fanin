-- The owner settings that win over the config file (docs/dev/spec/autopilot.md, Owner settings).
CREATE TABLE owner_settings (
    scope  TEXT NOT NULL,
    key    TEXT NOT NULL,
    value  TEXT NOT NULL,
    set_at INTEGER NOT NULL,
    PRIMARY KEY (scope, key)
) STRICT;
