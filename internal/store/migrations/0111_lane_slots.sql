-- The recorded occupants of a project's lanes: a task holds at most one lane slot, taken with its run's start and
-- released with its move to a parked or ended state, each in that transaction (SCENARIOS FX-4, FX-5).

CREATE TABLE lane_slots (
    task_id TEXT    PRIMARY KEY,
    project TEXT    NOT NULL,
    lane    TEXT    NOT NULL,
    since   INTEGER NOT NULL
) STRICT;

CREATE INDEX lane_slots_project_lane ON lane_slots (project, lane);

-- The fix-lane tasks that run or gate keep their slot; a queued one takes it again when it starts.
INSERT INTO lane_slots (task_id, project, lane, since)
SELECT id, project, 'fix', state_since FROM tasks WHERE fix_lane = 1 AND state IN ('running', 'gating');
