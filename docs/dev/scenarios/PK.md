## 1. Pick

These scenarios cover how the next task is chosen and with which model.

**PK-1**
- Given: a GitHub project with open todos and no task named by the owner.
- When: the loop needs a task.
- Then: the picker runs headless as haiku, read-only (`gh pr list`/`gh issue list` allowed), in the repo, with a
  600 s timeout. Its last `PICK sonnet|opus: <task>` line sets the task and model.
- Source: `pick.sh`, `loop.sh:433-440`. Test: `pick.sh#1`. Mark: PARITY.

**PK-2**
- Given: a Gitea project.
- When: the picker runs.
- Then: it gets no gh tools, uses its own in-progress rule and uses the project's base branch.
- Source: `pick.sh`. Test: `pick.sh#2`. Mark: PARITY.

**PK-3**
- Given: the picker answers `NOTHING: …`.
- Then: the loop logs it and ends `idle`. No worker is started.
- Source: `loop.sh:436`. Test: `pick.sh#3`. Mark: PARITY.

**PK-4**
- Given: the picker prints junk, an unknown model, a PICK inside a line, or nothing at all (a timeout).
- Then: the picker prints `ERROR` with the output's tail, never a pick. The loop logs "pick failed" and spawns a
  worker that chooses its own task.
- Source: `pick.sh`, `loop.sh:441`. Test: `pick.sh#4,#5`. Mark: PARITY.

**PK-5**
- Given: an owner model, a `model:` header and a picked model.
- Then: the worker model is the owner model, else the header model, else the picked one. Opencode workers get no
  model (the sandbox config fixes it).
- Source: `loop.sh:444-447`. Test: `loop.sh#5`. Mark: CHANGES (C-CONFIG).
  The precedence stays; the header becomes project YAML.

**PK-6**
- Given: an owner task (`--task`) or an owner question (`--analyze`).
- Then: no picker runs. The task is tagged as an owner task and the loop ends after its first merge with `done`
  (it does not take the next todo).
- Source: `loop.sh:405,422-432,269-275`. Test: `loop.sh#5`, `chain.sh#1`. Mark: PARITY.

**PK-7**
- Given: `--task` together with `--analyze`, `--worker opencode` without `--task`, or an unknown model.
- Then: usage error before any spawn.
- Source: `loop.sh:37-79`. Test: `loop.sh#9`. Mark: PARITY (CLI validation).

**PK-8**
- Given: a pick that cost tokens, whether it ends in a pick or `NOTHING`.
- Then: the task gets a `token_usage` event `pick: N tokens (…)` with counts only. A pick without usage (a failed
  one) records no event. The picker model stays the kind's choice (`haiku` is a valid `picker.model`).
- Source: `loop.sh`. Test: `PK-8`. Mark: CHANGES (C-BUDGET): the bash loop did not count the picker.

**PK-9**
- Given: a todo file with checklist lines `- [ ] <ID> <title>` and `- [x] …`, prose, nested lines; or one that has
  no checklist line, an ID-less line or a broken box; or an empty one.
- Then: the parser returns the items in file order. The broken files are `ErrTodo`; the empty one has no items.
- Source: new (C-PICK). Test: `PK-9`. Mark: CHANGES (C-PICK): the model read free-form todo docs.

**PK-10**
- Given: a todo file that parses.
- When: the loop needs a task.
- Then: the first open item is picked in Go, with no model run and no model in the pick. Items named by an open PR
  (head branch or title), a remote branch, an open `needs-owner` issue (GitHub) or the in-progress list are skipped;
  an ID matches as a whole token, `AP-2` not `ap-20`. No item left ends `idle` (PK-3). A failed forge or git read is
  `ErrBadPick`, never a verdict (PK-4).
- Source: new (C-PICK). Test: `PK-10`. Mark: CHANGES (C-PICK).

**PK-11**
- Given: a missing todo file or one that does not parse.
- Then: the model picker (PK-1, PK-2) answers instead; the pick is logged, the task gets a `pick_fallback` event and
  `fanin_pick_fallbacks_total` counts it, also when the model's run fails.
- Source: new (C-PICK). Test: `PK-11`. Mark: CHANGES (C-PICK).

**PK-12**
- Given: a project at `max_active_prs` active PRs with `max_active_prs_disjoint` above it, and a ready ordinary task.
- Then: the task starts while the project has fewer than `max_active_prs_disjoint` active PRs and its
  `allowed_paths` are disjoint (SC-18) from those of every active PR's task. It waits behind the first overlapping
  active PR when a scope overlaps or either side has no `allowed_paths`, and behind the first active PR at
  `max_active_prs_disjoint`. The parked ceiling, the fix lane and the serial merge with re-gate stay as they are.
- Source: owner task fanin-489 (arch review E09, ADR-0004). Test: `internal/model/pileup_test.go`,
  `internal/sched/pileup_test.go`. Mark: CHANGES (C-LOOP).

**PK-13**
- Given: a project file.
- Then: without `max_active_prs_disjoint` it reads as `max_active_prs` (off); a value below `max_active_prs` or below
  1 is refused at load and by `fanin config validate`, naming the key, both values and the fix.
- Source: owner task fanin-489. Test: `internal/config/disjoint_test.go`. Mark: CHANGES (C-CONFIG).
