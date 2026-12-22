-- Runs stored before SCENARIOS SF-63 have no host; every one ran on the local host. Facts of pruned tasks are not
-- derived again, so they are filled here too.
UPDATE runs SET host = 'local' WHERE host = '';
UPDATE run_facts SET host = 'local' WHERE host = '';
UPDATE slot_spans SET host = 'local' WHERE host = '';
