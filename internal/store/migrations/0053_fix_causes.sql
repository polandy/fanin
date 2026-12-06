-- The red cause each fix-lane task fixes and the lane task a duplicate waits behind (see SCENARIOS CH-38).

ALTER TABLE tasks ADD COLUMN duplicate_of TEXT NOT NULL DEFAULT '';

CREATE TABLE fix_causes (
  task_id   TEXT NOT NULL PRIMARY KEY,
  cause_key TEXT NOT NULL,
  tests     TEXT NOT NULL,
  files     TEXT NOT NULL
) STRICT;
