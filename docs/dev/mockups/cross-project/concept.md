# fanin: a task may wait for a task of another project

Date: 2026-12-22. Base: origin/main 6c387ec6. Deliverables beside this file: `mockup.html`, `review.html`, `slices.json`, `texts/`.
Nothing in the repository was changed, nothing queued.

Owner order: a task of one project may wait for a task of another project (typical: an app task waits for a fanin
feature). It is one of the next fanin features, and the UI is part of the concept.

## 1. Verdict

1. The feature is smaller than it looks. Task IDs are unique over all projects, the stored edge needs no new column,
   and the store's readiness check already follows an edge into another project. What refuses the edge today are
   four explicit checks, and what would lie about it are the places that explain a wait from one project's tasks only.
2. The level that makes it useful is `@deployed`: "the running fanind contains this merge". It is true only for the one
   project fanin deploys (itself), so it is offered only there. Everywhere else `@verified` is the honest word.
3. The UI needs no new view. One sentence form ("waits for fanin-12 in fanin: merged, not deployed yet"), both
   directions on the task page, a folded list of the waits between projects, and the cost of an owner item counted
   over all projects.

## 2. Today, with proof

All paths are relative to the repository root at 6c387ec6.

| # | Fact | Where |
|---|---|---|
| T1 | `task add` refuses an after task of another project: `after %q belongs to project %s, not %s`. | `internal/intake/intake.go:229-230` (in `Queue`) |
| T2 | `task edit` refuses it with the same sentence, and its cycle check reads only the task's own project. | `internal/intake/edit.go:166-192` (`checkAfter`: line 177 the refusal, line 181 `tx.ProjectTasks(ctx, task.Project)`, `waitCycle` at 196) |
| T3 | An approved plan refuses it: "a plan waits only on its own project". | `internal/sched/shape_plan.go:282-309` (`checkExternalAfter`, called at 179 and 322) |
| T4 | The planner is told so. | `internal/plan/planner.go:151-152` |
| T5 | IN-6 does not say the opposite. It is about the *text* check ("the text says it needs another task"): that check reads the own project only (`internal/intake/refuse.go:36`, `tx.ProjectTasks(ctx, r.Project)`), so a text that names another project's task is not refused. The sentence "With the edge given, a done predecessor or another project's task, the task is queued" lists three cases in which the *text check* lets the task through; it was never a promise that `--after` takes another project's task. The wording is ambiguous and gets fixed (section 4, D1). | `docs/dev/scenarios/IN-intake-sources.md:31-38` |
| T6 | Levels exist: plain or `@merged` (the predecessor is done) and `@verified` (its post-merge hook passed after its newest merge). The level is part of the stored entry. | `internal/model/after_level.go:9-51`, `internal/store/after_codec.go:10-31`, `internal/store/hook_outcome.go:10-35`; scenarios "CH-64" to "CH-68" at `docs/dev/scenarios/CH-chain.md:551-582` |
| T7 | The task names "internal/store/blockers.go" for the levels. That file is the review blocker ledger and has nothing to do with waits. The readiness rule is in `internal/store/ready.go:84-104` (`edgesFree`). | read both files |
| T8 | The IDs CH-64 to CH-67 are used twice in `CH-chain.md` (after levels at line 551, lanes at line 591). Not part of this change; the new scenarios get their own area (XP, `docs/dev/scenarios/XP-cross-project.md`) so they cannot collide with numbers other open tasks take. | `docs/dev/scenarios/CH-chain.md:551, 591` |
| T9 | Readiness already crosses projects: `ReadyOf` looks a wait up in the project's tasks and falls back to `TaskRef` for any other ID, live or archived. | `internal/store/ready.go:24-34` |
| T10 | Task IDs are unique over all projects (primary key; new ones are `<project>-<n>`; an archived ID is never reused). | `internal/store/migrations/0001_init.sql:4`, `internal/store/ready.go:63-80` |
| T11 | The scheduler loop wakes on every store change and its dispatch pass goes over every project. No wake is per project. | `internal/sched/sched.go:186-200`, `internal/sched/dispatch.go:16-30` |
| T12 | The explanation of a wait is built from one project's tasks in the scheduler (`wi.Open`, `wi.Done` hold only `in.Tasks`), so a predecessor of another project would read "is canceled" and count as stuck. The API builds it from all open tasks but applies the *waiting task's* project facts (paused, workers) to the predecessor. | `internal/sched/queue_wait.go:22-35`, `internal/model/waiting.go:178-218` (lines 202-203: `!open` gives "is canceled"), `internal/api/waiting.go:27-52` |
| T13 | Everything that reacts to a predecessor that ends badly looks for dependents in the predecessor's project only. | `internal/owner/stranded.go:44-64` (`dependents`), `:69-99` (`openWaiters`), `internal/sched/stuck.go:64-84` (`onStuckAt`), `internal/sched/state_budget_pass.go:83-95` (`queuedAfter`) |
| T14 | A replacement must be of the same project, for a cancel and for a supersede. | `internal/owner/cancel.go:192-194`, `internal/owner/supersede.go:162-164` |
| T15 | The deploy record covers fanin's own repository only: `self_deploy.project` is one project; the record keeps `merged`, `deployed`, `deployed_at` and `pending`, the merged tasks no deploy has built yet. A merge that changes none of the deploy paths is never recorded as pending. | `internal/deploy/deploy.go:30-43, 105-150`, `internal/config/drain.go:14`, `scripts/deploy-self.sh:44-56`, DP-4, DP-16 |
| T16 | The pending entry is written by the project's post-merge hook (`deploy-self.sh record`), so it exists before `hook_finished` is appended. The `merged` event carries the pull request head, not the merge commit, so the event log alone cannot answer "is it in the running build". | DP-16; `internal/model/attrs.go:313` |
| T17 | An archived task answers through its tombstone with state, project and superseded_by; its events move to the archive. Nothing keeps a done task from being archived while an open task still waits for it. For `@merged` that is harmless (the tombstone says done). For `@verified` the hook outcome is read from events, so after the archive it reads "unknown" and the edge never frees. This gap exists today inside one project. Read from the code, not reproduced. | `internal/store/tombstone.go:14-35`, `internal/store/archive.go:189-219`, `internal/store/hook_outcome.go` |
| T18 | A cancel without a replacement lets each queued dependent drop its wait and records that as fanind's decision; a cancel with `--cascade` cancels them; a replacement takes the waits over with their level. | `internal/owner/cancel.go:26-44, 140-160, 262-283, 341-380`, OA-22 |
| T19 | The web UI already edits waits as a free text field of IDs. | `internal/api/web/taskedit.js:138`, `internal/api/web/newtask.js:179` |
| T20 | Workers cannot queue tasks: their MCP tools are report, progress, verify, ask, decide, reserve, pr_images and push. Follow-ups come from the review ledger and are created in the parent's project. | `pkg/faninmcp/server.go:14-21`, `internal/store/blockers.go:47-66` |

