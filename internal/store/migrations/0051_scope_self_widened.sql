-- fanind's own scope widenings: the files it added to each task, and who took a decision (see SCENARIOS SC-4, SC-5).

CREATE TABLE scope_self_widened (
  task_id TEXT NOT NULL,
  path    TEXT NOT NULL,
  PRIMARY KEY (task_id, path)
) STRICT;

ALTER TABLE decisions ADD COLUMN decided_by TEXT NOT NULL DEFAULT '';
