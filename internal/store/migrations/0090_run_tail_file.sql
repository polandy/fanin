-- The pane tail lives in tail.txt of the run directory; Open wrote the live tails there before this (SCENARIOS SQ-43).
ALTER TABLE runs DROP COLUMN tail;
