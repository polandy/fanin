-- Per task: the main model, the fix rounds and the merged diff size, for the token use per merged PR (SCENARIOS SF-43).

ALTER TABLE task_facts ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE task_facts ADD COLUMN fix_rounds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_facts ADD COLUMN diff_lines INTEGER NOT NULL DEFAULT -1;
