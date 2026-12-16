-- Token cost per merged task: tokens by model, fix rounds and the merged diff size (SCENARIOS SF-48); a facts rebuild fills them.
ALTER TABLE task_facts ADD COLUMN model_tokens TEXT NOT NULL DEFAULT '{}';
ALTER TABLE task_facts ADD COLUMN fix_rounds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_facts ADD COLUMN diff_lines INTEGER NOT NULL DEFAULT -1;
