-- Milestones: a project's increments, and each task's milestone and size class (see SCENARIOS MS-1 to MS-14).

CREATE TABLE milestones (
  id           TEXT    PRIMARY KEY,
  project      TEXT    NOT NULL,
  title        TEXT    NOT NULL,
  goal         TEXT    NOT NULL,
  state        TEXT    NOT NULL,
  report       TEXT    NOT NULL DEFAULT '',
  rounds       INTEGER NOT NULL DEFAULT 0,
  retro        TEXT    NOT NULL DEFAULT '',
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL,
  activated_at INTEGER NOT NULL DEFAULT 0,
  closed_at    INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX milestones_project ON milestones (project, created_at);
CREATE UNIQUE INDEX milestones_one_open ON milestones (project) WHERE state IN ('active', 'accepting', 'accepted');

ALTER TABLE tasks ADD COLUMN milestone TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN size TEXT NOT NULL DEFAULT '';
CREATE INDEX tasks_milestone ON tasks (milestone) WHERE milestone != '';
