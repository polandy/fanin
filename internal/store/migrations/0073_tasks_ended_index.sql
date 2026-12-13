-- Pages the ended tasks of a state newest first by (finished_at, id) (SCENARIOS AC-13).
CREATE INDEX tasks_state_finished ON tasks (state, COALESCE(NULLIF(state_since, 0), created_at), id);