Not verified by running code: T17 (read only); it is the first failing test of its slice. A fresh reviewer attacked this
concept against the code; what held is worked in and listed in section 13.

## 3. Words

| Word | Meaning here |
|---|---|
| wait | one after edge: task A starts only when task B has reached a level |
| level | how far B must have come: merged, verified ("merged and checked" in the UI), deployed |
| waits between projects | the waits whose two tasks are in different projects |
| the project fanin deploys | `self_deploy.project` of `fanin.yaml`; in practice fanin itself |

The UI words are the approved target's: "waits for <task>", "n tasks wait for this one", "waits for you", "fanin
handles it", workers, checks. No "chain", "edge", "dependency", "predecessor" on a screen.

## 4. Decisions

### D1 The edge

- **Syntax.** Unchanged: an after entry is `<task-id>`, `<task-id>@merged`, `<task-id>@verified` or, new, `<task-id>@deployed`.
  No project prefix. The task ID alone names the project (T10); a second way to say the same thing would only add a
  way to contradict it.
- **Storage.** Unchanged: `tasks.after_ids`, a JSON list of entries; `@deployed` is one more suffix of the codec. No
  migration. The model gets `Task.AfterDeployed []TaskID` beside `AfterVerified` and one method `Task.LevelOf(id)`;
  deployed implies verified.
- **API.** `POST /api/v1/tasks` and `PATCH /api/v1/tasks/{id}` keep their shape (`after: ["fanin-12@deployed"]`).
  Reads gain facts (section 8).
- **CLI.** `fanin task add --project quill --after fanin-12@deployed`, `fanin task edit quill-4 --after fanin-12@deployed`.
- **Import.** A chain file stays one project's chain; its lines wait for the line before. A wait on another project
  is added to a line with `task edit`. Left out on purpose: a chain file is the one input without task IDs.
- **Who may add one.**

  | Source | Cross-project wait | Why |
  |---|---|---|
  | owner (CLI, web, owner MCP) | yes, add and edit | |
  | queue token (orchestrator, `fanin_task_add`) | yes, on add, and by edit on the tasks it queued itself (`checkEditor`, `internal/intake/edit.go:77-89`, IN-11) | this is the typical source: an orchestrator queues the app task and the fanin feature it needs. It gets no new right: it can only make its own tasks wait, and a circle is refused for it as for the owner. |
  | planner (tasks of an approved plan) | no, stays refused (T3, T4) | a planner sees one repository and cannot know another project's IDs. The owner puts the wait on the *plan task* instead (`task add --plan ... --after fanin-12@deployed`): the plan is then made when the feature exists, which is also when the planner can read it. |
  | worker follow-up | not possible, nothing changes (T20) | |
  | fanind itself (reserve wait, fix wait, auto widen) | same project only, as today | these waits are about files of one repository |

- **What a task ID alone is enough for.** Everything: the project is read from the task, the level is `merged`.
  One notice, not a refusal, when a plain wait points into the project fanin deploys from another project:
  `note: quill-4 starts when fanin-12 is merged; fanind may not run it yet. Write fanin-12@deployed to wait for the deploy.`
  The default stays `merged` because CH-64 says a plain entry is the merged level, and a default that depends on the
  project would make the same text mean two things. The web picker preselects "Deployed" for that project instead.
- **The text check (IN-6).** Reworded so it cannot be read as T5 was. It is extended by one case: a text that names
  the *ID* of an open task of another project after a trigger word ("after fanin-12", "needs fanin-12") without the
  wait is refused like a same-project one. Titles stay a same-project match: a title fragment over all projects
  would refuse too much.

### D2 The levels

| Level | Met when | Offered for |
|---|---|---|
| `merged` (plain) | the task at the end of the superseded_by chain is done | every project |
| `verified` | and its post-merge hook passed after its newest merge (CH-65) | every project that has a `post_merge_hook`, for tasks that end with a merge |
| `deployed` | and the fanind that runs now has recorded, after the task's newest merge, that it contains it | only tasks of the project fanin deploys |

**A level that can never be met is refused, not waited for.** Today `@verified` is accepted on a task of a project without
`post_merge_hook` and then never starts (CH-66). The same holds for an analysis task, which ends done without a merge
(`internal/sched/shape_analysis.go:108-116`), and for a task that is already archived (its hook events are gone). Add and
edit refuse these with the way out ("Write <id>."). Where a level stops being reachable later (the pull request was
merged outside fanin, so no hook ran, `internal/sched/merge_after.go:180-197`; the hook failed), the wait is stuck and
the owner is asked (section 5, C15, C16). This changes what is accepted inside one project too; it is deliberate.

**Deployed, exactly.** fanind appends the event `task_deployed` (attr `head` = the commit it runs, 12 characters as stamped; commits are compared with `deploy.Same`) for a task when all of
this holds: an open wait names the task at the level deployed; the task is done; its post-merge hook passed (so the
record step ran, T16); the deploy record is readable and has a deployed commit; the task is not in the record's
`pending` list; and the commit fanind runs is the record's deployed commit. The self-deploy loop does this as the first step of its
tick (every store change and every 30 s, `internal/selfdeploy/selfdeploy.go:81-96`), before the early returns of an idle tick (`:136-139`). The wait is met when the newest
`task_deployed` of the task is newer than its newest `merged` **and** names the commit fanind runs now.

Why this rule:
- It uses what exists. The record already knows which merged tasks no deploy has built (T15), and it already knows
  that a merge with nothing to deploy is not pending, so a docs-only task is "deployed" as soon as its hook passed.
  That is true: the running fanind behaves as if it contained it.
- It is a store read. Readiness stays a pure read of tasks and events (as for verified), and the append is a store
  change, which is the scheduler's wake (T11). No file watcher, no git call in the dispatch path.
- It fails closed. Record unreadable, running commit unknown, hook failed or never ran: no event, the wait stays, and
  the sentence says which of these it is.

**After a rollback.** The level must hold at the moment the waiting task starts, not forever. The `head` in the event
gives that: a deploy that fails its health check and rolls back never records a deployed commit, so nothing is
appended. If fanind is later started on another build, old events name another commit and count for nothing; the
loop appends again only when the record and the running commit agree. A task that already started is not touched:
like a revert after `merged`, a rollback does not pull started work back. This is the smallest rule that never
shows "deployed" for something the running fanind does not have, as far as the record goes.

**The record must be safe first.** `MarkMerged` and `MarkDeployed` each read the record, change it and write it, with no
lock (`internal/deploy/deploy.go:100-146`), and the deploy script records "deployed" after the restart, when merges
run again. A merge recorded in that window can be overwritten and drop out of `pending` without being deployed. That
is a bug of today's deploy view and would make this level lie, so slice 11 (a file lock around every read-change-write)
comes before the level.

