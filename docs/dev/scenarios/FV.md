## 51. Formal verification

Formal verification runs ([spec](../spec/formal.md), [ADR-0013](../adr/0013-formal-verification-skills.md)). A scenario is active with the slice that tests it; until then it is in `scripts/scenario-open.txt`.

**FV-1**
- Config: `formal_verify` defaults. A project with the block absent, empty or set loads with `timeout` 20m unless it sets one.
- Source: issue #178. Test: `TestLoadFormalVerifyFV1`.

**FV-2**
- Config: bad blocks are refused and `config effective` prints the block. An unknown key under `formal_verify`, a bad or zero `timeout`, or `formal_verify` under `defaults` fails the load naming the key; `config effective` prints `formal_verify` with its defaults.
- Source: issue #178. Test: `TestLoadFormalVerifyRefusedFV2`.

**FV-3**
- `coverage.md` frontmatter is strict. Every key (`property`, `statement`, `harm`, `tool`, `tool_version`, `command`, `bounds`, `assumptions`, `files`, `functions`, `sync_commit`) is required; an unknown key, an unknown `tool` or a missing key is an error naming the key and the file.
- Source: issue #178. Test: `TestLoadFV3`, `TestLoadUnreadableFV3`, `TestSelectFV3`, `TestStalenessFV3`.

**FV-4**
- The `formal` section of `result.json` is strict. Outcomes are `pass|violation|model_error|stale|skill_broken`; an unknown outcome or field, or a `violation` without a `counterexample` list, is unreadable.
- Source: issue #178. Test: `TestFV4FormalPassIsGreenAndStored`, `TestFV4PromptNamesAreasAndContract`, `TestFV4NoCoveredFileSelectsNoArea`, `TestFV4FeatureFailOutranksFormalPass`, `TestFV7MissingOrUnreadableSectionFails`.

**FV-5**
- A `violation` fails the gate with the counterexample in the failure text and the worker nudge.
- Source: issue #178. Test: `TestFV5ViolationFailsWithCounterexample`, `TestFV5ViolationOutranksStale`.

**FV-6**
- `model_error` and `stale` open the task `maintain-formal-verification` once per area and block the merge with cause `formal_maintenance` until that task is resolved.
- Source: issue #178. Test: the hand-off hook is `TestFV6ModelErrorAndStaleHandOffToMaintenance`, `TestFV6CoveredDiffPastSyncCommitIsNeverGreen`; the task and the cause are open. Mark: CHANGES (formal).

**FV-7**
- An unreadable, missing or unparseable formal answer for a selected area fails closed: the area is a `fail` (status failure naming the area), never `pass` and never `formal_maintenance`; unreadable coverage, git or store is an error and posts nothing.
- Source: issue #178. Test: `TestFV7MissingOrUnreadableSectionFails`, `TestFV7StoreFailureIsAnError`, `TestFV7UnreadableCoverageIsAnError`.

**FV-8**
- `sync_commit` moves forward only in a run that confirmed the model matches the code and only through the maintenance or setup PR; fanind never edits it, and a diff that moves it otherwise is refused.
- Source: issue #178. Test: —. Mark: CHANGES (formal).

**FV-9**
- Bootstrap exemption. A PR whose changed files all lie under `.claude/skills/formal-verify-*/` is not verified and gets success `bootstrap`; one that also touches another file is verified.
- Source: issue #178. Test: `TestFV9FormalSkillDiffIsBootstrap`, `TestSelectVF16`.

**FV-10**
- A run past its bound (`verify_run.timeout` plus `formal_verify.timeout` when areas are selected) is killed and is a `fail` with the reason, never a pass; a formal skill that reports `skill_broken` gives no verdict and posts nothing.
- Source: issue #178. Test: `TestFV10TimeoutIsAFailWithReason`, `TestFV10SkillBrokenIsNoVerdict`.

**FV-11**
- Findings stay findings. A change that weakens a property or a model to turn a violation into a pass, or leaves a model element without a `files`/`functions` citation, is refused.
- Source: issue #178. Test: —. Mark: CHANGES (formal).

**FV-12**
- Results are stored per run and area. A result keeps outcome, tool, version, bounds, counterexample and state graph JSON, sync commit and head sha, and `checked_at` from the injected clock; the migration applies on an existing database. A counterexample or graph over `model.FormalCounterexampleMax` or `model.FormalStateGraphMax` is refused with an error naming the limit; an unreadable store is an error, never an empty answer.
- Source: task fanin-660. Test: `TestFormalResults`, `TestFormalResultsMigration`.

**FV-13**
- Read-only routes: `GET /api/v1/projects/{p}/formal` lists the properties (statement, harm, tool, bounds, coverage, sync commit, stale flag) with the latest result of their area; `GET /api/v1/runs/{id}/formal` answers result, counterexample steps and state graph. An unknown project or a run without results is 404; an unreadable store, coverage file or stored JSON is 500, never an empty ok.
- Source: task fanin-660. Test: `TestFormalRoutes`, `TestFormalCorruptGraph`, `TestLoadRefFV13`.
