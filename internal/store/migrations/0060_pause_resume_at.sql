-- A pause with an expiry keeps its deadline; the scheduler resumes the project then (see SCENARIOS FP-13).

ALTER TABLE project_pauses ADD COLUMN resume_at INTEGER;
