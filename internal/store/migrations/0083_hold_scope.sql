-- What lifts a ci hold: base (a green base or the fix merge) or branches (the fix merge only), and the open PRs a
-- branches hold covers as comma-separated numbers (SCENARIOS FX-2). Every existing hold keeps today's behaviour.
ALTER TABLE holds ADD COLUMN scope TEXT NOT NULL DEFAULT 'base';
ALTER TABLE holds ADD COLUMN prs TEXT NOT NULL DEFAULT '';
