-- Slot occupancy per hour and host, derived from capacity_changed events and run_facts (SCENARIOS SF-11). The hour
-- is Unix nanoseconds in UTC; the seconds are slot-seconds. slot_horizon is the time the rows were computed up to.

CREATE TABLE slot_hourly (
    hour                INTEGER NOT NULL,
    host                TEXT    NOT NULL,
    busy_seconds        INTEGER NOT NULL,
    available_seconds   INTEGER NOT NULL,
    unreachable_seconds INTEGER NOT NULL,
    PRIMARY KEY (hour, host)
) STRICT;

ALTER TABLE stats_state ADD COLUMN slot_horizon INTEGER NOT NULL DEFAULT 0;
