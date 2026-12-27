## Intake sources

Webhooks, cron and the release webhook queue the same `intake.TaskRequest` as the CLI ([spec](spec/intake.md)).

**IN-1**
- A delivery to `POST /api/v1/webhooks/<name>` without the HMAC-SHA256 signature of its secret, or with a wrong
  one, is 401 and queues nothing. An unknown name is 404. The route needs no owner token, and a webhook delivery
  to a command endpoint is refused. An unset secret stops the start.
- Source: —. Test: `internal/api/webhook_routes_test.go`, `internal/intake/webhook_test.go`, `cmd/fanind/intake_test.go`. Mark: CHANGES (C-LOOP).

**IN-2**
- Forge webhook: an issue that carries the configured label queues one owner task `<project>-issue-<n>`; a
  redelivery queues nothing more. Other events and issues without the label are ignored.
- Source: —. Test: `internal/intake/webhook_test.go`, `cmd/fanind/intake_test.go`. Mark: CHANGES (C-LOOP).

**IN-3**
- Alert webhook: a firing Alertmanager group queues one analysis; a repeat of the same group and start queues
  nothing more; a resolved group is ignored.
- Source: —. Test: `internal/intake/webhook_test.go`. Mark: CHANGES (C-LOOP).

**IN-4**
- Cron: each entry is a `timers` row; every due queues its task exactly once, also across a restart, and arms
  the next due.
- Source: —. Test: `internal/intake/cron_test.go`. Mark: CHANGES (C-LOCK).

**IN-5**
- Release webhook: a published GitHub release starts DR-1 for the webhook's project; any other event or action is
  ignored.
- Source: `deploy-release.sh`. Test: `internal/intake/webhook_test.go`. Mark: CHANGES (C-LOOP).

**IN-6**
- Given: a task text (`task add`, `task import`) that says it needs another task ("Needs slice N (<title>) on main",
  "after <id>"), and that task is open in the same project but not in `--after`.
- Then: the add is refused with a usage error that names the open task and the `--after` flag; nothing is queued.
  A task is named only by its ID or its whole title of at least two words, never by a title fragment, a single word or prose after the trigger word.
  The text check lets a task through when the edge is given (at the merged or verified level, IN-30), when the named task is done, or when the text names
  another project's task by title. A wait on another project's task is given with --after like any other (XP-1).
- Source: owner task fanin-721 (2026-12-07; TUI slices queued without `after` started at once and asked the owner).
  Test: `internal/intake/intake_test.go`, `internal/model/predecessor_test.go`. Mark: CHANGES (new).

**IN-7**
- Given: a queued task that has no run yet.
- Then: `PATCH /api/v1/tasks/{id}`, `fanin task edit`, the owner MCP tool `fanin_task_edit` or the web UI change
  its text, title, model, priority or waits; the id, project and queue rank stay, and only the given fields change.
  Each edit writes one `task_edited` event (actor, changed fields) and one `task_edits` row with the values before;
  the task read lists them as `edits`.
- Source: owner task fanin-774 (2026-12-08). Test: `internal/intake/edit_test.go`, `internal/api/task_edit_test.go`,
  `cmd/fanin/cmd_task_edit_test.go`, `internal/ownermcp/ownermcp_test.go`. Mark: CHANGES (new).

**IN-8**
- Given: a task whose first run has started, or one that is not queued or backlog.
- Then: the edit is 409 `conflict` naming the replacement path (`task cancel --replacement`); nothing changes. An
  unknown task is 404.
- Source: owner task fanin-774. Test: `internal/intake/edit_test.go`, `internal/api/task_edit_test.go`,
  `cmd/fanin/cmd_task_edit_test.go`. Mark: CHANGES (new).

**IN-9**
- Given: an edit and a spawn of the same task at once.
- Then: either the spawn commits first and the edit is refused (the run has the old text), or the edit commits first
  and the spawn writes nothing; the next pass starts the run on the new text. Never a run on replaced text. A plan task is guarded the same way: `runPlan` re-reads it after taking the plan
  lease, and on changed text ends the lease and leaves the task queued for the next pass.
- Source: owner task fanin-774, fanin-790. Test: `internal/sched/edit_race_test.go`. Mark: CHANGES (new).

**IN-10**
- Given: an edit with an unknown model or priority, an empty text or title, a wait on an unknown task, on another
  project's task, on itself, or one that closes a wait cycle.
- Then: 400 naming the field; nothing changes. A text under eight words is saved with a warning in the answer.
- Source: owner task fanin-774. Test: `internal/intake/edit_test.go`, `internal/api/task_edit_test.go`,
  `cmd/fanin/cmd_task_edit_test.go`. Mark: CHANGES (new).

**IN-11**
- Given: the queue token edits a task it did not queue.
- Then: 403 `forbidden`; nothing changes. Its own tasks it edits; the owner edits every task.
- Source: owner task fanin-774. Test: `internal/intake/edit_test.go`, `internal/api/task_edit_test.go`.
  Mark: CHANGES (new).

