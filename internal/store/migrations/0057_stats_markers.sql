-- Change markers of the stats before/after compare (SCENARIOS SF-37): a release, a behaviour config change or a
-- manual note at a point in time. ref is the build a release marker was made for; it is empty for the others.
CREATE TABLE stats_markers (
    id    INTEGER PRIMARY KEY AUTOINCREMENT,
    at    INTEGER NOT NULL,
    kind  TEXT    NOT NULL CHECK (kind IN ('release', 'config', 'manual')),
    label TEXT    NOT NULL,
    ref   TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX stats_markers_at ON stats_markers (at, id);
