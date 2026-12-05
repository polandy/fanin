-- USD-equivalent at list price per ledger row; NULL when the model had no price on the day (SCENARIOS OB-13).

ALTER TABLE token_usage ADD COLUMN usd_eq REAL;