**IN-12**
- Given: the store fails while it writes an edit.
- Then: the edit is an error; the task keeps its old values and revision, and no history row is written.
- Source: owner task fanin-774. Test: `internal/intake/edit_test.go`. Mark: CHANGES (new).

**IN-13**
- Given: the task page of an editable task on a phone (390 px) or a desktop (1280 px).
- Then: Edit opens the editor; Preview shows the changed fields and a line diff of the text; Save sends only the
  changed fields. A refusal keeps the input and shows the API's message. The page lists the edit history; a started
  task has no Edit. Nothing scrolls sideways.
- Source: owner task fanin-774. Test: `scripts/render/taskedit.test.js`,
  `internal/api/renderfixture/fixture_test.go`. Mark: CHANGES (new).

**IN-22**
- Given: a project with `default_allowed_paths` and an owner task added without `allowed_paths`.
- Then: the task's `allowed_paths` is a copy of the default, one `default_allowed_paths` notice is stored (the CLI
  prints it as `note:`), no `no_allowed_paths` warning, and `intake.strict` does not refuse it. An explicit
  `allowed_paths` replaces the default, never merges. Without a default the `no_allowed_paths` warning stays. An
  analysis or a source without the check gets no default. After a config reload a changed default applies to later
  tasks only.
- Source: owner task fanin-1046. Test: `internal/intake/default_scope_test.go`, `cmd/fanin/cmd_task_test.go`.
  Mark: CHANGES (new).

**IN-23**
- Given: `default_allowed_paths` in a project file.
- Then: the list is read live; an entry `--allow` would refuse (absolute, `..`, bad bracket) fails the load.
- Source: owner task fanin-1046. Test: `internal/config/shared_test.go`. Mark: CHANGES (new).

**IN-24**
- Given: a task request sent to `POST /api/v1/tasks/check` (`intake.Service.Check`).
- Then: every rule of `POST /api/v1/tasks` runs and nothing is queued: the answer lists the findings and the
  `default_allowed_paths` notice the task would store and the lane it would take; under `intake.strict` the findings
  come back with `strict` set instead of an error; a bad scope path (`..`, a bracket that matches no tracked file), an
  unknown project or a bad `after` level is the 400 or 404 the add would answer; a store error is a 500.
- Source: owner task fanin-1139. Test: `internal/intake/check_test.go`, `internal/api/task_check_test.go`.
  Mark: CHANGES (new).

**IN-25**
- Given: `GET /api/v1/projects/{p}/paths?prefix=` (`intake.Service.Paths`) for a project.
- Then: a local project answers the entries of the prefix's directory that start with the rest of the prefix,
  directories (ending in `/`, with their file count) first, from `git ls-files`, at most 50 with `truncated`; a project
  on another host, or a fanind without a lister, is a 409 naming the host; an unknown project a 404; a failed listing
  a 500.
- Source: owner task fanin-1139. Test: `internal/intake/check_test.go`, `internal/api/task_check_test.go`.
  Mark: CHANGES (new).

**IN-14**
- Given: an owner task added through the API, CLI or chain import with `accept_warnings` and no `allowed_paths`, a
  text under `intake.min_text_chars`, no line naming tests, no line naming docs, or no "Recommended model" line.
- Then: each finding alone is one warning with its code (`no_allowed_paths`, `short_text`, `no_tests`, `no_docs`,
  `no_recommended_model`); the task is queued and stores them. The CLI prints them on stderr. A complete task, an
  analysis, `min_text_chars: 0` for the length, and a source without the check have none.
- Source: owner task fanin-564. Test: `internal/intake/thin_test.go`, `cmd/fanin/cmd_task_test.go`.
  Mark: CHANGES (new).

**IN-15**
- Given: the project sets `intake.strict: true` and a task has a finding.
- Then: `ErrInvalid` (400) naming every finding, also with `accept_warnings`; nothing is queued. Without strict,
  `accept_warnings` queues the same task with all its warnings.
- Source: owner task fanin-564. Test: `internal/intake/thin_test.go`. Mark: CHANGES (new).

**IN-16**
- Given: `POST /api/v1/tasks` for a task with findings.
- Then: 201 with the structured `warnings` list (`code`, `message`) on the task; the request runs the check.
- Source: owner task fanin-564. Test: `internal/api/task_routes_test.go`. Mark: CHANGES (new).

**IN-17**
- Given: a task with `--fix-for` and thin text.
- Then: it gets the same warnings as any task, or the refusal under strict.
- Source: owner task fanin-564. Test: `internal/intake/thin_test.go`. Mark: CHANGES (new).

**IN-18**
- Given: queued tasks that carry intake warnings.
- Then: the task read and the web task view list them; the board counts them as `intake_warned` and
  `fanin overview` prints `intake warnings (n)`.
- Source: owner task fanin-564. Test: `internal/api/task_routes_test.go`, `cmd/fanin/cmd_overview_test.go`.
  Mark: CHANGES (new).

