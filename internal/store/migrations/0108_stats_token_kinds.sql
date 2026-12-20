-- Backfill the token rollup metrics the long stats windows read (SCENARIOS SF-54): tokens_kind and tokens_unpriced
-- (raw tokens by model and kind) and usd_eq (micro-USD of priced rows by model), from the ledger, which has no
-- retention. Hours from the compaction mark on go to stats_hourly, earlier ones to stats_daily, as model.Rollup does.

DELETE FROM stats_hourly WHERE metric IN ('tokens_kind', 'tokens_unpriced', 'usd_eq');
DELETE FROM stats_daily WHERE metric IN ('tokens_kind', 'tokens_unpriced', 'usd_eq');

CREATE TEMP TABLE token_kind_rows AS
SELECT u.at, u.project, u.model, k.kind,
    CASE k.kind WHEN 'input' THEN u.input_tokens WHEN 'cache_write' THEN u.cache_creation_tokens
        WHEN 'cache_read' THEN u.cache_read_tokens ELSE u.output_tokens END AS n,
    u.usd_eq IS NULL AS unpriced
FROM token_usage u
CROSS JOIN (SELECT 'input' AS kind UNION ALL SELECT 'cache_write' UNION ALL SELECT 'cache_read'
    UNION ALL SELECT 'output') k;

INSERT INTO stats_hourly (hour, project, metric, dimension, sum, count)
SELECT at - at % 3600000000000, project, 'tokens_kind', model || '/' || kind, SUM(n), COUNT(*)
FROM token_kind_rows WHERE n > 0 AND at >= (SELECT compacted_to FROM stats_state WHERE id = 1) GROUP BY 1, 2, 4
UNION ALL
SELECT at - at % 3600000000000, project, 'tokens_unpriced', model || '/' || kind, SUM(n), COUNT(*)
FROM token_kind_rows WHERE n > 0 AND unpriced AND at >= (SELECT compacted_to FROM stats_state WHERE id = 1)
GROUP BY 1, 2, 4
UNION ALL
SELECT at - at % 3600000000000, project, 'usd_eq', model, SUM(CAST(ROUND(usd_eq * 1000000) AS INTEGER)), COUNT(*)
FROM token_usage WHERE usd_eq IS NOT NULL AND at >= (SELECT compacted_to FROM stats_state WHERE id = 1)
GROUP BY 1, 2, 4;

INSERT INTO stats_daily (day, project, metric, dimension, sum, count)
SELECT at - at % 86400000000000, project, 'tokens_kind', model || '/' || kind, SUM(n), COUNT(*)
FROM token_kind_rows WHERE n > 0 AND at < (SELECT compacted_to FROM stats_state WHERE id = 1) GROUP BY 1, 2, 4
UNION ALL
SELECT at - at % 86400000000000, project, 'tokens_unpriced', model || '/' || kind, SUM(n), COUNT(*)
FROM token_kind_rows WHERE n > 0 AND unpriced AND at < (SELECT compacted_to FROM stats_state WHERE id = 1)
GROUP BY 1, 2, 4
UNION ALL
SELECT at - at % 86400000000000, project, 'usd_eq', model, SUM(CAST(ROUND(usd_eq * 1000000) AS INTEGER)), COUNT(*)
FROM token_usage WHERE usd_eq IS NOT NULL AND at < (SELECT compacted_to FROM stats_state WHERE id = 1)
GROUP BY 1, 2, 4;

DROP TABLE token_kind_rows;
