-- Owner touches per task (SCENARIOS SF-59): the count, the steering count and the touches by cause and kind. The facts
-- version rises with this change, so the first start re-derives every task and fills them.
ALTER TABLE task_facts ADD COLUMN owner_touches INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_facts ADD COLUMN owner_steers INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_facts ADD COLUMN touch_causes TEXT NOT NULL DEFAULT '{}';
ALTER TABLE task_facts ADD COLUMN touch_kinds TEXT NOT NULL DEFAULT '{}';