**IN-19**
- Given: a cron entry with a `precheck` command whose due date has come.
- Then: the daemon runs `sh -c <precheck>` on the control host first. Exit 0 queues the task as without a
  precheck. A precheck that cannot start is an error: nothing is queued, the timer stays armed and the date is
  retried after `intake.CronRetry`.
- Source: owner task fanin-871 (Orca's `--precheck`). Test: `internal/intake/cron_test.go`. Mark: CHANGES (new).

**IN-20**
- Given: a cron entry whose precheck exits non-zero, or runs past `precheck_timeout` (default 1m).
- Then: no task is queued, a `skipped_precheck` event on the project names the entry and the exit code or the
  timeout, and the next due date is armed as after a fire.
- Source: owner task fanin-871. Test: `internal/intake/cron_test.go`. Mark: CHANGES (new).

**IN-21**
- Given: a cron entry with `grace`, and `fanind` down past its due date.
- Then: a due date no older than `grace` fires once as in IN-4; an older one queues nothing and logs one
  `cron_missed` event on the project naming the entry and the due date; the next due date is armed either way.
  Without `grace` a missed date always fires (IN-4).
- Source: owner task fanin-871. Test: `internal/intake/cron_test.go`. Mark: CHANGES (new).

**IN-26**
- Given: an owner task with findings, without `accept_warnings`.
- Then: from the CLI, the import, the web form or an MCP tool it is `ErrInvalid` naming each finding and its fix, and
  no task row and no event is written; with `accept_warnings` a non-strict project queues it with the warnings. A
  cron task, a follow-up and every other source without the check is queued with the same text.
- Source: owner task fanin-1103. Test: `internal/intake/lint_test.go`, `internal/intake/cron_test.go`,
  `cmd/fanind/followup_test.go`, `cmd/fanin/cmd_task_lint_test.go`. Mark: CHANGES (new).

**IN-27**
- Given: `fanin task add --check`, or `POST /api/v1/tasks` with `dry_run`.
- Then: the findings and the derived lane are the answer and nothing is written; the CLI exits non-zero when the add
  would be refused.
- Source: owner task fanin-1103. Test: `internal/intake/lint_test.go`, `internal/api/task_routes_test.go`,
  `cmd/fanin/cmd_task_lint_test.go`. Mark: CHANGES (new).

**IN-28**
- Given: an `after` id of a done or canceled task, or an allowed path that matches no tracked file or directory and
  has no existing parent directory.
- Then: the finding `after_done` or `path_missing`; a new file in an existing directory passes, and a done earlier
  line of the same chain file is no finding. An unreadable tracked list gives the notice `paths_unchecked`, no
  `path_missing`, and the other checks still run.
- Source: owner task fanin-1103. Test: `internal/intake/lint_test.go`. Mark: CHANGES (new).

**IN-29**
- Given: a chain import with a refused line, or a store error while the lines are checked.
- Then: every refused line is named and none is queued; a second import of a good file skips the existing ids.
- Source: owner task fanin-1103. Test: `internal/intake/lint_test.go`, `cmd/fanin/cmd_task_lint_test.go`.
  Mark: CHANGES (new).

**IN-30**
- Given: a task text that needs an open task X (IN-6), and `--after X@started` (also an import line's `after=`, an
  edit, `--check`).
- Then: refused with `ErrInvalid` naming X and `@started`: the wait ends when X starts, not when it is on main; use
  `--after X`. A plain, `@merged` or `@verified` wait queues; the strictest of two waits on X counts. A text that names
  nobody may wait with `@started`. The same rule holds for a task of another project (XP-4).
- Source: owner task fanin-1714. Test: `internal/intake/after_text_test.go`. Mark: CHANGES (new).

**IN-31**
- Given: a task whose submitter named a weak worker kind, with a thin-task finding, more than
  `intake.weak_max_paths` production paths or a whole package (`too_wide`), or no test file or scenario id
  (`no_test_target`).
- Then: refused with `ErrInvalid` naming each finding and suggesting a stronger kind or a split, `accept_warnings` or
  not; nothing is queued. `claude` is suggested only when it is configured and not weak. A strong kind draws the thin
  findings as warnings as before and neither of the two new ones.
- Source: owner task fanin-1022. Test: `internal/intake/weak_test.go`. Mark: CHANGES (new).

**IN-32**
- Given: the same task, whose weak kind comes from the project's `worker_kind`.
- Then: it goes to the kind `claude` with the findings and the notice `weak_rerouted` stored on it. `too_wide` and
  `no_test_target` are skipped; a thin finding has the same outcome as in a project on `claude` (`accept_warnings`
  queues it unless `intake.strict`). It is refused as in IN-31 when the submitter named a model, when `claude` is
  missing or weak, or when a project model setting or the `upgrade` flag names a model `claude` lacks (MC-20).
- Source: owner task fanin-1022. Test: `internal/intake/weak_test.go`. Mark: CHANGES (new).
