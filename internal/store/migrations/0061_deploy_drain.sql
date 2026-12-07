-- The deploy drain: one row while `fanin deploy drain --for` holds new spawns back (see SCENARIOS DP-17).

CREATE TABLE deploy_drain (
    id           INTEGER PRIMARY KEY CHECK (id = 1),
    started_at   INTEGER NOT NULL,
    ends_at      INTEGER NOT NULL
);
