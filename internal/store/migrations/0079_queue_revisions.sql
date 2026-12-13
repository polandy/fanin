-- A revision per project's queue (queued and paused tasks): every change to who is in it or to its pick order bumps
-- it, whatever code path wrote the task, so an Undo can tell that the queue changed meanwhile (SCENARIOS OA-61).

CREATE TABLE queue_revisions (
    project  TEXT    PRIMARY KEY,
    revision INTEGER NOT NULL
) STRICT;

CREATE TRIGGER queue_revision_insert AFTER INSERT ON tasks WHEN NEW.state IN ('queued', 'paused')
BEGIN
    INSERT INTO queue_revisions (project, revision) VALUES (NEW.project, 1)
        ON CONFLICT (project) DO UPDATE SET revision = revision + 1;
END;

CREATE TRIGGER queue_revision_delete AFTER DELETE ON tasks WHEN OLD.state IN ('queued', 'paused')
BEGIN
    INSERT INTO queue_revisions (project, revision) VALUES (OLD.project, 1)
        ON CONFLICT (project) DO UPDATE SET revision = revision + 1;
END;

CREATE TRIGGER queue_revision_update AFTER UPDATE OF state, rank, priority, fix_lane, after_ids, project ON tasks
WHEN (OLD.state IN ('queued', 'paused') OR NEW.state IN ('queued', 'paused'))
    AND (OLD.state IS NOT NEW.state OR OLD.rank IS NOT NEW.rank OR OLD.priority IS NOT NEW.priority
        OR OLD.fix_lane IS NOT NEW.fix_lane OR OLD.after_ids IS NOT NEW.after_ids OR OLD.project IS NOT NEW.project)
BEGIN
    INSERT INTO queue_revisions (project, revision) VALUES (OLD.project, 1)
        ON CONFLICT (project) DO UPDATE SET revision = revision + 1;
    INSERT INTO queue_revisions (project, revision) VALUES (NEW.project, 1)
        ON CONFLICT (project) DO UPDATE SET revision = revision + 1;
END;
