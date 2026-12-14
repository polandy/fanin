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

**VU-10**
- Given: a project with `verify_run`, a skill with feature files on the base branch, and stored runs.
- Then: `GET /api/v1/projects/{p}/verify` lists each feature with name, file, paths, sub-features, user path, gotchas and its newest driven result (a skipped result is not one), `gaps.never_verified` names the features without a result, `gaps.unmapped` the code files of the base that no feature covers (docs and skill files never count; at most 200 shown, `unmapped_total` counts all).
- Source: owner task fanin-177. Test: `internal/verifyview/verifyview_test.go`, `internal/api/verify_views_route_test.go` (golden files `verify.project.*`). Mark: CHANGES (new).

**VU-11**
- Given: a project without a `verify_run` block, or an unknown project.
- Then: the project, task and history views answer 200 with `configured: false` and the message "not configured"; an unknown project is 404; no git runs.
- Source: owner task fanin-177. Test: `internal/verifyview/verifyview_test.go`, `internal/api/verify_views_route_test.go`. Mark: CHANGES (new).

**VU-12**
- Given: a task with no verify run, with a pass or fail, with `skill_broken`, a docs-only head, a bootstrap head, a head whose diff changes a feature file, or evidence the sweep removed.
- Then: `GET /api/v1/tasks/{id}/verify` answers `never_verified` or the newest run: mode (`run`, `docs_only`, `bootstrap`), touched features from the diff, driven features, verdict, reasons, manifest entries with evidence URLs, and the map source (`head` when the diff changes a feature file, else `base`); swept evidence is flagged and lists no files. An unknown task is 404, a malformed id 400.
- Source: owner task fanin-177. Test: `internal/verifyview/verifyview_test.go`, `internal/api/verify_views_route_test.go` (golden files `verify.task.*`). Mark: CHANGES (new).

**VU-13**
- Given: runs of one feature with passes, fails and skips.
- Then: `GET /api/v1/projects/{p}/verify/features/{name}/history` lists the newest `limit` runs (default 20, 1 to 200, else 400); a run is a regression when the feature failed in it and its next older driven result passed, a skip neither is one nor breaks the comparison; `regression` is that flag of the newest driven run. A feature with no runs lists none when the base map names it, else 404.
- Source: owner task fanin-177. Test: `internal/verifyview/verifyview_test.go`, `internal/api/verify_views_route_test.go` (golden file `verify.history`). Mark: CHANGES (new).

**VU-14**
- Given: a run whose manifest lists a terminal capture, a screenshot and an unsupported type.
- Then: `GET /api/v1/verify/runs/{run}/evidence/{name}` serves a listed file with the content type of its kind (terminal captures `text/plain` whatever the extension), `X-Content-Type-Options: nosniff`, a sandboxing CSP and `no-store`; a type outside the allow-list is 415; the read token is required.
- Source: owner task fanin-177. Test: `internal/api/verify_evidence_route_test.go`, `internal/verifyview/verifyview_test.go`. Mark: CHANGES (new).

**VU-15**
- Given: a request for a path outside the evidence directory, a file the manifest does not list, a file whose size or sha256 differs from the manifest, a symlink out of the directory, an unknown run, or a directory the sweep removed.
- Then: traversal, an unlisted file, a symlink and an unknown run are 404 and nothing outside the manifest is served; a size or hash mismatch is 500 without the content; a removed directory is 404 "evidence swept".
- Source: owner task fanin-177. Test: `internal/api/verify_evidence_route_test.go`, `internal/verifyview/verifyview_test.go`. Mark: CHANGES (new).

**VU-16**
- Given: git that cannot resolve the base or list its tree, a skill without a valid feature file, a diff that cannot be read, a store read that fails, or an API without the views service.
- Then: the view answers 500 (the service missing: 500) naming the fix; it never answers an empty gap list.
- Source: owner task fanin-177. Test: `internal/verifyview/verifyview_test.go`, `internal/api/verify_views_route_test.go`. Mark: CHANGES (new).

