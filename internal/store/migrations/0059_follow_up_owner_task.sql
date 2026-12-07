-- A queued review follow-up spawns with its own prompt, never through the todo picker (SCENARIOS OC-45).
UPDATE tasks SET owner_task = 1
WHERE owner_task = 0 AND state = 'queued' AND title LIKE 'follow-up: %' AND prompt LIKE '%Raised by the review of PR #%';
