-- The merge line of each project (SCENARIOS MG-44): a gating task keeps its place until its state changes.
CREATE TABLE merge_turns (
    task_id     TEXT PRIMARY KEY,
    project     TEXT NOT NULL,
    position    INTEGER NOT NULL,
    entered_at  INTEGER NOT NULL,
    turn_since  INTEGER,
    parked      INTEGER NOT NULL DEFAULT 0,
    synced_head TEXT NOT NULL DEFAULT '',
    head        TEXT NOT NULL DEFAULT '',
    config      TEXT NOT NULL DEFAULT '',
    go          INTEGER NOT NULL DEFAULT 0,
    UNIQUE (project, position)
) STRICT;

CREATE TRIGGER merge_turns_leave AFTER UPDATE OF state ON tasks WHEN NEW.state <> 'gating'
BEGIN
    DELETE FROM merge_turns WHERE task_id = NEW.id;
END;

-- The green head the owner is asked about; ready_head holds only a head that may merge (SCENARIOS MG-50).
ALTER TABLE task_loop ADD COLUMN asked_head TEXT NOT NULL DEFAULT '';
