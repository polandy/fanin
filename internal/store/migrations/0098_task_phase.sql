-- The task's phase, finer than its state; written in shadow mode with every state, loop state and lease change and
-- backfilled by fanind's first start (see docs/dev/spec/model.md "Task phases", SCENARIOS RP-45 to RP-48).

ALTER TABLE tasks ADD COLUMN phase TEXT NOT NULL DEFAULT '';
