-- The failed fanin review runs on one head, so a restart keeps the review cap (see SCENARIOS SP-18).

ALTER TABLE task_loop ADD COLUMN review_fail_head TEXT NOT NULL DEFAULT '';
ALTER TABLE task_loop ADD COLUMN review_fails INTEGER NOT NULL DEFAULT 0;