**During a deploy** the record and the running commit differ for a short time: the new fanind runs, the script has not
recorded it yet. Tasks deployed earlier then read "not deployed" for those seconds. That state is planned and fanin's
("merged, the deploy is being finished") while a deploy is in flight (the newest `deploy_started` is newer than the
newest `deployed` and `deploy_failed`). Without a deploy in flight (an upgrade by hand that recorded nothing) the same
difference is stuck and the owner's, with the question of C11.

Its one soft spot, said openly: it is as true as the record. If the project's post-merge hook does not run
`deploy-self.sh record`, nothing is ever pending and deployed equals verified. Two guards: `@deployed` is refused
when the project has no `post_merge_hook`, and `fanin doctor` gets a row "self_deploy is set, but the deploy record
has no deployed commit" (slice 20).

**Projects fanin does not deploy.** `@deployed` is refused at add and edit, with the way out:

`after "harbor-3@deployed": fanin deploys only project fanin (self_deploy.project). For harbor write harbor-3@verified (its post-merge hook passed) or harbor-3 (merged).`

Without `self_deploy`: `... fanin deploys no project (self_deploy is not set in fanin.yaml). Write ...`

Why refuse instead of inventing a meaning: "a released version" and "the post-merge hook" are both things fanin
already has names for (the release flow, `@verified`). A project whose post-merge hook deploys it gets exactly
"deployed" from `@verified`. A generic per-project deploy signal is a feature of its own (what is left out, section 10).

### D3 Cycles over all projects

- One graph: every task that is not in a final state (backlog included) and has a wait, over all projects, plus the
  superseded_by of every task a wait names. One read (`Tx.OpenWaits`), one pure type (`model.WaitGraph`). A planned
  change is applied to a copy before the check: new waits of a task, or "old is replaced by new". Without the second
  form a replacement can close a circle the raw IDs do not show: B in the backlog waits for OLD, NEW waits for B,
  OLD is superseded by NEW. Today's `cyclePath` looks only at queued dependents and raw IDs (`internal/owner/stranded.go:52`,
  `internal/owner/cancel.go:209-239`) and lets that through.
- Checked wherever a wait is written: `task edit` (T2), a cancel with a replacement and a supersede
  (`cyclePath`, `internal/owner/cancel.go:210-240`), and the three places where fanind adds a wait itself (reserve
  wait, fix wait, auto widen). Those add same-project waits, but the cycle can close through another project
  (fanin-2 waits for quill-1, quill-1 waits for fanin-3, fanind makes fanin-3 wait for fanin-2).
- `task add` alone cannot close a cycle: a wait must name an existing task, and nothing can wait for an ID that does
  not exist yet. With `--replaces` it can, because the new task takes over the waits on the old one
  (`internal/intake/intake.go:292-299` calls `SupersedeTx`); that path runs the same check.
- Where fanind adds a wait itself and it would close a circle, the wait is not added and the task goes on; a log line
  names the path. Nobody is asked.
- **Atomic.** Every write of a wait already runs inside `Store.Transition`, and the store has one connection
  (`internal/store/tx.go:43-61`: "a Store method called inside fn blocks on the one connection"). Reading the graph
  and writing the wait in the same transition makes two parallel edits serial: the second sees the first one's wait.
  Test: two edits A waits for B and B waits for A, started together against one real SQLite file; exactly one is
  refused with the path, and the graph read afterwards has no cycle.
- **A cycle that exists anyway** (old data, a bug) is shown, not waited out: when the walk of a wait comes back to
  a task it has seen, the wait is stuck with `waits in a circle: quill-4 -> fanin-12 -> quill-4; remove one of these waits`.

### D4 Scheduler

| Topic | Decision | Proof or reason |
|---|---|---|
| Readiness | Unchanged for merged and verified (T9). New: the deployed check in `edgesFree`. | `internal/store/ready.go:84-104` |
| Waking the waiting project | Nothing new. A merge, a passed hook and a `task_deployed` are store changes; every change wakes the loop and the dispatch pass reads the ready tasks of every project (T11). | |
| After a restart | The loop does a full step at start. The deploy is a restart: the self-deploy loop of the new process appends `task_deployed` on its first tick when the record already says deployed, else on the tick after the script wrote the record (at most 30 s later). The state is the event log and the record file, never memory. | `internal/sched/sched.go:158-186`, DP-10 |
| Locks when two projects are touched | None. The project lock is the merge lock of one project (MG-1). Starting the waiting task reads the other project and writes only its own. No operation takes two project locks, so there is no lock order. | `internal/store/lock.go:22-30` |
| A wait added while the task is being picked | Already guarded: the start transaction calls `unedited`, which refuses the start when text, title, model, priority or waits differ from what was picked (IN-9). It compares `After` and `AfterVerified`; the deployed level is added to that comparison (slice 12), else a change from merged to deployed would not be seen. | `internal/sched/dispatch.go:291-303`, `internal/sched/edit_guard.go:12-27`, `internal/model/task_edit.go:35-47` |
| Order between projects | None. Each project keeps its own order, workers and limits. A met wait makes the task ready; its place in its own project's order decides when it starts. | |
| Fix lane | A fix-lane task with an open wait stays queued and holds no lane slot (only a started task holds one). Unchanged. | FX-4, CH-44 |
| Serial projects | A queued task holds nothing in its own project. A started task that has waits counts as a holder in a serial project as today (`internal/model/pileup.go:97`); that is about its own project and stays. | |
| Stacking on the predecessor's branch (open task fanin-1193) | Same project only: another project's branch is another repository. The text of fanin-1193 must say "its only unfinished after task is gating with a pull request **in the same project**". | section 9 |
| Reserved numbers (`reserve_numbers`) | Same project only. `reserveParked` tests `len(t.After) == 0`; it must count the waits of the own project only, else a task with one wait on another project is treated as a member of a number series. | `internal/sched/reserve_wait.go:104` |
| Priority | A waiting high task does **not** raise the task it waits for, in any project. Inside one project nothing inherits priority today (CH-44: a task with a wait stays queued whatever its priority), and reordering another project's queue because of this project's urgency changes a plan its owner made. fanin shows it instead: the row of the task that is waited for says how many tasks of other projects wait, and "Start next" is one tap. | |

### D5 The level a wait shows

One sentence form, built by the daemon and used unchanged by the web UI, the TUI and the CLI:

`waits for <task> in <project>: <state>` and inside one project, as today, `waits for <task>: <state>` (after the
plain-word pass of fanin-1264; until then the same-project form keeps its current wording).

The short form for a narrow row: `after <task> (<project>)`.

