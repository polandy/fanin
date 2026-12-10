-- Failed applications of a store event by the scheduler, so a quarantine survives a restart (SCENARIOS RP-32).
CREATE TABLE event_failures (
    seq        INTEGER PRIMARY KEY,
    project    TEXT NOT NULL,
    attempts   INTEGER NOT NULL,
    last_error TEXT NOT NULL
);
