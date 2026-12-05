## 32. Store

**SQ-1**
- Each store connection keeps one prepared statement per query text, so a repeated query is parsed once. A query run
  again while its earlier rows are still open, a multi-statement exec and any query past `maxCachedStmts` kept
  statements run unkept, and all answer as before. A statement that does not prepare is an error and is not kept.
  `Close` finalizes the kept statements.
- Source: —. Test: `internal/store/stmtcache_test.go`. Mark: CHANGES (new).

**SQ-2**
- `store.ReadOnly()` opens the database in SQLite read-only mode and never migrates. When the stored schema version
  equals the build's latest migration, `Open` succeeds and the store reads.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/readonly_test.go`. Mark: CHANGES (new).

**SQ-3**
- A read-only `Open` of a database with pending migrations returns `store.ErrSchemaMismatch` naming both versions
  and the fix (start fanind once to migrate); the stored schema version is unchanged.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/readonly_test.go`. Mark: CHANGES (new).

**SQ-4**
- A read-only `Open` of a database with a newer schema than the build knows returns `store.ErrSchemaMismatch`
  (upgrade fanin and fanind together); a database file that does not exist is an error, not a created file.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/readonly_test.go`. Mark: CHANGES (new).

**SQ-5**
- A write through a read-only store returns SQLite's read-only error, wrapped; it is never a silent no-op.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/readonly_test.go`. Mark: CHANGES (new).

**SQ-6**
- The `fanin` CLI opens the store read-only: against a database at schema N-1 a command fails with the schema
  mismatch error and the stored version is still N-1 afterwards.
- Source: `docs/user/operation.md`. Test: `cmd/fanin/store_readonly_test.go`. Mark: CHANGES (new).

**SQ-7**
- Every `store.Open` call under `cmd/fanin` passes `store.ReadOnly()`; fanind is the only caller that migrates.
- Source: `docs/dev/spec/store.md`. Test: `cmd/fanin/store_readonly_test.go`. Mark: CHANGES (new).
