## 53. Verify run record

Per-feature verify results and the `verify_runs` record ([spec](../spec/verify.md#per-feature-results-and-the-run-record), [store](../spec/store.md)).

**VU-1**
- Given: a verify run whose `verify.json` carries a `features` list (name, verdict `pass|fail|skipped`, reasons) that agrees with the run verdict, or none.
- Then: the list is parsed into `Result.FeatureResults`, stored with the run's row, and the status is posted as before; a `verify.json` without the list stays valid.
- Source: owner task fanin-177. Test: `internal/verify/record_test.go`. Mark: CHANGES (new).

**VU-2**
- Given: a `verify.json` whose run verdict contradicts its feature results (`pass` with a failed feature, `fail` with none).
- Then: `ErrUnreadable`, no status is posted and no row is stored.
- Source: owner task fanin-177. Test: `internal/verify/record_test.go`. Mark: CHANGES (new).

**VU-3**
- Given: a `verify.json` that is unparsable, or whose feature list names a feature outside the selected set, names one twice, has an unknown verdict or field, or fails a feature without reasons.
- Then: `ErrUnreadable`, no status, no row.
- Source: owner task fanin-177. Test: `internal/verify/record_test.go`. Mark: CHANGES (new).

**VU-4**
- Given: a verify run stored with `Store.RecordVerifyRun`.
- Then: it reads back whole (project, task, run, PR, head, base sha, verdict, features, evidence dir, created_at) by project, by task and by feature.
- Source: owner task fanin-177. Test: `internal/store/verifyrun_test.go`. Mark: CHANGES (new).

**VU-5**
- Given: several runs of one project, some reporting a feature.
- Then: each list is newest first and bounded: a limit above `model.VerifyRunsMax` is cut to it.
- Source: owner task fanin-177. Test: `internal/store/verifyrun_test.go`. Mark: CHANGES (new).

**VU-6**
- Given: a stored run whose evidence directory the sweep (SW-4) has removed.
- Then: the row is still listed, with `EvidenceGone` set at read time; a run without an evidence dir is never flagged. The flag is not stored.
- Source: owner task fanin-177. Test: `internal/store/verifyrun_test.go`. Mark: CHANGES (new).

**VU-7**
- Given: a run whose row cannot be written (store error), or whose base branch cannot be resolved.
- Then: `Verify` returns the error and posts no `fanin/verify` status.
- Source: owner task fanin-177. Test: `internal/verify/record_test.go`. Mark: CHANGES (new).

**VU-8**
- Given: `RecordVerifyRun` with no project, run or head, an unknown verdict or a bad feature; a list with limit 0 or an empty feature; a failing insert.
- Then: `ErrInvalid` naming the field and the fix, or the wrapped store error; nothing is stored.
- Source: owner task fanin-177. Test: `internal/store/verifyrun_test.go`. Mark: CHANGES (new).

**VU-9**
- Given: a docs-only or bootstrap head that gets a status without a run.
- Then: a `pass` row is stored with no features and no evidence dir.
- Source: owner task fanin-177. Test: `internal/verify/record_test.go`. Mark: CHANGES (new).
