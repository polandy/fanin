## 37. Quality ladder

Every quality requirement moves as far down as it can: compiler, deterministic checks, verification, review skills,
the human ([spec](spec/quality.md)). The block is `quality`; fanin runs no check itself.

**QL-1**
- Given: a project with and without `quality`.
- Then: without it the project is unchanged (no `Quality`); with it, `promote_after` defaults to 2 and
  `auto_task_limit` to 3, from the embedded schema.
- Source: issue Q-01. Test: `internal/config/quality_test.go`. Mark: CHANGES (new).

**QL-2**
- Given: an unknown key, a missing or empty `mirror`, an unknown `preset` or `nightly` value, a bad `report` name, a
  `promote_after` or `auto_task_limit` below 1, a duplicate glob, or `quality` under `defaults`.
- Then: the load fails with the file and the pointer.
- Source: issue Q-01. Test: `internal/config/quality_test.go`. Mark: CHANGES (new).

**QL-3**
- `fanin config effective` prints `quality` with its defaults for a project that sets it, and nothing for one that
  does not.
- Source: issue Q-01. Test: `internal/config/quality_test.go`. Mark: CHANGES (new).

**QL-4**
- Given: a project with `quality.mirror`.
- Then: the push hook (the verify tier, also behind `fanin_verify`) runs it as one step `mirror` instead of the
  `verify` steps; a red or unreadable run denies the push. The worker prompt names it. Without `quality` both stay
  as before.
- Source: issue Q-01, Q-02. Test: `internal/verify/verify_test.go`, `internal/prompt/worker_test.go`,
  `internal/sched/dispatch_test.go`. Mark: CHANGES (new).

**QL-5**
- Given: `quality.report` names a CI artifact.
- Then: fanin reads `quality-report.json` from the head's artifact; a missing or unparsable report is an error, never
  a pass.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-6**
- Given: a PR that loosens a file matching `quality.guard_paths`.
- Then: it needs the owner's go even on a green gate.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-7**
- Given: a finding seen `quality.promote_after` times.
- Then: it is proposed as a check one rung down the ladder.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-8**
- Given: `quality.nightly` lists a kind.
- Then: fanin shows that kind's nightly CI result and a red one; it runs no nightly check itself.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-9**
- Given: more findings than `quality.auto_task_limit`.
- Then: fanin opens that many tasks at once; the rest wait.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-10**
- Given: a quality requirement fanin proposes.
- Then: it names the lowest ladder rung that can hold it.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-11**
- Given: a project with `quality.mirror`.
- Then: the gate runs it; a red or unreadable run blocks the gate.
- Source: issue Q-01. Mark: CHANGES (new).
