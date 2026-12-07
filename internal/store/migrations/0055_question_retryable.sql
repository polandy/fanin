-- Whether a retry can clear the cause an owner question is about (see SCENARIOS OA-25); open questions fail closed.

ALTER TABLE owner_questions ADD COLUMN retryable INTEGER NOT NULL DEFAULT 0;
