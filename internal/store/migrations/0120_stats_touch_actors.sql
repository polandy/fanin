-- Owner touches per actor kind (SCENARIOS SF-73); the facts version rises with it, so the next start re-derives.
ALTER TABLE task_facts ADD COLUMN touch_actors TEXT NOT NULL DEFAULT '{}';
