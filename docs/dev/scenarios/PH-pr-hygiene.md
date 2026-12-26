## PR hygiene

fanind repairs in Go what needs no judgement before any review or nudge; no LLM call is made
([spec](spec/gate.md#pr-hygiene-scenarios-ph-1-to-ph-24)).

**PH-1**
- Given: a reported PR head whose title fails `<type>[(scope)][!]: <subject>` with a Conventional Commit type.
- Then: fanind sets the title to the task title (kept when it already matches, else `<type>: <task title>` with the
  type of the head branch, `feat` by default), reads the PR again and gates it; no worker is nudged.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`,
  `internal/forge/github/write_test.go`, `internal/forge/gitea/write_test.go`. Mark: CHANGES (new).

**PH-2**
- Given: a reported PR head whose branch is behind `origin/<base>` and has a worktree.
- Then: fanind merges `origin/<base>` into that worktree, pushes the branch, reads the PR again and runs the scope
  check and the gate on the new head. A current branch, or one without a worktree, is left alone.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`,
  `cmd/fanind/scope_test.go`. Mark: CHANGES (new).

**PH-3**
- Given: the base does not merge cleanly into the branch, or the merge fails for another reason.
- Then: a conflict of the merge hygiene started is aborted (`git merge --abort`; any other merge is PH-23) and nothing
  is pushed; the gate reads `CONFLICTING` and sends the one conflict nudge (CF-1, CF-2), confirmed first (CF-5, CF-6). Any other merge failure is an error that asks the owner.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`.
  Mark: CHANGES (new).

**PH-4**
- Given: the push of the merged base is refused twice (PH-7), or the title or the fetch fails (a worktree in use is
  PH-21 and PH-22, an unreadable one PH-24).
- Then: the failure is reported once (the task needs the owner, with the git or forge error): the head is not gated
  and no worker is nudged.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`.
  Mark: CHANGES (new).

**PH-5**
- Given: a PR whose remote head lacks `origin/<base>`, and a local branch that is behind the remote head or has
  commits it lacks; the PR may be continued by a task other than the one that opened it.
- Then: hygiene works in the worktree of the task that owns the PR now, fetches the branch, merges the remote head
  into the local branch (fast-forward when possible; never a reset or rebase) and only then merges `origin/<base>`
  and pushes. A conflict with the remote head is aborted like PH-3.
- Source: owner, honeycomb #526 (2026-12-04). Test: `internal/hygiene/hygiene_test.go`. Mark: CHANGES (new).

**PH-6**
- Given: `origin/<base>` is already an ancestor of the remote head.
- Then: hygiene does nothing: no merge, no push, no owner question.
- Source: owner, honeycomb #526 (2026-12-04). Test: `internal/hygiene/hygiene_test.go`. Mark: CHANGES (new).

**PH-7**
- Given: the push of the merged branch is rejected (non-fast-forward).
- Then: hygiene fetches again and repeats the sync once; a retry that finds the base already in the remote head is
  no error, and a second refusal is `ErrPush` (PH-4).
- Source: owner, honeycomb #526 (2026-12-04). Test: `internal/hygiene/hygiene_test.go`. Mark: CHANGES (new).

**PH-8**
- Given: a hygiene repair fails (typically the fetch: the owner merged the PR and the forge deleted the head branch).
- Then: fanind reads the PR once more. A merged PR ends the task like fanind's own merge, with `merged outside
  fanind: #<n>` (a `merged` event, the PR head as `head`, the post-merge hook once, clean-up); no owner question is
  asked. A closed unmerged or unreadable PR keeps PH-4: one `PR hygiene #<n>: …` question.
- Source: owner, 2026-12-07. Test: `internal/sched/hygiene_test.go`. Mark: CHANGES (new).

**PH-9**
- Given: a project sets `pr_title_pattern` (a regular expression) and/or `commit_trailers` (trailer keys).
- Then: both load; a pattern that does not compile, an empty pattern or list, a key that is no trailer token and a
  duplicate key (any case) are `ErrInvalid` naming the key and the fix.
- Source: owner task fanin-354 (2026-12-07). Test: `internal/config/pr_rules_test.go`. Mark: CHANGES (new).

**PH-10**
- Given: a reported PR head whose title fails `pr_title_pattern`, or whose commits lack a `commit_trailers` key.
- Then: before the gate, fanind nudges the worker once with the exact correction (`nudge-hygiene`), the task goes
  back to running, no gate verdict is recorded and the fix-round counter is unchanged.
- Source: owner task fanin-354 (2026-12-07). Test: `internal/hygiene/rules_test.go`, `internal/sched/hygiene_test.go`,
  `internal/prompt/worker_test.go`. Mark: CHANGES (new).

**PH-11**
- Given: a head that meets the configured rules, or a project with none.
- Then: no nudge; the head goes to scope and the gate as before. A correction the worker pushed gates on the next report.
- Source: owner task fanin-354 (2026-12-07). Test: `internal/hygiene/rules_test.go`, `internal/sched/hygiene_test.go`.
  Mark: CHANGES (new).

**PH-12**
- Given: a head still in violation after `sched.RuleNudges` hygiene nudges.
- Then: fanind stops nudging and gates the head; CI judges it as it would without the rule.
- Source: owner task fanin-354 (2026-12-07). Test: `internal/sched/hygiene_test.go`. Mark: CHANGES (new).

**PH-13**
- Given: a project with `pr_title_pattern` and/or `commit_trailers`.
- Then: the worker prompt names both rules in a `PR rules` block, so the worker sees them up front; a project
  without them gets no block.
- Source: owner task fanin-354 (2026-12-07). Test: `internal/hygiene/rules_test.go`, `internal/prompt/worker_test.go`.
  Mark: CHANGES (new).

**PH-14**
- Given: PR hygiene of a reported head fails with a forge network-class error (`forge.ErrNetwork`: connection error,
  timeout, GraphQL "Something went wrong" with or without gh's request id, HTTP 5xx, "Bad Gateway", "Service
  Unavailable", "Gateway Timeout", "timed out"; one matcher, `networkMarkers` in `internal/forge/github`).
- Then: no question. The head is read again behind a `head_retry` timer with the gate's backoff (1 minute, doubling,
  capped at `gate.NetworkBackoffMax`); the task keeps its state and spends no fix round, nudge or stuck budget. The
  first success gates the head as before.
- Source: owner task fanin-791 (2026-12-08). Test: `internal/sched/hygiene_test.go`. Mark: CHANGES (new).

**PH-15**
- Given: the network failure of PH-14 lasts `gate.network_outage` (default 2 h) from its first failure.
- Then: exactly one `PR hygiene #<n>: …` question, retryable, with `retry gate` recommended; its text says the retries
  were tried (`<n> reads over <d>, gate.network_outage is <b>: <cause>`).
- Source: owner task fanin-791 (2026-12-08). Test: `internal/sched/hygiene_test.go`. Mark: CHANGES (new).

**PH-16**
- Given: PR hygiene fails with an auth error, a missing PR or any other error that is not network-class.
- Then: one question at once, as PH-4; no retry timer.
- Source: owner task fanin-791 (2026-12-08). Test: `internal/sched/hygiene_test.go`. Mark: CHANGES (new).

**PH-17**
- Given: a merge of the base into a branch (fanind's catch-up, a worker's `git merge`) that commits conflict markers
  (`<<<<<<<`, `>>>>>>>`, and `=======` in a file that has an opener) in a tracked file outside `vendor/`, or whose
  merge commit deletes a file the branch added since the merge base without naming it in the merge message.
- Then: `internal/mergecheck/check.sh` fails it, naming file and line (markers) or the file (dropped). Hygiene runs it
  before the push, resets the worktree to its head from before the merge (`git reset --keep`)
  and returns `ErrBadMerge`; a check that cannot run is `ErrRun`, never a pass. `make ci` runs the marker check (`merge-markers-check`). A clean merge passes.
- Source: owner task fanin-829 (PR #531: markers in `docs/dev/spec/ui.md`, a dropped `renderfixture/verify.go`).
  Test: `internal/hygiene/hygiene_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**PH-18**
- Given: a reported PR head whose body names, on a line that says something is added, a migration file, a migration
  or ADR number, or a scenario id that the head diff lacks (body names 0082, the diff has 0083 after a renumber).
- Then: hygiene returns it as a violation naming the stale number and what the diff has, so the worker gets the
  `nudge-hygiene` before any review or gate (no fix round, `RuleNudges` as PH-12). A matching body, a line that adds
  nothing, a number whose series the diff does not touch and an empty body pass. An unreadable diff or tree is an
  error, never a pass.
- Source: owner task fanin-1040 (follow-up tasks 895, 903, 938, 941, 951, 960, 976, 977, 987, 988, 1029).
  Test: `internal/hygiene/numbers_test.go`. Mark: CHANGES (new).

**PH-19**
- Given: a PR head in which two files carry the same number of a `clash_series` series (default `migrations/NNNN_`,
  `adr/NNNN-`), at least one of them not on the base, as after a merge of the base into the branch.
- Then: hygiene returns the duplicate as a violation (merge the base, renumber your file, push) before the gate; the
  branch is never merged to the base with it. A duplicate that is already on the base is left alone.
- Source: owner task fanin-1040. Test: `internal/hygiene/numbers_test.go`. Mark: CHANGES (new).

**PH-20**
- Given: a review run's prompt.
- Then: it says fanind checked the numbers of the PR description against the diff (PH-18, PH-19) and that no
  follow-up is filed for such a mismatch.
- Source: owner task fanin-1040. Test: `internal/review/prompt_test.go`. Mark: CHANGES (new).

**PH-21**
- Given: the branch is behind, its worktree has changed tracked files or a merge in progress, and the runtime says the
  task's worker is working (or its status is not known), at the head hygiene or at the catch-up before a review or verify.
- Then: no merge, abort or reset and no question. Hygiene waits behind a timer of `gate.RetryInterval` (`head_retry`
  for a reported head, `gate_retry` for the catch-up) and calls no git until the worker has stopped working; then it
  runs again and merges a clean tree as PH-2. Untracked files do not count as changed.
- Source: owner task fanin-935. Test: `internal/hygiene/tree_test.go`, `internal/sched/hygiene_tree_test.go`.
  Mark: CHANGES (new).

**PH-22**
- Given: the worktree of PH-21, and the task's worker is not working (idle in its pane, quiet, in a dialog or gone).
- Then: exactly one question that names the cause, the worktree, the files and an open merge; it recommends `retry gate`
  and lists `cancel` last. The worktree, its index, `HEAD` and `MERGE_HEAD` are unchanged byte for byte.
- Source: owner task fanin-935. Test: `internal/hygiene/tree_integration_test.go`,
  `internal/sched/hygiene_tree_test.go`, `internal/owner/stuck_describe_test.go`. Mark: CHANGES (new).

**PH-23**
- Given: a merge in progress in the worktree that hygiene did not start, seen before its merge or begun by the worker
  after the check.
- Then: it is never aborted or reset, even when no file is changed; the tree is in use (PH-21, PH-22).
- Source: owner task fanin-935. Test: `internal/hygiene/tree_test.go`, `internal/hygiene/tree_integration_test.go`.
  Mark: CHANGES (new).

**PH-24**
- Given: `git status` or `MERGE_HEAD` of the worktree cannot be read, or answers in a shape hygiene cannot parse.
- Then: `ErrStatus`, never a clean tree: nothing is merged, and hygiene runs again with the backoff of PH-14 without a
  question; after `gate.network_outage` one question as PH-15.
- Source: owner task fanin-935. Test: `internal/hygiene/tree_test.go`, `internal/sched/hygiene_tree_test.go`.
  Mark: CHANGES (new).
