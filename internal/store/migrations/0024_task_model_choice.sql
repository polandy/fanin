-- Labels and the upgrade flag feed the model rules; the chosen model and its rule are kept so a restart or hand-over
-- keeps them (see SCENARIOS MC-1, MC-5).

ALTER TABLE tasks ADD COLUMN labels TEXT NOT NULL DEFAULT '[]';
ALTER TABLE tasks ADD COLUMN upgrade INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN chosen_model TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN model_rule TEXT NOT NULL DEFAULT '';
