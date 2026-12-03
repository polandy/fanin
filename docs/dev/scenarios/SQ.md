## 32. Store

**SQ-1**
- Each store connection keeps one prepared statement per query text, so a repeated query is parsed once. A query run
  again while its earlier rows are still open, a multi-statement exec and any query past `maxCachedStmts` kept
  statements run unkept, and all answer as before. A statement that does not prepare is an error and is not kept.
  `Close` finalizes the kept statements.
- Source: —. Test: `internal/store/stmtcache_test.go`. Mark: CHANGES (new).
