-- The facts the owner's auto answer, the arbiter and the late result pass decide on, so none reads the event log
-- (see SCENARIOS OA-89, OA-90).

ALTER TABLE task_loop ADD COLUMN auto_answers INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_loop ADD COLUMN arbiter_rulings INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN late_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN late_decided_seq INTEGER NOT NULL DEFAULT 0;

UPDATE task_loop SET
    auto_answers = (SELECT COUNT(*) FROM events e WHERE e.task_id = task_loop.task_id AND e.type = 'auto_answered'),
    arbiter_rulings = (SELECT COUNT(*) FROM events e WHERE e.task_id = task_loop.task_id AND e.type = 'arbiter_ruled');

UPDATE runs SET
    late_seq = COALESCE((SELECT MAX(e.seq) FROM events e WHERE e.run_id = runs.id AND e.type = 'late_result'), 0),
    late_decided_seq = COALESCE((SELECT MAX(e.seq) FROM events e WHERE e.run_id = runs.id AND e.type = 'reconciled'
        AND (instr(e.detail, 'late result adopted: ') = 1
            OR instr(e.detail, 'late result superseded by a newer result, dropped: ') = 1
            OR instr(e.detail, 'late result kept, not adopted: ') = 1
            OR instr(e.detail, 'late result of a reported run, owner asked: ') = 1)), 0);
