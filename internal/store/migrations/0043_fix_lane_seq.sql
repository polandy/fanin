-- Place of a task in the fix lane's queue; 0 for a task outside the lane (SCENARIOS CH-21, CH-22).

ALTER TABLE tasks ADD COLUMN fix_lane_seq INTEGER NOT NULL DEFAULT 0;
UPDATE tasks SET fix_lane_seq = rowid WHERE fix_lane = 1;
