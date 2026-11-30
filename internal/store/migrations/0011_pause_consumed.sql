-- A consumed pause stays as a row with consumed_at, so the stop survives a restart until resume (see SCENARIOS FP-2).

ALTER TABLE project_pauses ADD COLUMN consumed_at INTEGER;
