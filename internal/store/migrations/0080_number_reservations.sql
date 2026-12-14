-- Numbers of a project's numbered series (migrations, ADRs) a task reserved through fanin_reserve (SCENARIOS CH-48).

CREATE TABLE number_reservations (
  project    TEXT    NOT NULL,
  series     TEXT    NOT NULL,
  number     INTEGER NOT NULL,
  task_id    TEXT    NOT NULL REFERENCES tasks (id),
  created_at INTEGER NOT NULL,
  PRIMARY KEY (project, series, number)
) STRICT;

CREATE INDEX number_reservations_task ON number_reservations (task_id);