| State of the task that is waited for | `<state>` | Class | Whose |
|---|---|---|---|
| queued, nothing holds it | `in the queue` | planned | fanin |
| queued, with an open wait of its own | `it waits for <task> [in <project>]` (one hop, then stop) | as that wait | as that wait |
| queued, its project paused | `<project> is paused` | stuck | you |
| working | `a worker is on it` | planned | worker |
| in checks, merging | `in checks`, `it is merging` | planned | fanin |
| in checks while merges are stopped | `in checks; merges of <project> are stopped` | stuck | fanin or you, as the stop |
| asks the owner | `it waits for your answer` | stuck | you |
| paused task | `it is paused` | stuck | you |
| failed | `it failed` | stuck | you |
| done, level verified, hook failed / not passed | `merged, but its check after the merge failed` / `merged, its check after the merge has not passed` | stuck | you |
| done, level verified or deployed, and it has no merge or its project no hook | `done, but it has no check after a merge, so "merged and checked" cannot be reached` | stuck | you |
| done, level deployed, in the record's pending list | `merged, not deployed yet` | planned | fanin |
| done, level deployed, record and running commit differ while a deploy is in flight | `merged, the deploy is being finished` | planned | fanin |
| done, level deployed, the last deploy failed | `merged, not deployed: the last deploy failed, fanin tries again at <time>` | planned | fanin |
| done, level deployed, record and running commit differ and no deploy is in flight | `merged; fanind runs <a>, the deploy record says <b>` | stuck | you |
| done, level deployed, fanin no longer deploys that project | `merged; fanin no longer deploys <project>, so "deployed" cannot be reached` | stuck | you |
| its project is no longer in the config | `<project> is no longer set up in fanin` | stuck | you |
| the walk comes back to a seen task | `waits in a circle: a -> b -> a; remove one of these waits` | stuck | you |

The walk along waits stops at the first task of another project and names at most one further hop. Today's walk
goes to the root of the chain and explains the root with the *waiting* task's project facts (T12); across projects
that would print another project's "all workers busy" with the wrong numbers.

## 5. When the other side goes wrong or stands still

A is the waiting task (project quill), B the task it waits for (project fanin). "Told" means a push or an Inbox
item; everything is also in both tasks' activity. No row creates a new kind of question.

| # | Case | What happens | Who is told | The one sentence |
|---|---|---|---|---|
| C1 | B failed | A stays queued, class stuck. B's own failure is the owner's item, as today. A gets the stuck question only when B has no open question of its own, so ten tasks behind one failure are one item, not eleven. The rule sits in the one place that builds the question, so it also holds at every start of fanind, where all queued tasks are asked again (`internal/sched/sched.go:186`). It changes today's behaviour inside one project too (section 12). Retry or replacement of B frees A by itself. | the owner, once, on B; the cost names quill | `waits for fanin-12 in fanin: it failed` |
| C2 | B canceled, no replacement | fanin decides: A drops the wait, the release is recorded as fanind's decision (OA-22, T18), A starts when its turn comes. The cancel is an approval; its sheet names A and its project before the owner confirms: "3 tasks no longer wait for it and can start: quill-4 (quill), ...". | nobody after the fact; the owner saw it on the approval | activity of A: `fanin dropped the wait for fanin-12: it was cancelled without a replacement` |
| C3 | B canceled with the tasks that wait (cascade) | A is canceled with it, in whatever project it is. The approval names each one with its project. | the owner, on the approval | effect line: `Cancelled together with the 3 tasks that wait for it: quill-4 (quill), ...` |
| C4 | B replaced (cancel with a replacement, or superseded) | The wait moves to the replacement and keeps its level. The replacement must be of B's project (T14): the level deployed means something only there, and "the task that replaces it" in another repository is a new task, not a replacement. | nobody | `waits for fanin-14 in fanin: in the queue`; activity: `fanin moved the wait from fanin-12 to fanin-14: fanin-12 was replaced` |
| C5 | B superseded by a task of a third project | Refused at the supersede (T14): `replacement "atlas-3" belongs to project atlas, not fanin`. If old data holds such a chain, the walk follows it and the level is checked against the end's project. | the caller | as refused |
| C6 | B asks the owner | A waits, class stuck. No question on A. B's Inbox item counts A: "blocks 3 tasks, 2 of them in quill and harbor". | the owner, on B | `waits for fanin-12 in fanin: it waits for your answer` |
| C7 | B's project paused | A waits, class stuck. The pause item of the Inbox counts A. A pause with an end time is fanin's (it resumes by itself) and the wait is planned. | the owner, on the pause | `waits for fanin-12 in fanin: fanin is paused` |
| C8 | Merges of B's project are stopped | A waits. The stop is the owner's item only when no fix runs (as fanin-1250 defines); its cost counts A. | as the stop | `... in checks; merges of fanin are stopped` |
| C9 | B done and archived | Unchanged for merged (the tombstone answers). For verified and deployed a done task that an open task still waits for is **not archived** (one more condition in `archivable`); this closes T17 for one project too. | nobody | none |
| C10 | B merged, deploy does not happen | The deploy has its own alarms (`deploy_failed`, the retry). A's sentence names them. | the owner through the existing deploy alarm | `merged, not deployed: the last deploy failed, fanin tries again at 14:20` |
| C11 | `self_deploy` removed or moved while A waits at deployed; or record and running commit differ with no deploy in flight; or the record cannot be read | The level cannot be reached. A is stuck; the stuck question (extended, see below the table) offers "wait for merged and checked instead" (recommended), "remove the wait", "cancel quill-4". fanin does not lower the level itself: it would start work the owner tied to a deploy. | the owner | `merged; fanin no longer deploys fanin, so "deployed" cannot be reached` |
| C12 | B's project removed from the config | A reload that drops a project a task of another project waits for is refused, in the manner of ADR-0007: `409: project fanin: quill-4 (quill) waits for fanin-12; remove the wait or finish it first`. After a restart with such a config (which cannot be refused without stopping the daemon), A is stuck with the extended stuck question (remove the wait, cancel). | the caller of the reload; else the owner | `fanin is no longer set up in fanin` (with the project name) |
| C13 | A's own project is paused or held | Unchanged: the wait is named first, as today; when it is met, A's own reason shows. | | |
| C14 | B is in the backlog | A waits for a task nobody will start: stuck, the owner's. The extended stuck question offers "Leave it; I will queue it", "Remove the wait", "Cancel". | the owner | `waits for fanin-12 in fanin: it is in the backlog` |
| C15 | A waits at verified or deployed and B ended without a hook (merged outside fanin; the project lost its hook) | Refused at add and edit where it is known then (D2). Later: stuck, the extended stuck question offers "Wait for merged instead" (recommended), "Remove the wait", "Cancel". | the owner | `done, but it has no check after a merge, so "merged and checked" cannot be reached` |
| C16 | B merged, its check after the merge failed | A is stuck. While the failed hook has an open owner item of its own, A asks nothing; otherwise the extended stuck question as C15. | the owner | `merged, but its check after the merge failed` |
| C17 | B is on a circle (old data) | stuck; the extended stuck question offers "Remove the wait", "Cancel". | the owner | `waits in a circle: a -> b -> a; remove one of these waits` |

