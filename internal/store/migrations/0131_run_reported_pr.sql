-- The PR a run reported with done_pr; a later result of the run leaves it (SCENARIOS MG-41).
ALTER TABLE runs ADD COLUMN reported_pr INTEGER NOT NULL DEFAULT 0;
UPDATE runs SET reported_pr = json_extract(result, '$.PR')
WHERE json_valid(result) AND json_extract(result, '$.Kind') = 'done_pr' AND json_extract(result, '$.PR') > 0;
