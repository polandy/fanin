-- The last gate reading of a gating task, the phase it gives and since when that phase holds (SCENARIOS GH-84 to GH-87).
CREATE TABLE task_gate (
    task_id    TEXT    PRIMARY KEY,
    head       TEXT    NOT NULL,
    gate_phase TEXT    NOT NULL,
    since      INTEGER NOT NULL,
    read_at    INTEGER NOT NULL,
    reading    TEXT    NOT NULL
);