**The extended stuck question.** Today a queued task is asked about only when its wait ends in a failed or cancelled task
(`internal/owner/stuck.go:295-299`, `internal/owner/stranded.go:28-42`), and `task release` refuses every other wait
(`stuck.go:178-187`). So C11, C12, C14, C15 and C17 would be silent today. Slice 06 extends the one function that
decides (`strandedOn`) by the reasons backlog, hook failed, no hook, project gone, circle; slice 14 adds "cannot be
deployed". Each has fixed options and a recommendation; `task release` accepts them all. It is one question class, the
existing one, so automatic answers and the autopilot treat it as today.

**No silent endless wait**, checked row by row: every state is either planned with a driver (fanin, a worker, the deploy
loop), or stuck and then somebody's item: the open question, failure or pause of the task waited for (C1, C6, C7, C8),
whose cost names the waiters, or the extended stuck question on the waiting task (C11, C12, C14 to C17).

The 24-hour budget of a queued wait is **not** a backstop for these. It arms only for the wait kinds predecessor,
active pull request and parked ceiling, and not while the task waited for is itself queued, running, in checks or with
the owner (`internal/sched/state_budget.go:30, 300-311, 358-368`). It keeps covering what it covers today, also across
projects: slice 07 arms it with the waiting task's own project limits (today `budgetOnEvent` would use the limits of
the project of the task that changed, `internal/sched/state_budget_pass.go:30-50`), slice 19 keeps the new wait kind
in its list.

## 6. Existing behaviour that assumes one project

Searched: `ProjectTasks(`, `.After`, `after_ids`, `waitCycle`, `cyclePath`, `fix`, `supersede`, `cascade`, `plan`, budgets, statistics, learning, autopilot.

| Place | Today | Verdict |
|---|---|---|
| `intake.Queue` (intake.go:222-231) | refuses another project | change: allow; level deployed validated (D2) |
| `intake.checkAfter`, `waitCycle` (edit.go:166-218) | refuses; cycle over own project | change: allow; cycle over all projects (D3) |
| `refuseNamedPredecessor` (refuse.go:33-45) | own project's tasks | change: also an ID of another project's open task (D1) |
| `afterFinding` (thin.go:78-89) | warns on a done or canceled wait | unchanged; it reads the task, whatever its project |
| `intake.Lint`, chain import (chain.go) | lines wait for the line before | unchanged |
| `checkExternalAfter` (shape_plan.go:282), planner prompt (planner.go:151) | own project | unchanged on purpose (D1); the prompt gains one sentence: "the owner can make the whole plan wait for a task of another project" |
| `Store.ReadyOf`, `edgesFree` (ready.go) | crosses projects already | change: deployed level only |
| `model.WaitingOf`, `waitingOnChain` (waiting.go:178-218) | walks to the root with one project's facts | change: stop at the project border; states of section 4, D5 |
| `recordQueueWaits` (sched/queue_wait.go:22-35) | Open/Done from the own project | change: add the tasks of other projects that the queued ones wait for, and their project's pause |
| `setWaiting`, `openAfterOf` (api/waiting.go) | all open tasks, but the waiting project's facts | change: per-project facts for the task waited for; deployed |
| board, attention (api/board.go:108-131, api/attention.go:168-185) | `open[id]` over the snapshot, "dead wait" for failed or canceled | unchanged in logic (the snapshot is global); the reason sentence comes from the daemon |
| `cmd/fanin` status, why, task list (cmd_status.go:121, why) | print IDs and the daemon's sentence | change: the project beside a task of another project; "waited for by" in `why` |
| `owner.dependents`, `openWaiters` (stranded.go) | own project | change: all projects. This one function carries cancel (release, cascade, replacement), supersede and the effect lines of an approval |
| `checkReplacement`, `checkSupersede` | replacement of the same project | unchanged on purpose (C4, C5) |
| `stuckQuestion`, `strandedOn`, `releaseTx` (owner/stuck.go:170-200, 295-320; stranded.go:28-42) | only failed and cancelled ends are asked about or released | change: the reasons of section 5; asked once (C1) |
| `askAllStuck` (sched/stuck.go:28-40, called at sched.go:186) | asks every queued task again at start | unchanged; it calls the changed `stuckQuestion`, so the "once" rule holds at start |
| `intake.Queue` with `--replaces` (intake.go:292-299) | calls `SupersedeTx` | change: covered by the graph check with the planned replacement |
| `unedited`, `TaskText.Changed` (sched/edit_guard.go:12-27, model/task_edit.go:35-47) | compare After and AfterVerified | change: the deployed level is part of the comparison |
| `budgetOnEvent` (state_budget_pass.go:30-50) | arms waiters with the event project's limits | change: the waiter's own project |
| `MarkMerged`, `MarkDeployed` (deploy/deploy.go:100-146) | read, change, write without a lock | change: a file lock (slice 11) |
| `recordQueueWaits` hook outcomes (sched/queue_wait.go:22-35) | never fills `WaitInput.Hooks`, so the scheduler explains a passed verified wait wrongly even inside one project | change: filled (slice 01) |
| API readers of `AfterVerified` (api/hook_outcomes.go, `openAfterOf`) | two levels | change: `LevelOf`, three levels |
| `cyclePath` callers (cancel.go:198-206, supersede.go:187-193) | `ProjectTasks` | change: the graph of D3 |
| `rewiredVerified` (cancel.go:256-268) | carries the verified level over | change: carries deployed too |
| `closeUnstranded` (supersede.go:207-235) | closes stale stuck questions of one project | change: of every project that had a dependent |
| `releaseCanceledTx`, `owner/stuck.go` release | by the task's own waits | unchanged (reads the waiting task) |
| `Reconciler.onStuckAt` (sched/stuck.go:64-84) | asks or closes for dependents of one project | change: all projects, and the rule of C1 (no second question while B has one) |
| `queuedAfter` (state_budget_pass.go:83-95), `livePredecessor` (state_budget.go:329-345) | re-arm filter `t.Project == project`; liveness by `Store.Task` (already global) | change: drop the project filter. Same lines as open task fanin-1186 (section 9) |
| driver check `afterOpen` (sched/driver.go:145) | `pr.open` of the pass | checked in slice 01 by a test: the pass's open set must contain the other project's task, else a queued waiter reads as undriven |
| reserve wait (reserve_wait.go:104), `HeldPR` (pileup.go:97) | `len(t.After)` | change reserve wait to own-project waits (D4); `HeldPR` unchanged |
| fix wait, reserve wait, auto widen (`parkAfter` at sched/shape_blocked.go:336, called from :328 and reserve_wait.go:95; `waitOn`) | add own-project waits | unchanged, plus the circle check of D3 inside `parkAfter` and `waitOn` |
| fix cause, fix dedup (`store/fixcause.go`, `intake/fixfor.go`) | own project | unchanged: a fix belongs to one repository |
| milestones (`milestone/*.go`) | own project | unchanged; a milestone task may wait for another project like any task |
| archive (`archivable`, archive.go:189-219) | no rule for open waits | change: C9 |
| statistics: `AfterWindowData` (afterwindow.go:22-45) | edges and events of one project when filtered | change: with a project filter also read the events of the tasks waited for in other projects, else the window of such an edge is empty |
| statistics: wait kinds (`queued_by_kind`, the queue_wait row) | kind `predecessor` | change: new kind `other_project` for a wait whose task is in another project, so time can be told apart without a join |
| bottleneck read (open task fanin-1218) | "a predecessor wait gives nothing" | must change: a wait for another project is a cause (section 9) |
| budgets of cost and tokens | per task and project | unchanged |
| learning loop (`internal/learn`), learn tasks | per project | unchanged |
| autopilot, automatic answers | by question class | unchanged: the stuck question of C1, C11, C12 keeps its class |
| self-deploy (`internal/selfdeploy`) | triggers and records the deploy | change: appends `task_deployed` (D2) |
| deploy blockers (`internal/deploy/blockers.go`, DP-16) | pending tasks with live runs | unchanged |
| config reload (ADR-0007) | refuses dropping a project with live tasks | change: also one that another project waits for (C12) |
| PR close, sweeps, salvage, gated, parked, verify maintain | one project's own tasks | unchanged: none reads waits |

