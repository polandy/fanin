-- A disarmed timer is deleted instead of kept (SCENARIOS SQ-35): drop the disarmed rows and the column that marked them.

DELETE FROM timers WHERE disarmed_at <> 0;
DROP INDEX timers_due;
ALTER TABLE timers DROP COLUMN disarmed_at;
CREATE INDEX timers_due ON timers (due_at, id);
