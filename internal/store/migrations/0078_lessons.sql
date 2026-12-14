-- A project's lessons from review findings and milestone retros, one row per rule (SCENARIOS QL-25 to QL-30).

CREATE TABLE lessons (
  project     TEXT    NOT NULL,
  rule        TEXT    NOT NULL,
  text        TEXT    NOT NULL,
  layer       TEXT    NOT NULL,
  source      TEXT    NOT NULL,
  first_at    INTEGER NOT NULL,
  last_hit_at INTEGER NOT NULL,
  hits        INTEGER NOT NULL,
  archived_at INTEGER NOT NULL DEFAULT 0,
  proposal    TEXT    NOT NULL DEFAULT '',
  PRIMARY KEY (project, rule)
) STRICT;