**VU-17**
- Given: stored runs of a project with `verify_run`.
- Then: each `snapshot.board` project carries `verify` with the number of features whose newest driven result failed and the newest run; a project without `verify_run`, or an API without the service, has none; an unreadable store fails the snapshot.
- Source: owner task fanin-177. Test: `internal/verifyview/verifyview_test.go`, `internal/api/verify_views_route_test.go`. Mark: CHANGES (new).

**VU-18**
- Given: repeated project views of one base commit, then a base that moved.
- Then: the base tree is listed once per base commit and listed again for the new one.
- Source: owner task fanin-177. Test: `internal/verifyview/verifyview_test.go`. Mark: CHANGES (new).

**VU-19**
- Given: several rows of one run and rows of another.
- Then: `Store.VerifyRunsByRun` returns the run's rows newest first; an empty run is `ErrInvalid`.
- Source: owner task fanin-177. Test: `internal/store/verifyrun_test.go`. Mark: CHANGES (new).

**VU-20**
- Given: the embedded web tree.
- Then: `/ui/verify.js` is served as JavaScript, `/ui/verify.css` as CSS, and `index.html` links the stylesheet.
- Source: owner task fanin-177. Test: `internal/api/web_routes_test.go`. Mark: CHANGES (new).

**VU-21**
- Given: every `.js` file of the web tree.
- Then: none uses `innerHTML`, `outerHTML`, `insertAdjacentHTML`, `document.write` or `createContextualFragment`; text is always set as text.
- Source: owner task fanin-177. Test: `internal/api/web_routes_test.go`. Mark: CHANGES (new).

**VU-22**
- Given: a board project with a `verify` summary.
- Then: its lane head (desktop) and expanded card (phone) carry a link to `#verify/<project>` reading "verify N failing" or the last verdict.
- Source: owner task fanin-177. Test: `scripts/render/verify.test.js`. Mark: CHANGES (new).

**VU-23**
- Given: `#verify/<project>` of a configured project.
- Then: KPIs, the feature tree with fold state, a skill_broken banner, the coverage gaps and no command button; all text is set as text.
- Source: owner task fanin-177. Test: `scripts/render/verify.test.js`. Mark: CHANGES (new).

**VU-24**
- Given: a project without `verify_run`, or an unknown project.
- Then: the unconfigured empty state, or the API's "unknown project" message.
- Source: owner task fanin-177. Test: `scripts/render/verify.test.js`. Mark: CHANGES (new).

**VU-25**
- Given: `#task/<id>` of a task with a verify run.
- Then: a verify block with verdict, driven features, reasons, lazy screenshots with alt text, terminal captures in a `<pre>` and side-effect files as a table.
- Source: owner task fanin-177. Test: `scripts/render/verify.test.js`. Mark: CHANGES (new).

**VU-26**
- Given: a task whose evidence was swept, a bootstrap run, or a skill_broken verdict.
- Then: the block shows the "evidence swept" box, the bootstrap-exempt pill, or the skill_broken banner.
- Source: owner task fanin-177. Test: `scripts/render/verify.test.js`. Mark: CHANGES (new).

**VU-27**
- Given: `#verify/<project>/<feature>` with several runs and a regression.
- Then: a strip with the oldest run left, the regression outlined and a run list newest first linking to `#task/<id>`.
- Source: owner task fanin-177. Test: `scripts/render/verify.test.js`. Mark: CHANGES (new).

**VU-28**
- Given: a feature history whose newest run is skill_broken.
- Then: the history says the skill, not the head, failed.
- Source: owner task fanin-177. Test: `scripts/render/verify.test.js`. Mark: CHANGES (new).

**VU-29**
- Given: an open verify view and a new `snapshot.last_seq`.
- Then: the view reads its data again and repaints.
- Source: owner task fanin-177. Test: `scripts/render/verify.test.js`. Mark: CHANGES (new).