## 7. Migration

No schema change for the edge. Old databases and open tasks keep working: every stored entry stays valid, the new
suffix is additive, an older fanind never sees `@deployed` because only the new one accepts it (a downgrade with such
an entry stored fails the task read with "unknown level", which is the fail-closed answer; `docs/user/operation.md`
says to edit those waits before a downgrade).

New event type `task_deployed` (state class, attr `head`): event types are constants, not schema. New wait kind
`other_project`: the queue_wait row stores the kind as text. One changed query (`archivable`).

## 8. UI

The frame is the approved target (Inbox, Work, Report, Ask; `docs/dev/design-concept.md`). Nothing of it is redrawn.
The mockup shows every place below; its control bar steps fanin-hooks-12 through eight states.

### Places

| Place | What it shows | New or changed |
|---|---|---|
| A row (Work, Next; the Next cell of a project card; the project page) | the wait line under the title: "waits for fanin-hooks-12 in fanin: merged, not deployed yet" | the sentence; the line has a reserved height |
| Task page, "Waits for (n)" | one row per wait: title of the task waited for, ID, project, state, a fixed-width pill (done / not yet / waits for you), the level button, Remove | **new section**. The target drew only the other direction |
| Task page, "n tasks wait for this one" | as in the target, each row now with project and "starts when this is merged / deployed"; above 6 rows a line of counts per project and "Show all n" | changed |
| Work, Next: "Waits between projects (n)" | a folded card above the project queues: one line per open wait that crosses a project, those that wait for the owner first | **new**, a list |
| Work, Now: the sentence of a project card | "1 task waits for fanin-hooks-12 in fanin: merged, not deployed yet." Amber with "Open in Inbox" only when the end is the owner's | uses the target's sentence slot |
| Inbox | no new item kind. An item's cost counts all projects: "blocks 3 tasks, 2 of them in quill and harbor"; the open item lists the waiting tasks with their project marker. A paused project: "fanin is paused. 6 tasks wait, 2 of them in quill and harbor." | changed cost line |
| Approval of a cancel | the effect lines name the tasks of other projects (C2, C3) | changed text |
| Report, "Where the time went" | a cause "A task waited for a task of another project", split by what was missing | named only; the page is redrawn separately |
| System, Deploy | under a merged, not deployed task: "1 task waits for this deploy: quill-push-4 (quill)" | one line |
| Add a task | "Starts after (optional)" with the same picker | **new field**; replaces the free ID field of today's form |

### Adding, changing, removing a wait

The target has no place to edit waits (its task page shows "n tasks wait for this one" and, for a queued task,
"Change its place"). The edit goes on the **task page of a queued task**, in the section "Waits for", and into
"Add a task". Not into the queue row: the row's actions are about order.

- **Add a wait…** opens one sheet: Project (the project fanin deploys first, the own project marked), Task (open
  tasks of that project), "It starts": Merged / Merged and checked / Deployed. "Deployed" is preselected for the
  project fanin deploys and off for any other, with the reason on the button: "fanin deploys only itself. For harbor,
  'Merged and checked' covers a deploy that its check after the merge does." A choice that would close a circle
  shows the path in the sheet and keeps "Add the wait" off. Adding is reversible: it happens at once, with Undo.
- **Starts: <level>** on a wait opens the three choices.
- **Remove**.
- **Confirm or undo**, by the target's rule 4: removing a wait or lowering a level is reversible, so it happens at
  once with Undo, **unless** it is the last thing that holds the task back. Then the task can start within seconds
  and Undo would be a lie, so there is the one sheet: "Remove the wait? fanin-hooks-12 in fanin: merged, not deployed
  yet. Without the wait nothing holds quill-push-4 back: it starts as soon as a worker is free. Once it has started,
  the wait cannot be put back." Buttons "Keep the wait" and "Remove and let it start".
- A task that has started shows its waits read-only: "It has started, so its waits can no longer change."
- Offline or stale: the buttons are off, as everywhere in the target.

### Many waits

Six projects, a chain over three projects, ten tasks behind one: all three are in the mockup
(`#task/orchard-sync-6`, `#task/fanin-api-20`, `#work/next`).

**A small overview of the edges between projects: a list, no graph.** The target already decided against the drawn
dependency graph ("a dependency is the sentence 'waits for <task>'"), and the facts support it here: the question
the owner has is never "what does the graph look like" but "what holds this up and is it mine". A list sorted by
"waits for you first" answers that on a phone in one glance; a graph of six projects does not fit 412 px. The list
is folded by default and sits where the order is (Work, Next), so it costs one line when nobody needs it.

A chain is read one hop at a time: orchard-sync-6 says "waits for quill-push-4 in quill: it waits for
fanin-hooks-12 in fanin". The second hop is a link away.

### Nothing moves when a label changes

- The wait line of a row reserves two lines below 600 px and one line from 600 px; every sentence of section 4 fits
  (checked: section 11).
- The pills that change (done / not yet / waits for you; the actor pill of the task page) have a fixed minimum width.
- The sentence of the task page's state card reserves three lines on a phone and two from 600 px; the sentence slot
  of a project card is always present, hidden when empty.
- The Inbox badge keeps its place when the count is 0.

What still moves, on purpose: a row that leaves a list (the task started), and a decision card that appears on a
task page. Those are content, not labels.

### What goes away

One thing: the free text field "Waits for (task ids)" of today's task edit and new-task forms (T19). The rows and
the picker replace it; the picker's task field still takes a typed ID. Nothing else shown today is removed.

### TUI and CLI

They print the daemon's sentence unchanged. Additions:

