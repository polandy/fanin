-- A verify or push a drain refused or cut, which fanind runs again once after the restart (see SCENARIOS RP-60).
CREATE TABLE drain_repeats (
    run_id      TEXT NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    kind        TEXT NOT NULL CHECK (kind IN ('verify', 'push')),
    head        TEXT NOT NULL,
    branch      TEXT NOT NULL DEFAULT '',
    title       TEXT NOT NULL DEFAULT '',
    body        TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    started_at  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (run_id, kind)
);
