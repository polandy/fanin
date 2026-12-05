-- Hourly and daily rollups of the facts (SCENARIOS SF-13 to SF-16). Buckets are Unix nanoseconds in UTC; an hour is
-- kept 90 days and then folded into its day. compacted_to is the first instant still kept hourly.

CREATE TABLE stats_hourly (
    hour      INTEGER NOT NULL,
    project   TEXT    NOT NULL,
    metric    TEXT    NOT NULL,
    dimension TEXT    NOT NULL,
    sum       INTEGER NOT NULL,
    count     INTEGER NOT NULL,
    PRIMARY KEY (hour, project, metric, dimension)
) STRICT;

CREATE TABLE stats_daily (
    day       INTEGER NOT NULL,
    project   TEXT    NOT NULL,
    metric    TEXT    NOT NULL,
    dimension TEXT    NOT NULL,
    sum       INTEGER NOT NULL,
    count     INTEGER NOT NULL,
    PRIMARY KEY (day, project, metric, dimension)
) STRICT;

ALTER TABLE stats_state ADD COLUMN compacted_to INTEGER NOT NULL DEFAULT 0;
