ALTER TABLE owner_questions ADD COLUMN cause TEXT NOT NULL DEFAULT 'other';
UPDATE owner_questions SET cause = 'transient' WHERE retryable = 1;
ALTER TABLE owner_questions DROP COLUMN retryable;