```
$ fanin why quill-push-4
quill-push-4 is queued.
waits for fanin-hooks-12 in fanin: merged, not deployed yet
  level deployed · merged 14:02 · fanind runs 3f2a1c9, which does not contain it yet
tasks that wait for quill-push-4: orchard-sync-6 (orchard)

$ fanin task list --project quill
quill-push-4   queued   after fanin-hooks-12@deployed (fanin)   Send a push when a guide is published

$ fanin task add --project quill --after fanin-hooks-12 --task "..."
queued quill-push-5
note: quill-push-5 starts when fanin-hooks-12 is merged; fanind may not run it yet. Write fanin-hooks-12@deployed to wait for the deploy.
```

The TUI's rows use the short form `after fanin-hooks-12 (fanin)` and the full sentence in the detail; no TUI slice of
its own is needed beyond not cutting the short form before the project.

### API and store changes

| Where | Change |
|---|---|
| `model.AfterLevel` | `AfterDeployed`; `Task.AfterDeployed`, `Task.LevelOf` |
| `model.Waiting`, `wire.Waiting` | `root_project` (empty inside one project), `level`; kind `other_project` |
| `model.WaitInput` | `Deployed map[TaskID]bool`; `Foreign map[TaskID]ForeignTask` (state, project, its project's pause, its own first open wait) |
| `wire.Task` (snapshot and task detail) | `waits[]`: `{task, project, title, level, met, text}`; `after` stays |
| `GET /api/v1/tasks/{id}` | `waited_by[]`: `{task, project, title, level}` |
| inbox items (open tasks fanin-1249, fanin-1250) | `blocks` counts every project; new `blocks_projects[]` |
| confirmation effects (open task fanin-1246) | each effect task carries its project |
| store | `Tx.OpenWaits`, `Store.DeployedOf(ids, running)`; `archivable` condition; event `task_deployed` |
| errors | 400 with the sentences of D1 to D3; 409 for the refused reload (C12) |

No new route. The list "Waits between projects" is the open tasks' `waits[]` filtered by project in the client.

### What the statistics page needs (named only)

- Queue time under the kind `other_project`, split by what was missing: not merged, not checked, not deployed, waiting for you.
- Per project the other direction: "tasks of other projects waited n h for tasks of this project".
- In "Where the time went": a wait for another project is a cause of the *waiting* project, with the fact line
  naming the other project; a chain is counted once at its end.

## 9. Open tasks of fanin that this touches

Read: the list of the 178 open fanin tasks and their texts, as handed in with this order.

| Task | Relation | What to do |
|---|---|---|
| fanin-1186 (24 h alarm measures the wait chain) | same lines: `livePredecessor`, `queuedAfter` | **must come first** for slice 07, which builds on the lines it rewrites |
| fanin-1264 (plain words in waiting sentences) | same file `internal/model/waiting.go` and the same sentences | no order. Same file as slice 01. The cross-project sentences are written in plain words from the start; whichever merges second keeps the other's lines. Making slice 01 wait would put the whole feature behind a chain of four UI tasks |
| fanin-1193 (start on the predecessor's gating branch) | assumes the after task is in the same repository | **text must change**: "in the same project"; no order between the two |
| fanin-1187 (a follow-up waits for the source PR) | adds same-project waits in `SaveBlockers` | no change; its "failed source" rule stays same-project |
| fanin-1235 (park behind an open fix task) | adds same-project waits through `parkAfter` | **text gains one line**: nothing: its wait goes through `parkAfter`, which slice 09 guards; no order |
| fanin-1218, fanin-1219, fanin-1141 (bottlenecks) | "a predecessor wait gives nothing" | **text must change**: a wait of kind `other_project` is a cause; slice 19 delivers the kind |
| fanin-1286 to fanin-1289 (queue wait seconds by reason) | store the kind per stretch | overlap: slice 19 adds a kind; whichever lands second adds it to the labels |
| fanin-1249, fanin-1250 (inbox items, paused projects) | `blocks` counts one project's tasks | **text must change**: count all projects and fill `blocks_projects`; else slice 25 does it afterwards (it waits for fanin-1250) |
| fanin-1246 (a confirmation carries its effects) | effect lines of a cancel | **text must change**: each effect task with its project |
| fanin-1266 (one sentence per project) | kinds of what holds a project back | **text must change**: one more kind, `other_project` ("n tasks wait for <project>") before `other` |
| fanin-1267, fanin-1268 (Work, Now and Stuck) | draw the sentences | no change; slice 24 (the list on Work, Next) **waits for fanin-1268**, the last task that builds the Work view |
| fanin-1263 (plain words on the task page) | same file as slice 21 (`taskpage.js`) | **must come first** for slice 21 |
| fanin-1188 (deploy view shows titles) | same view as the line "1 task waits for this deploy" | that line is not in a slice of this set: add it to fanin-1188's text (it needs `waited_by` of slice 15) or leave it out |
| fanin-1183 (chain lint and text references) | the text check | no change |
| fanin-1058, fanin-1059 (stop marker) | order of a queue | no change: a task below the stop line that others wait for shows "below the stop line" as its own reason, which the wait sentence passes on through "it waits ..." |
| fanin-718 to fanin-720 (TUI) | print the daemon's sentence | no change |

## 9a. The slices

`slices.json` and `texts/<order>.md` hold 26 complete task texts. Each is planned for at most 8 files and 400 lines.

| Order | What | Model | Waits for |
|---|---|---|---|
| 00 | docs(chain): the concept, the mockup and the decision record for waits between projects | sonnet | nothing |
| 01 | fix(sched): a wait for a task of another project is explained from that task | opus | 00 |
| 02 | fix(api): the API explains a wait on another project from that project | sonnet | 01 |
| 03 | feat(store): one graph of the open waits of all projects | opus | 00 |
| 04 | fix(owner): cancel, replace and supersede reach the waiting tasks of other projects | opus | 03 |
| 05 | feat(intake): task add takes an after task of another project | sonnet | 01, 02, 04 |
| 06 | fix(owner): a wait that can no longer be met asks the owner once | opus | 04 |
| 07 | fix(sched): a task that fails reaches the waiting tasks of every project | opus | 06, fanin-1186 |
| 08 | feat(intake): task edit takes a wait on a task of another project | sonnet | 05, 03 |
| 09 | fix(sched): the waits fanind adds itself stay correct beside waits on other projects | opus | 03 |
| 10 | fix(store): a done task that an open task still waits for is not archived | sonnet | 03 |
| 11 | fix(deploy): the deploy record is changed under a lock | opus | nothing |
| 12 | feat(model): the after level deployed is parsed and stored | sonnet | 08 |
| 13 | feat(selfdeploy): fanind records which merged tasks the running build contains | opus | 11, 12 |
| 14 | feat(store): a deployed wait is met only while the running fanind contains the task | opus | 13, 01, 06 |
| 15 | feat(api): a task lists what it waits for and who waits for it, with project and level | opus | 14, 02 |
| 16 | feat(intake): after takes @deployed for tasks of the project fanin deploys | sonnet | 14, 15 |
| 17 | fix(reload): a reload does not drop a project that tasks of another project wait for | sonnet | 03, 01 |
| 18 | feat(cli): why and the task list name the project of a wait | sonnet | 15 |
| 19 | feat(stats): queue time behind another project has a kind of its own | sonnet | 05 |
| 20 | feat(doctor): a row for a deploy record that names no deployed commit | haiku | 16 |
| 21 | feat(ui): the task page shows what a task waits for and who waits for it | sonnet | 15, fanin-1263 |
| 22 | feat(ui): adding, changing and removing a wait on the task page | sonnet | 21, 16, 08 |
| 23 | feat(ui): Add a task has "Starts after" with project, task and level | sonnet | 22 |
| 24 | feat(ui): Work, Next lists the waits between projects | sonnet | 15, fanin-1268 |
| 25 | feat(api): an inbox item counts the waiting tasks of every project | sonnet | 15, fanin-1250 |

- **Useful alone through the CLI: 00 to 05.** After 05, `fanin task add --project quill --after fanin-12` (and `@verified`)
  works. The door is the sixth slice, not the first, on purpose: 01 to 04 make the sentence, the API and cancel/replace
  right for a wait that crosses a project, and opening before them would show "is canceled" for a healthy task and let a
  replacement close a circle. 01 and 03 can run in parallel. Known gaps right after 05, named in its text: no edit yet
  (08), and the owner question of a failed task's waiter in another project appears only at the next start (06, 07).
- **06 to 10** make it safe to live with: the owner question, failure, edit, fanind's own waits, archive.
- **11 to 16** add the level deployed. 11 fixes a bug of today and can be queued at once. Until 16 merges, `@deployed`
  is refused with a sentence that says so.
- **17 to 20**: reload refusal, CLI, the statistics kind, the doctor row. **21 to 25**: the web UI and the Inbox cost.
- Slice 00 copies this concept and the mockup into the repository; the two files must be attached to that task.
- Models: opus where a slice changes the scheduler, an owner command, a lock or a public contract (guideline T3);
  sonnet for settled, bounded changes; haiku for the doctor row. 10 opus, 15 sonnet, 1 haiku.

## 10. Left out

- A deployed level for projects fanin does not deploy (a per-project deploy signal). `@verified` covers a hook that
  deploys.
- Waits of plan tasks on other projects, by the planner.
- Cross-project waits in a chain file.
- Priority that travels along a wait.
- A drawn graph.
- A wait on "the next release of project x" instead of a task.
- A second fanind: waits between two daemons.

## 11. Checks on the mockup

Rendered in the Playwright container (`mcr.microsoft.com/playwright:v1.65.2-noble`, `--network none`) at 360, 412, 744x1133
and 1280 px, light and dark, every route in each of the 8 states: 8,430 page loads and 6,278 clicks on every
button, link and sheet at 412 and 1280 px.

| Check | Result |
|---|---|
| sideways scroll (document wider than the viewport), all widths, both themes | none |
| console errors, failed clicks | none |
| requests to anything but the file itself | none |
| contrast of every text against its background (computed, WCAG AA 4.5:1, 3:1 for large text) | no finding |
| touch targets under 44 px at 360 and 412 px | none |
| a changing label moves what is below it: positions of every later block compared over the 8 states, per route, at 360, 412, 744x1133 and 1280 | no shift (first run: 44 shifts, in the task page, the project cards and the wait rows; fixed by reserved heights and one-line titles) |
| wait lines longer than their reserved lines | none |

Screenshots are in `shots/`; I looked at the task page, the list on Work, Next, the Inbox, the sheets and the
replaced state at 412 and 744 px. `review.html` was rendered at 360, 412, 744 and 1280 px, light and dark: no sideways
scroll, all pictures load, no outside request.

## 12. Open for the owner

Everything above is decided. Three points are real trade-offs of yours; each has a recommendation and the slices are
written for it:

1. **A cancel without a replacement lets the tasks of other projects start without the feature (C2).** That is
   today's rule inside one project, and the approval names them before you confirm. The alternative is to keep
   tasks of *other* projects waiting and ask you per task. Recommendation: keep one rule for all waits. If the app
   task should not run without the feature, the approval offers the other button: cancel it together with the tasks
   that wait.
2. **One question per failure instead of one per waiting task (C1).** Today every task that waits for a failed task
   gets its own question, also inside one project. With waits between projects that multiplies. Recommendation: while
   the failed task has an open question, its waiters ask nothing; their line says why they wait and the failed task's
   item says how many it blocks. This changes today's behaviour inside one project too (slice 06).
3. **`@verified` is refused where it can never be met (D2).** Today it is accepted on a project without a post-merge
   hook and the task then never starts. Recommendation: refuse with the way out. A script that queues such waits today
   gets an error instead of a task that hangs.

## 13. What the attack found

One fresh reviewer read this concept and the task texts against the code. Twenty findings; I checked seventeen of them
in the code myself before changing anything (all seventeen held) and took the other three as stated. Where each went:

| Finding | Change |
|---|---|
| The stuck question is asked only for failed or cancelled ends, so "unreachable" waits would be silent | the extended stuck question (section 5, slice 06) |
| `@verified` can never be met for analysis tasks, merges outside fanin, projects without a hook | refused at add and edit; C15, C16 |
| The deploy record loses updates; a task could read deployed without being built | slice 11 before the level |
| Record and running commit differ during every deploy | planned while a deploy is in flight (D2, D5) |
| The scheduler never fills hook outcomes; done tasks of another project would read as open | slice 01 |
| The 24-hour budget is no backstop for paused, asked or running ends | claim removed; section 5 says what covers each case |
| Budgets would be armed with the wrong project's limits | slice 07 |
| "Once, not per waiter" would be undone at every start | the rule moved into `stuckQuestion` (slice 06) |
| A supersede can still store a circle through a backlog task (taken as stated) | `WaitGraph` with planned replacements (D3, slices 03, 04) |
| A change of the level alone is invisible to the edit comparison and the start guard | slice 12 |
| New event types cannot be registered in the files the slices allowed; one caller file was wrong; `release --level` had no home | slices 09, 13, 16 corrected; the option became an answer of the stuck question |
| "00 to 02 tell the truth" was false (taken as stated for the API part) | the door moved behind the preparation (section 9a) |
| The start race I had flagged does not exist (`unedited`) | D4 corrected, the slice dropped |
| The queue token can edit its own tasks; `task add --replaces` can move waits | D1 and D3 corrected |
| The archive rule missed superseded chains and waits added after the archive (taken as stated) | slices 10 and 05 |
| The call in the self-deploy tick would not run when idle | first step of the tick (slice 13) |
| Line numbers of T1 and T12; "full commit" | corrected |
