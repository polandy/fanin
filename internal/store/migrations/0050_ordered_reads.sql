-- Indexes in the ORDER BY of the scheduler's per-step reads, so SQLite reads them in order instead of sorting.

CREATE INDEX tasks_project_created ON tasks (project, created_at, id);
CREATE INDEX tasks_created ON tasks (created_at, id);
DROP INDEX timers_due;
CREATE INDEX timers_due ON timers (disarmed_at, due_at, id);
CREATE INDEX holds_project_created ON holds (project, lifted_at, created_at, id);
CREATE INDEX holds_open ON holds (lifted_at, created_at, id);
CREATE INDEX owner_questions_open ON owner_questions (answered_at, asked_at);
CREATE INDEX leases_taken ON leases (taken_at, task_id, kind);
