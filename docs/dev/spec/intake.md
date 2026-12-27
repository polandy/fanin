# Intake

Status: implemented in `internal/intake`, `internal/api/task_routes.go`, `internal/api/task_check_routes.go`,
`internal/api/webhook_routes.go`,
`cmd/fanin/cmd_task.go` and `cmd/fanind/intake.go`. Direction: [concept](../concept.md), Intake. Every source
produces the same `intake.TaskRequest`: the CLI, the signed webhooks, cron and release deploys
(`triggers.yaml`, see [config](config.md#triggersyaml)). Scenarios: IN-1 to IN-29, DR-1, DR-2, PL-1.

## TaskRequest

`Project`, exactly one of `Task` (owner task, shape `pr`), `Analyze` (owner question, shape `analysis`) and `Plan`
(owner goal, shape `plan`, see [plan](plan.md)), optional
`Model`, `Worker` (worker kind), `After` (task IDs), `AllowedPaths` (the file scope, see
[gate](gate.md#task-scope-scenarios-sc-1-sc-2)) and `Priority` (`high` or `normal`; empty is `high` when `PR` is
set, else `normal`, SCENARIOS CH-6, CH-7), and an optional `ID`. All three set `OwnerTask`
(SCENARIOS PK-6), so no picker runs and the project loop ends after the first merge. The title is the first line of
the text. A longer line is cut at the last word boundary within 80 runes (trailing whitespace and `,;:(-` trimmed) and
ends in "…" (U+2026); with no whitespace in the second half it is cut hard at 79 runes plus "…" (SCENARIOS UI-R10). The
task detail still carries the whole first line, for a cut title with or without the "…". Stored titles are not migrated.

## Rules

`Service.Enqueue` validates and queues in one transaction; on any error nothing is queued.

- `CheckFlags` (no config needed, so the CLI runs it before any call): more than one of `task`, `analyze` and
  `plan`, none, or `--worker opencode` without a task is `ErrInvalid` (PK-7, PL-1); `AllowedPaths` that break
  `scope.Validate`, or any on a plan, are `ErrInvalid` (SC-1, PL-1); a priority other than `high` or `normal` is
  `ErrInvalid` (CH-6).
- `Lane` (SCENARIOS CH-65): a named lane that is no lane of the project, or any lane on a project without
  `serial_parallel: lanes`, is `ErrInvalid` naming the lanes or the missing setting; an empty one is derived with
  `config.Project.LaneFor` from `AllowedPaths` (see [sched](sched-admission.md#one-task-per-lane-ch-64-to-ch-69)); a project
  without lanes stores none.
- `Validate`: an unknown project is `ErrUnknownProject`; an unknown worker kind, or a model the effective kind
  (the request's worker, else the project's) does not list, is `ErrInvalid` (PK-7). A kind without models takes no
  model.
- Opencode (kind named `intake.KindOpencode`) runs only GitHub projects' owner tasks: a Gitea project or an analysis is
  refused (SP-9).
- `After` tasks must exist, of any project, else `ErrInvalid` (XP-1, XP-5); an archived one is judged by the
  state its tombstone keeps. A wait whose `superseded_by` chain ends in an archived canceled task is `ErrInvalid` at
  every level, because it is never met (XP-7b). An approved plan's tasks still wait only on their own project (XP-6),
  and `task edit` too.
- A `@verified` wait that can never be met is `ErrInvalid` naming the plain ID to write instead (XP-7), inside one
  project too: the target is archived (its check result is no longer kept), does not end with a merge (an analysis,
  plan or decision), or its project has no `post_merge_hook`. These are refused because such a task would never start.
- A task text that says it needs another task ("Needs <title> on main", "after <id>"; `model.NamedPredecessors`) and
  names (by ID or whole title of at least two words, never a fragment or a single word) an open task of the project that `After` lacks is `ErrInvalid`, naming the task and `--after` (IN-6). Import
  goes through the same check. A wait at `@started` does not cover such a task, as the new task would start before
  the named one is on main: only a plain, `@merged` or `@verified` wait does, and the refusal names the level (IN-30).
  `TaskRequest.covers` decides this for the add, edit, import and other-project checks.
- `intake.Queue` also refuses a text that names, after such a phrase, the ID of an open task of another configured
  project that `After` lacks (`<id> (project <p>)`, XP-4). Titles match only within one project. `task edit` does not
  run this check, because it cannot add such a wait.
- An explicit `ID` that exists is `ErrExists`, checked before the `after` ids and the findings, so a re-import
  skips it however thin it is; without one the task gets `<project>-<n>` (`Tx.NextTaskID`).
- A checked task (`Check`) with a thin-task finding is refused unless `AcceptWarnings` is set (IN-26, see below).
- `intake.Queue` runs these checks and creates the task in a caller's transaction; an approved plan queues its tasks
  through it (PL-4).
- `Replaces` names a failed or canceled task the new one supersedes through `owner.SupersedeTx` in the same
  transaction (OA-49): the new task inherits its unfinished milestone (MS-10) and, as an open replacement, its fix
  lane place and cause, its fix-for links, its lane duplicates and its priority when that ranks higher, except a learn task's (OA-63, LR-30). It
  gains no `after` of its own; fanind's scope replacement passes only the replaced task's `after` (SC-26). A
  replacement that continues a running task's `branch` stays queued until that task is cancelled and its work
  pushed (SP-36, SP-37).

The API maps these to 400, 404 and 409; `fanin task add` turns a 400 into a usage error (exit 2).

## Thin-task check (SCENARIOS IN-14 to IN-18)

`TaskRequest.Check` turns on the thin-task check; the API sets it for `POST /api/v1/tasks` and its dry run
`POST /api/v1/tasks/check`, so `fanin task add`, `fanin task import`, the web form, the owner MCP and the queue MCP
take it. Webhooks, cron, release deploys, plans, review follow-ups and scope replacements do not and are never
refused (IN-26). `Queue`
runs it on an owner task text (an analysis or a plan has none) after `Validate`, with the project's `intake` block
(`min_text_chars`, default 600, 0 turns the length check off; `strict`, default false). The findings, each a
`model.IntakeWarning{Code, Message}` with the code a constant of the package:

| Code | Finding |
|---|---|
| `no_allowed_paths` | the request has no `allowed_paths` |
| `short_text` | the text has fewer than `min_text_chars` characters |
| `no_tests` | no line contains the word test, tests, testing or test-first |
| `no_docs` | no line contains doc, docs, documentation, readme, spec or adr |
| `no_recommended_model` | no line contains "Recommended model" |
| `after_done` | an `after` task is `done` or `canceled` (IN-28) |
| `path_missing` | an `allowed_paths` entry the request names matches no tracked file or directory and its parent directory does not exist (IN-28) |

`after_done` skips a `done` task that is an earlier line of the same chain file (`<project>-<file>-<line>`): a
re-import waits on it by construction. `path_missing` reads the files git tracks in the project's clone (a directory
exists when it holds one). An entry passes when it matches a file or directory, or when the directory above it
exists, so a new file or a new directory is "will be created"; a trailing `/` or `/**` is ignored for that. The
`default_allowed_paths` of the project are not checked. When the files cannot be listed (the listing fails, or the
project runs on another host) no path is checked and the task carries the notice `paths_unchecked`, which refuses
nothing; a bracket entry still needs the listing (SC-13).

### Default scope (scenarios IN-22 to IN-23)

When `Queue` runs the check on an owner task text whose request has no `allowed_paths` and the project sets
`default_allowed_paths`, the task takes a copy of that list as its `allowed_paths` before the lane is derived and
the findings run, so `no_allowed_paths` does not fire. The task stores one notice, `model.IntakeWarning` code
`default_allowed_paths` (`WarnDefaultScope`); the CLI prints it as a `note:` line, not `warning:`, and `strict` never
counts it as a finding. An explicit `allowed_paths` replaces the default and is never merged with it. Analyses,
plans and sources without the check get no default. The key is validated like `--allow` at load and is live: a
reload changes the default for later tasks only (IN-22, IN-23).

- A finding refuses the task: `ErrInvalid` (400) naming every code and message, which says the fix; nothing is
  queued and no event is written (IN-26). `AcceptWarnings` (`accept_warnings`, `--accept-warnings`) queues it: the
  findings are stored on it (`tasks.intake_warnings`, JSON), returned as `warnings` by the API and printed by the CLI
  on stderr, one `warning:` line each (IN-14).
- Strict: any finding is refused, `AcceptWarnings` or not (IN-15). A notice is never a finding.
- A `--fix-for` task takes the same rules (IN-17). The task read and the web task view show the stored
  `warnings`; `fanin overview` shows `intake warnings (n)` for the project's queued and backlog tasks that carry
  them (IN-18; a `default_allowed_paths` notice counts there as none and the web task page shows it as a note apart from the warnings, IN-22). An edit keeps the stored warnings; its own thin-text check (IN-10) is separate.

### Weak worker kinds (scenarios IN-31, IN-32)

A worker kind is weak when its `weak` key says so; unset, a kind with an `endpoint` is weak and any other is not
([config](config.md), MC-19). There is no list of weak models. The check runs where the thin-task check runs, on the
kind of the task: the one the submitter named, else the project's `worker_kind`. For a weak kind every thin-task
finding (`no_allowed_paths`, `short_text`, `no_tests`, `no_docs`, `no_recommended_model`) is an error that
`accept_warnings` does not override, and two findings are added:

| Code | Finding |
|---|---|
| `too_wide` | more than `intake.weak_max_paths` (default 3) production paths, or a production path that covers a whole package |
| `no_test_target` | the text names no test file (`x_test.go`, `x.test.js`, `x.spec.ts`, `test_x.py`, a file under `test/` or `tests/`) and no scenario id (two capitals, a dash, a number) |

A path is a production path unless it is under `docs/`, ends in `.md`, is a test file or lies in a `test`, `tests` or
`testdata` directory. A path covers a whole package when it is a directory (ends in `/`), takes every file or every file
of one type of a directory (`internal/x/*`, `internal/x/*.go`), or has a `**` segment followed by wildcards only
(`internal/x/**`, `**/*.go`; not `internal/**/config.go`). A strong kind draws neither finding.
`after_done` and `path_missing` keep their rule.

- **The submitter named the kind** (`worker`), or a model, which is an alias of the project's kind: the task is refused.
  The message names each finding and suggests a split, and `claude` as a stronger kind when `claude` is configured and
  not weak.
- **The project's configuration chose the kind:** the task goes to the default kind `claude` (the schema default of
  `worker_kind`) instead, and stores the findings and the notice `weak_rerouted`. Only `too_wide` and `no_test_target`
  are skipped there. The task is checked like a task of a project on `claude`: a thin-task finding needs
  `accept_warnings`, and `intake.strict` refuses it. When `claude` is not configured or is weak itself, the task is
  refused as above.
- A task on `claude` in a weak-kind project, rerouted or named, keeps the project's model settings (MC-20). A model
  `claude` lacks is a model error, never its default. A reroute that would end there (by a path, label or shape rule,
  `worker_model`, `model` or the `upgrade` flag) is refused with the finding `reroute_model`, which names the model and
  the rule. A picked model is known only at spawn.
  The diagnosis and arbiter upgrade run ([sched-gate](sched-gate.md)) apply too: only when `claude` has the
  `model_rules.upgrade` alias and the task does not run it already (AW-39).
- Sources without the thin-task check (webhooks, cron, release deploys, plans, follow-ups, replacements) and analyses
  are not checked or rerouted. An edit of a queued task is not checked again.

The dry run answers `strict: true` and `weak_kind` for a refusal that accepting cannot lift, and `queues: true` when the
add queues the task without `accept_warnings`, as it does a rerouted one with only `too_wide` or `no_test_target`.

## Dry run and repo tree (SCENARIOS IN-24, IN-25)

The web form's live check and path picker ([ui](ui.md#new-task-scenarios-ui-r23-ui-r59)) read intake itself, so the
browser carries no copy of a rule.

- **Dry run.** `Service.Check(ctx, r)` runs the bracket check and `Queue` with the thin-task check on in one
  transaction and always rolls it back: nothing is queued, no ID is taken, no event is written. It answers
  `Checked{Warnings, Lane, Strict}`: the findings and the `default_allowed_paths` notice `Queue` would store and the
  lane it would set. Under `intake.strict` the findings are no error here but the answer with `Strict` set (the
  strict refusal is a `ThinError`, which wraps `ErrInvalid` and carries them); every other refusal is the error
  `Enqueue` would return for another reason. `Checked.Refusal(accept)` is the refusal the findings would give the
  add. `POST /api/v1/tasks` with `dry_run` answers the same as `POST /api/v1/tasks/check` (IN-27), which takes the body of `POST /api/v1/tasks`, maps refusals the same
  way (400, 404, 409) and answers `wire.TaskCheck` (`warnings`, always a list; `lane`; `strict`) with 200. The form
  makes the owner confirm findings before it queues and then sends `accept_warnings`.
- **Repo tree.** `Service.Paths(ctx, project, prefix)` lists the directory of `prefix` up to its last `/`: the
  entries whose name starts with the rest, directories (ending in `/`, with the count of tracked files below) first,
  then files, each sorted, at most `MaxPathEntries` (50) with `Truncated` set past it. The files are the
  `TrackedFiles` lister's (`git ls-files` of the project's clone, the one behind the bracket check, SC-13). An unknown
  project is `ErrUnknownProject`; a project on another host, or a service without a lister, is `ErrNoTree` naming the
  host; a failed listing is the lister's error. `GET /api/v1/projects/{p}/paths?prefix=` maps them to 404, 409 and
  500 and answers `wire.PathList` (`prefix`, `entries`, `truncated`).

## Edit a queued task (SCENARIOS IN-7..IN-13)

`Service.Edit(id, EditRequest)` changes the text, title, model, priority or waits (`after`) of a task that is
`queued` or `backlog` and has no run yet. The id, project, shape, scope and queue rank stay; a new priority or new
waits re-sort the task like `task priority` does. An absent field keeps its value. An edited text also replaces the
title when the title was the one derived from the old text; an own title stays.

- One transaction reads the task, checks the editor and that the task never started (`Tx.Started`: no run row), runs
  the checks of `Enqueue` on the new values (model of the worker kind, priority, `after` ids exist in the project,
  the named-predecessor rule) plus a wait-cycle check, and writes the new values, one `task_edits` row with the
  values before the edit and one `task_edited` event (detail `edited: <fields>`, the actor of the token). An edit
  that changes nothing writes nothing.
- A started task, or one in any other state, is `ErrNotEditable` (409) naming the replacement path: queue a
  replacement and `task cancel --replacement` (IN-8).
- Race with a spawn (IN-9): the scheduler's spawn transaction checks that the task's editable fields still equal
  the ones it read (`unedited`); after an edit it writes nothing and the next pass spawns the new text. So a spawn
  either commits first (the edit is refused, the run has the old text) or the run gets the new text.
- A text under `ThinWords` (8) words is saved with a warning; the answer carries it in `warnings` (IN-10). The thin
  check runs on edits only.
- The queue token edits only tasks whose `task_created` event it wrote; any other is `ErrNotYours` (403, IN-11). The
  owner edits every task.
- A store error leaves the old values and no history row (IN-12).
- `Store.TaskEdits(id)` lists the edits oldest first; the task read shows them as `edits`.

## Chain files

`fanin task import <file> --project P` reads one `model|task` per line. `#` and blank lines are skipped but counted.
A task's ID is `<project>-<file name without extension>-<line number>`, and each task is `After` the previous one
(CH-1). A line may end in `|after=<entry>` segments, each an entry as of `--after`; they take the place of the wait on
the previous line (CH-100), so `|after=alpha-batch-3@started` only orders the line behind line 3. Importing a changed file again skips the IDs that exist and adds only the new lines (`intake.Import`
counts `added` and `skipped`); an edited existing line is not updated. `intake.Import` first dry-runs every line
(`intake.Lint`, a `after` on an earlier line that is not queued yet left out) and queues none when one is refused;
the error names each refused line (IN-29). A line
that names an earlier, not yet queued line it does not wait on is refused too. A daemon or store error during the dry runs queues nothing either; one
while queuing stops there, and the next import skips the queued lines. `--check` stops after the dry runs. A line without `|` or without a task is a
usage error naming the line.

## Dependencies

`Store.Ready(project)` lists the queued tasks whose `After` tasks are all done. A task that is not done, failed or
still running, holds back only the tasks that name it, directly or through a chain; the rest of the queue stays
free (CH-2).

## Webhooks

`POST /api/v1/webhooks/{name}` serves each webhook of `triggers.yaml` ([api](api.md)). It takes no owner token;
the body's HMAC-SHA256 under the secret in `secret_env` proves the sender: `X-Hub-Signature-256: sha256=<hex>`
(GitHub, and any alert sender that signs that way) or `X-Gitea-Signature: <hex>`. `intake.NewWebhooks` reads every
secret at start; an unset one is `ErrNoSecret` and `fanind` does not start. A missing or wrong signature is
`ErrSignature` (401) and queues nothing (IN-1). The event comes from `X-GitHub-Event` or `X-Gitea-Event`. Every task a webhook queues carries
the label `webhook` (`model.LabelWebhook`): its `allowed_paths` stay a fence in every `scope_mode` (SCENARIOS SC-61).

- `forge` (IN-2): an `issues` or `issue_label` event with action `labeled`, `label_updated`, `opened` or `edited`
  on an issue (not a pull request) that carries `label` queues task `<project>-issue-<n>` with title, body and URL
  as the text. The label is the owner's gate: only someone who may label issues starts work; the issue text itself
  is untrusted input to the worker.
  A `push` event to a branch (`refs/heads/…`, not deleted, `after` not all zeros) hands `{project, branch}` to the
  scheduler (`Webhooks.UseHeads`, `sched.HeadSeen`) and answers 202 `head_seen` (GH-40). The push is only a trigger:
  the scheduler reads the PR head from the forge, so the payload's SHA is never trusted. Without a scheduler the
  push is `ignored`; a scheduler that did not take it fails the delivery and the sender redelivers.
- `alert` (IN-3): a `firing` Alertmanager-style payload queues an analysis `<project>-alert-<hash>`, the hash over
  the group key and the earliest start of the firing alerts, so a repeated notification of the same firing is a
  duplicate.
- `release` (IN-5): a `release` event with action `published` hands `{project, repo, tag}` to the release queue and
  answers 202 `deploying`; a full queue (`intake.ReleaseQueueSize`) is `ErrBusy` (503) and the sender redelivers.

Anything else is `ignored` (200). An existing task ID is `duplicate` (200), so redeliveries queue nothing more.

## Cron

Each `cron` entry is a timer row (`store.Timer`, kind `cron:<name>`). `Cron.Arm` at start arms one interval after
now for each entry without a timer and disarms those of removed entries. `Cron.Fire` queues task
`<project>-cron-<name>-<due unix>` for each due timer, then disarms it and arms the next due date on the grid after
now: dates missed while `fanind` was down fire once, and a refire after a crash finds the task ID and queues
nothing (IN-4). Before it queues, `Cron.admit` checks the entry: with `grace` set, a due date older than `grace`
on the injected clock queues nothing and writes a project event `cron_missed` (IN-21); with `precheck` set, it runs
`sh -c <precheck>` through `Cron.Runner` (`runtime.Timed`, `precheck_timeout`, default `intake.PrecheckTimeout`).
A non-zero exit or a timeout writes `skipped_precheck` and queues nothing (IN-20); a precheck that cannot start
returns an error and leaves the timer armed (IN-19). A skipped date is disarmed and the next one armed like a
fired date. `Cron.Run` waits on the injected clock until the earliest timer; a store or intake error is logged
and retried after `intake.CronRetry`.

## Release deploys

`Deployer.Deploy` turns a published release of a GitHub project into one bump task on the config repo project
(`release.project`), whose owner-go gate then applies like on any task (DR-1). The steps:

1. Fetch the tags and find the tag as given, with and without `v`, or as `<repo>-v<version>`:
   `intake.ReleaseLookups` (10) tries, `intake.ReleaseLookupWait` (30 s) apart on the injected clock.
2. At the tag, find the workflows under `.github/workflows` that run `docker/build-push-action` or `docker push ` (or call one),
   and the run of one of them on the tag's commit (same retries); `gh run watch --exit-status` waits for it.
3. Read the digest of `<registry>/<owner>/<repo>:<version>` with `docker buildx imagetools inspect`.
4. Fetch the config repo's base and find exactly one module matching `compose_glob` that runs the image.
5. If every image line of that module already is `<image>:<version>@<digest>`, the outcome is `nothing`.
   Otherwise queue task `<config project>-release-<repo>-<version>` with model `release.model`.

A malformed repository or tag, no tag, no workflow, no run, a failed run, no digest, or zero or several
modules is `ErrRelease` (or the forge error) and queues nothing (DR-2). The probe runs `git` and `docker` on the
control host, so both projects must be on host `local`. The release queue runs one deploy at a time; a release still queued when `fanind` stops
is lost, and the sender's redelivery starts it again.

## CLI

`fanin task add --project P (--task TEXT | --analyze TEXT | --plan TEXT) [--model M] [--worker K] [--after ID[@started|@merged|@verified]]... [--allow PATH]... [--branch B [--pr N]] [--priority high|normal] [--check] [--accept-warnings]` prints the new
ID and, on stderr, each thin-task warning (IN-14). A task with findings is a usage error (exit 2) naming each one;
`--accept-warnings` queues it (IN-26). `--check` queues nothing: it prints the findings on stderr and `lane: <lane>`
on stdout, and exits 2 when the add would be refused (IN-27). An `--allow` bracket segment that matches no file tracked in the project's clone (`git ls-files`, local
hosts only) is refused with the escaped form `\[id\]` (SC-13). `fanin task list [--project P]` lists the open tasks. `fanin task import FILE --project P [--check] [--accept-warnings]` as above.
`fanin task edit <task> [--task TEXT | --task-file PATH] [--title T] [--model M] [--priority high|normal|low]
[--after ID[@started|@merged|@verified]]...` sends only the flags given (`--after ""` drops every wait), prints the changed fields and each
warning; a refusal is exit 1 with the API's message, a missing field to change a usage error.

An `--after` entry (and an `after` string of the API) is a task ID with an optional level: `ID` and `ID@merged` wait
until the task is done (the plain after); `ID@started` waits until it has started once (below); `ID@verified` waits until it is done and its post-merge hook passed. The
hook counts as passed only when its newest `hook_finished` is newer than the task's newest `merged` event; a
`hook_failed`, no hook end (a project without `post_merge_hook` included) or a hook still running is not a pass and
keeps the dependent queued, naming the level in `why`. Another level is `ErrInvalid` (400, CH-64) naming the entry and
the three levels (CH-99). The level is stored in the task's `after_ids` as `ID@verified` or `ID@started`, with no column
of its own, so a wait kept through a release or a supersede keeps its level. A task named twice waits at the strongest
level: verified, then merged, then started. A stored entry with an unknown level is `ErrCorrupt`: the step of that
project fails, is logged and starts nothing (CH-101).

**The level `started`** orders two tasks without waiting for a merge (CH-95). The wait is met when the predecessor has
left the queue for its first run; `queued`, `backlog` and `paused` without a run are not a start. The store drops the
wait in the transaction that starts the predecessor (`Tx.SetTaskState`) and logs `task_released` by `fanind` on the
waiting task, so a stored `@started` wait is always an open one: nothing arms it again when the predecessor is queued
again (CH-97), and hooks, holds, circles and stuck questions see no wait. A wait for the start of a task that
has started is met at once: `task add` and `task edit` store none. A predecessor canceled before its start follows the rules of the plain after:
the wait moves to the replacement and keeps its level (`Tx.MoveTaskWait`), or is dropped without one (CH-96). An
unreadable predecessor fails the transaction and frees nothing. A text that names its predecessor (IN-6) is covered only by a wait at the merged or
verified level (IN-30).
