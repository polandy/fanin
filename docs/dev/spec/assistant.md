# Assistant spec

Status: **draft**, not approved, not implemented. The owner has agreed to the frame only (see the
[concept](../mockups/assistant/concept.md#why)); the views, the tier, the budgets and the slices below are a
proposal. Its requirements are AS-1 to AS-52; each moves into [`scenarios.md`](../scenarios.md) (area `AS`) with the PR
that implements it, together with its test. Concept, views, failure modes, decisions and the open choices:
[concept](../mockups/assistant/concept.md); mockup: [`index.html`](../mockups/assistant/index.html). Builds on
[autopilot](autopilot.md), the operator run (`docs/dev/spec/operator-run.md` on the branch `concept/operator-run`,
requirements OR-1 to OR-46), [ADR-0018](../adr/0018-automatic-owner-answers-and-workers-never-ask.md),
[ADR-0023](../adr/0023-two-step-confirmation-with-a-separate-credential.md), the [owner channel](owner.md), the
[MCP tiers](owner-mcp.md), [stats](stats.md), [store](store.md) and [ui](ui.md).

The assistant answers the owner's messages in the web UI. One message starts one bounded headless model run. The run
reads fanin through a closed tool tier and proposes changes as cards; it changes nothing. A tap by the owner runs the
normal owner command.

## Terms

- **Thread**: a list of turns with a title, context references and a state (`open`, `closed`).
- **Turn**: one owner message, at most one model run, one answer. States: `queued`, `running`, `done`, `stopped`
  (by the owner or a cap, with the reason), `failed` (with the reason: `quota`, `process`, `timeout`, `restart`,
  `budget`, `off`).
- **Reference**: a typed pointer the model or the client names (`task:<id>`, `project:<name>`, `question:<id>`,
  `run:<id>`, `operator_run:<id>`, `measure:<key>`, `view:<route>`, `doc:<page>#<anchor>`). The server resolves it.
- **Proposal** (card): a row that names one owner command, its target, its values and a guard. Source
  `assistant_turn` or `analysis`; the operator run's proposals (OR-34) are rows of the same table with the source
  `operator_run`.
- **Change set**: one proposal that holds many queue ops.
- **Turn token**: a random token minted per turn; its hash is on the turn row.

## Threads and turns

- Tables `assistant_threads` (id, title, state, context refs, created, last turn, closed, close reason),
  `assistant_turns` (id, thread, seq, state, reason, owner text, answer text, model, tokens in and out, first text
  at, ended at, token hash, read log, flags `outside_text` and `wrong` with its note) and `assistant_files` (id,
  turn, name, type, size, body). Events without a task: `assistant_turn_started`, `assistant_turn_ended` (state,
  reason, tokens, reads, cards), `assistant_proposed`, `assistant_marked_wrong`. No event carries thread text
  (AS-1).
- A turn starts only by `POST /api/v1/assistant/threads/{id}/turns` (or the create route with a first message)
  on the owner tier with a session, the proxy or the bearer. The queue token, a run token, the operator token, a
  webhook and a timer start none. Nothing in fanind creates a turn by itself (AS-2).
- The owner's text passes `forge.Redact` before it is stored; a changed text sets `redacted` on the turn and the
  answer of the route says so (AS-3).
- Context references sent by the client are resolved before the turn starts; one that names nothing is dropped
  and listed in the route's answer. A reference is never free text (AS-4).
- One turn runs at a time in the daemon; a second is `queued` and starts when the first ends. A message to a
  thread with a running turn is refused with 409 (AS-5).
- A thread closes by the owner (`POST .../close`), `assistant.idle_close` (24h) after its last turn, or at
  `turns_per_thread`. Closing sets every `open` proposal of the thread `expired`. A closed thread takes no turn
  (AS-6).
- A daemon start marks a `running` or `queued` turn `failed` with `restart`. No turn is started twice and none
  is retried by fanind (AS-7).
- `DELETE /api/v1/assistant/threads/{id}` (owner tier, one confirmation in the UI) deletes the thread's turns,
  files and non-taken proposals. A taken proposal keeps its row without the reason text; the events it caused
  stay (AS-8).
- The daily prune pass ([ADR-0025](../adr/0025-event-retention.md)) deletes a thread `assistant.retention` after
  it closed, with the rule of AS-8 (AS-9).
- Reads: `GET /api/v1/assistant/threads` (cursor), `GET .../threads/{id}` (turns, proposals with their current
  state, the analysis tasks whose origin is the thread with their state), `GET /api/v1/assistant/strip` (the
  status strip: counts and ids from the snapshot, no model) (AS-10).

## The turn

- **Process.** `assistant.Runner` starts a headless model process through `runtime.Runner` on the control host,
  in an empty directory under the state directory, with the model `assistant.model`, every built-in tool disabled
  and one MCP server: `fanin mcp --tier assistant`. Its environment holds the turn token and the daemon URL and
  nothing else of fanind's environment. It takes no worker slot and holds an activity lease (AS-11).
- **Pictures.** When the turn has files, they are written into the directory and the process may read files of
  that directory only. No other path is readable; a test asserts the tool rules (AS-12).
- **Prompt.** A fixed template (`internal/assistant/prompt.md`, golden file), the resolved references as typed
  data, and the thread's earlier turns as fenced data, newest last, cut from the oldest side at
  `history_tokens` (20 000). Text from a worker, a PR, a verdict or a log is never in the prompt; the run reads it
  through the read tools. Thread text is in no prompt of a worker, a reviewer, an operator run or another thread
  (AS-13).
- **Streaming.** `headless.Stream` (new, beside `headless.Run`) reads the process's streamed output and
  yields text chunks, tool calls and the usage. Each chunk is appended to the turn row before it is sent.
  `GET /api/v1/assistant/threads/{id}/stream` (server-sent events, counted toward `api.max_streams`) sends
  `activity` (a tool call, in words built by code), `text` (with its offset), `proposal` and `end`; a
  reconnect with `Last-Event-ID` replays from that offset (AS-14).
- **Stop.** `POST .../turns/{id}/stop` ends the process through the runner; the turn is `stopped` with
  `owner` and keeps its text (AS-15).
- **Answer text** is stored as the model wrote it and rendered escaped, with the block rules of
  `markdownPage` (`internal/api/result_markdown.go`). The server replaces each reference token by a link
  with the object's title and state; a token that resolves to nothing is rendered as unknown. No other link and
  no image is rendered (AS-16).
- **Read log.** Every tool call is one entry (tool, arguments, bytes, `outside` when the answer held text of a
  worker, a PR, an issue, a verdict or a log). An `outside` entry sets the turn's flag and the `outside` column
  of every proposal the turn makes (AS-17).
- **Quota.** Before a start: when any worker run waits on the usage limit (`quota.KindClaude`), or the last
  turn failed with `quota` and its reset is not reached, the turn is `failed` with `quota` and the reset time,
  and no process starts. A notice found in the process's output (`quota.Find`) ends the turn the same way
  (AS-18).
- **Ask again with a stronger model.** `POST .../turns/{id}/again` with `model` from `assistant.again_models`
  starts a new turn with the same owner text. The model process cannot call it (AS-19).
- **Wrong.** `POST .../turns/{id}/wrong` (optional note, 300 characters) sets the flag and appends
  `assistant_marked_wrong`; the note is part of the thread for the next turn (AS-20).

## Capability tier

`internal/assistantmcp` is a sibling of `apimcp`, `queuemcp`, `ownermcp` and `operatormcp`. Its client interface
lists only the calls below; it imports nothing of `ownermcp` or `operatormcp`. `testdata/tools.golden.json`
pins the tools and schemas; unknown arguments are -32602 (AS-21).

The daemon is the boundary: `/api/v1/assistant/tools/*` accepts only a turn token whose turn is `running`; the
owner, confirm, queue and operator tokens are refused there, and the turn token is refused on every other route
(AS-22). `assistant.Classify(route)` is a pure table with the classes `read`, `propose` and `never`;
`TestASRoutesAreClassified` extends the list of OR-20 by this column, fails for a route without a class, and
asserts 403 for a valid turn token on each `never` and `propose`-only owner route next to a read that answers
200 (AS-23).

| Tool | Class | Does | Refused when |
|---|---|---|---|
| `fanin_status`, `fanin_tasks`, `fanin_task`, `fanin_runs`, `fanin_events`, `fanin_questions`, `fanin_why`, `fanin_queue`, `fanin_decisions`, `fanin_stats`, `fanin_digest`, `fanin_operator_runs`, `fanin_settings` | read | the read route, cut to `assistant.ReadCap` (8 000 tokens) with a marker, fenced, through `forge.Redact` | `reads_per_turn` reached. No worker transcript, no file of a host, no value of a `*_env` key, no token, no notifier target is served |
| `fanin_docs(query \| page)` | read | the embedded user docs and specs: a search with anchors, or one page section | as above |
| `fanin_file(name)` | read | lists the turn's own files (the picture itself is read from the directory) | a name that is not a file of this turn |
| `fanin_propose(kind, target, values, why)` | propose | stores one proposal after the real command's request check; changes nothing else | the kind is not in `assistant.Proposable`; the check refuses (the tool answers the command's own error); `cards_per_turn` reached |
| `fanin_propose_task(project, shape, title, text, after, priority, labels, files)` | propose | stores a task draft | intake's flag check refuses; `files` names a file that is not this turn's |
| `fanin_propose_setting(scope, key, value, why)` | propose | stores a setting proposal with the value it read | the key is not in `assistant.SettableKeys` |
| `fanin_propose_changeset(ops, groups, why)` | propose | stores a change set after `changeset.Check` and a dry run | a check fails; more than the op limits |
| `fanin_propose_analysis(project, question, model)` | propose | stores a "start analysis" proposal | `analyses_per_day` reached; an unknown project or model |
| `fanin_cannot(reason, note)` | read | records that the turn cannot help, with a reason of the closed list `no_view`, `no_command`, `needs_checkout`, `needs_host`, `not_allowed`, `unavailable` | an unknown reason |

- `assistant.Proposable`: answer a question (an option, or text where the question allows it), `resume`,
  `retry gate`, `release`, `mark done`, `widen scope`, `priority`, `move`, `lane`, `expedite`, `edit task`,
  `add ci hold`, `lift ci hold`, `pause project`, `resume project`, `supersede`, `go`, `cancel` (AS-24).
- `assistant.SettableKeys` is a closed list of owner settings that narrow or shape the queue and never widen what
  fanin does without the owner. Never in it: the autopilot policy and its limits, the operator mode and budgets,
  every `assistant.*` key, away (AS-25).
- `why` is cut to 300 characters, stored and shown as the assistant's words. It appears in no command, no event
  detail and no prompt of a worker or an operator run (AS-26).

### Never

No tool, no proposal kind and no route for the turn token exists for: approving or denying a confirmation; a
merge; a deploy, a drain or a reap; a config reload; a stats rebuild; deleting a lesson, an event or data; a secret
or an environment value; the keys excluded by AS-25; starting, stopping or steering an operator run; starting a
turn or a thread; typing into a worker's pane other than through an owner answer the owner takes; taking a
proposal.

- The paths `internal/assistant/**`, `internal/assistantmcp/**` and the assistant routes are added to the
  `quality.guard_paths` of the project that holds fanin's source, as OR-21 does for the operator's (AS-27).

## Proposals

The table of OR-34 gains `source` (`operator_run`, `assistant_turn`, `analysis`), `source_id`, `guard`
(typed JSON), `outside`, `not_recommended` and the states `open`, `taken`, `pending` (a confirmation waits),
`stale`, `refused`, `dismissed`, `expired`.

| Kind | Guard | Take runs |
|---|---|---|
| answer | question id and task revision (`owner.Ref`) | `Answer` |
| a task command | task revision | the command |
| a queue command | the project's queue revision | a queue batch of one op |
| a hold or project command | the hold's or the project's state as read | the command |
| `go` | task revision and the PR head | `RequestGo`: the proposal is `pending` with the confirmation id |
| `cancel` | task revision | `RequestCancel`: `pending` |
| task draft | none | nothing by itself: the UI opens the New task form prefilled; the form's `POST /api/v1/tasks` carries `proposal=<id>` and marks it `taken` with the task id |
| setting | the effective value read | the owner-settings command |
| change set | the queue revision of each project | `ApplyChangeSet` |
| start analysis | none | intake of an analysis task with `origin_thread` and the label `assistant` |

- `POST /api/v1/proposals/{id}/take` is an owner command: owner tier, the cross-site rule of ADR-0008, refused
  for the turn, operator and queue tokens. The command runs with the actor `owner`; its events carry
  `proposed_by` (`assistant` or `operator`), `proposal` and `via=card` (AS-28).
- The guard is checked inside the command's transaction. A mismatch sets `stale` with what changed (the event
  that moved the target) and runs nothing (AS-29).
- A command the service refuses sets `refused` with the command's message; nothing else changes (AS-30).
- Taking a `taken` or `pending` proposal again answers its stored result and runs nothing (AS-31).
- `go` and `cancel` never run from `take`: they become a pending confirmation, approved with the confirm
  credential as today. When the confirmation closes, the proposal follows it: `taken`, or `dismissed` for a
  denial or an expiry (AS-32).
- `POST .../proposals/{id}/look` re-reads a `stale` proposal by code: when the request check passes and the
  values still mean the same, it is `open` with the new guard; else it is `dismissed` with the reason. No model
  runs (AS-33).
- `POST .../proposals/{id}/dismiss` and the undo of a taken setting or queue proposal (the inverse the command
  answered, guarded as UI-R31) are owner commands (AS-34).
- A proposal with `outside` shows the line of the concept; one with `not_recommended` shows its mark. Both are
  set by the tool call and cannot be cleared (AS-35).

## Change set

`internal/changeset` (pure functions) and `owner.ApplyChangeSet`.

- **Ops**: `move` and `priority` (the queue batch's ops), `lane`, `after` (set the waits), `scope` (set
  `allowed_paths`), `model`, `add` (a task draft with a local name other ops may refer to). No `go`, no
  `cancel`, no delete: such an op is refused by `Check` (AS-36).
- **Groups**: every op is in one group; a group has a title and optionally the decision it hangs on.
- **Limits**: at most `model.MaxQueueBatchOps` (200) ops per project and 400 per set (AS-37).
- `Check(set, view)`: every task exists, is `queued` and of the named project; no cycle in the waits after the
  set; a scope passes the intake rules; an `add` passes intake's checks; references to local names resolve.
  It answers each refused op with its reason (AS-38).
- `DryRun` applies the selected ops in a transaction that is rolled back and answers: ops applied and refused,
  ready tasks before and after, whether the fix lane changed, the new queue revision it would leave. The numbers
  come from the scheduler's own readiness rule, not from the proposal (AS-39).
- **Selection.** `take` carries the selected op ids. An op whose dependency is not selected is refused with the
  dependency named; nothing applies (AS-40).
- `ApplyChangeSet` runs the selected ops of one project in one store transaction, guarded by that project's
  queue revision: all apply or none. Each op appends the event its single command appends. A set over several
  projects applies project by project and answers per project (AS-41).
- **Stale.** A changed revision sets `stale` with the tasks that left `queued` since. `POST .../rebase`
  drops the ops whose task is no longer queued and those that depend on them, runs `Check` and `DryRun` and
  re-opens the proposal with the new revisions and the dropped ops listed. It adds and alters no op (AS-42).
- **Undo.** The answer of an apply holds the inverse of the `move`, `priority`, `lane`, `after`, `scope` and
  `model` ops, guarded by the revision the apply left. `add` has no inverse; the answer says how many tasks
  stay (AS-43).

## Analysis

- Taking a "start analysis" proposal queues a task of shape `analysis` at high priority with `origin_thread`
  and the label `assistant`, by the normal intake. `analyses_per_day` is counted from those tasks' creation
  events (AS-44).
- The worker's contract gains two optional typed parts, reported through the worker MCP before the result
  (`fanin_result_decisions`: at most 5, each a question, a recommendation `yes` or `no`, one line why;
  `fanin_result_changeset`: one set whose groups may name a decision). Both run the checks a proposal gets. An
  invalid part ends the analysis as a contract violation, as `AnalysisViolationDetail` does today (AS-45).
- A finished analysis with the label opens one owner question of the kind `model.QuestionAnalysisResult`
  (owner-only under every policy) and stores the change set as a proposal with the source `analysis`. The
  result read (`GET /api/v1/tasks/{id}`) serves the decisions, their answers and the proposal (AS-46).
- `POST /api/v1/tasks/{id}/decisions/{n}` (owner command) stores the owner's yes or no as a decision row.
  The proposal's default selection follows the answers by code. Applying or dismissing the set, or answering
  every decision of a result without a set, closes the question (AS-47).
- No model process starts between the analysis's end and the apply. A turn asked about the result reads it
  (AS-48).

## Budgets and settings

```yaml
assistant:
  enabled: true
  model: sonnet
  again_models: [opus]
  idle_close: 24h
  retention: 720h
  limits: {tokens_per_turn: 150000, seconds_per_turn: 120, reads_per_turn: 12, cards_per_turn: 4,
           turns_per_day: 100, analyses_per_day: 4, turns_per_thread: 30}
```

| Key | Default | Ceiling (constant) | At the limit |
|---|---|---|---|
| `tokens_per_turn` | 150000 | 400000 | the process is stopped; the turn is `stopped` with `tokens` |
| `seconds_per_turn` | 120 | 300 | the same, `time` |
| `reads_per_turn` | 12 | 30 | the next read is refused; the turn goes on |
| `cards_per_turn` | 4 | 8 | the next proposal is refused |
| `turns_per_day` | 100 | 500 | a new turn is `failed` with `budget` and the time of the next free turn; no owner question opens |
| `analyses_per_day` | 4 | 12 | the proposal is refused |
| `turns_per_thread` | 30 | 60 | the thread closes |

- Every key is an integer of at least 1 and at most its ceiling; anything else is a config error naming key,
  value and fix, or `ErrInvalidSetting` for an owner setting. "Per day" is the 24 hours before now on the
  injected clock, counted from events (AS-49).
- `enabled` and `limits` are also owner settings in the order of the autopilot's; `model`, `again_models`,
  `idle_close` and `retention` are config only. An unreadable setting starts no turn and is an error
  (AS-50).

## Stats

[stats](stats.md) gains, with update equal to rebuild (AS-51): the attr `via` (`ui`, `card`, `cli`, `mcp`) on
every owner event, set by the route from the credential and a client header the CLI and the MCP servers send;
`owner_commands` with `by=via` and the measure `owner_commands_terminal` (`cli` plus `mcp`, lower is better);
`assistant_turns` (`by=state|reason`); `assistant_cannot` (`by=reason`, lower is better); `assistant_cards`
(`by=state`, and the share taken); `assistant_wrong_ratio`; `assistant_first_text` and `assistant_done` (p50,
p90); `assistant_tokens` (per turn p50, p90; each turn's usage is booked in the token ledger (`internal/ledger`) under a source of its own).

## UI

Views and states are in the [concept](../mockups/assistant/concept.md#the-views) and the mockup (AS-52):

- `#assistant` and `#assistant/<id>`; the nav entry; the phone tab or header button by the owner's choice; the
  docked panel from 1100 px; "Ask about this" on the task page, a Needs-you item, a digest row, an operator run
  and a Stats measure.
- The strip; the thread as `role="log"` with `aria-busy` while a turn runs; activity lines as a `role="status"`
  line; the composer with the context chip, the picture button, Send or Stop.
- Every proposal state of this spec as a symbol and a word; focus moves to a card's result after a tap.
- The change set card: counts, dry run, groups, selection with dependents, Apply with the count, stale with
  Re-check, Undo.
- The result page of an analysis: summary, report link, decisions, change set.
- The states empty, streaming, stopped, failed by each reason, long thread (the counter from 5 turns left),
  closed thread; the Settings card.
- No sideways scroll at 390, 360 and 320 px, light and dark; 44 px targets on touch; render fixtures hold each
  state.

## Requirements

Each becomes a scenario with a deterministic test (manual clock, real SQLite, a fake runner, no sleeps). A "never"
or "nothing starts" row asserts the refusal next to a positive signal.

| ID | Requirement |
|---|---|
| AS-1 | The tables and events exist; no event detail or attr holds thread text (a test greps the stored events of a full turn) |
| AS-2 | Only an owner-tier request starts a turn; the queue token, a run token, the operator token and a webhook are refused and no turn row appears; no scheduler pass creates one |
| AS-3 | A token-like string in the owner's text is stored redacted and flagged |
| AS-4 | An unknown context reference is dropped and reported; the turn starts with the rest |
| AS-5 | One turn at a time; a second waits; a message to a thread with a running turn is 409 |
| AS-6 | A thread closes by command, idle time and turn cap; its open proposals expire; it takes no turn |
| AS-7 | A restart marks a live turn `failed` (`restart`) and starts none |
| AS-8 | Delete removes turns, files and non-taken proposals; a taken proposal's events stay |
| AS-9 | The prune pass deletes a thread after retention and no earlier |
| AS-10 | The reads serve threads, turns, proposal states, origin analyses and the strip; an unknown id is 404 |
| AS-11 | The process starts with one MCP server, no built-in tool and an environment of two variables; no worker slot |
| AS-12 | With a file, only the turn directory is readable; without one, nothing is |
| AS-13 | The prompt is template, typed references and fenced history; a worker's text in the store never appears in it; thread text appears in no other prompt (goldens) |
| AS-14 | Chunks are stored before they are sent; a reconnect at an offset replays the rest exactly once; a stream over the cap is refused |
| AS-15 | Stop ends the process and keeps the text |
| AS-16 | Markup in the answer is escaped; a reference resolves to a link; an unknown one is marked; no other link or image renders |
| AS-17 | A read of outside text flags the turn and each of its proposals |
| AS-18 | With a worker in quota wait no process starts and the turn fails with `quota` and the reset; a notice in the output ends the turn the same way |
| AS-19 | "Again" starts a new turn with the chosen model; the turn token cannot call it |
| AS-20 | "Wrong" sets the flag, appends the event and is in the next prompt |
| AS-21 | The MCP lists exactly the golden tools; an unknown argument is -32602; the package imports neither `ownermcp` nor `operatormcp` |
| AS-22 | The turn token works only on the tool routes and only while its turn runs; the other tokens are 401 there |
| AS-23 | Every API route has a class; `never` and command routes are 403 for a valid turn token; an unclassified route fails the test |
| AS-24 | One table row per proposable kind: stored when the request check passes, refused with the command's error when not |
| AS-25 | A setting outside `SettableKeys` is refused; each excluded key has a row |
| AS-26 | `why` is cut and appears in no command, event detail or other prompt |
| AS-27 | The assistant paths are guard paths of the source project |
| AS-28 | Take runs the real command as `owner` with `proposed_by`, `proposal` and `via=card`; the turn, operator and queue tokens are refused |
| AS-29 | One row per guard kind: a changed target makes the proposal `stale` and nothing runs |
| AS-30 | A refused command sets `refused` with its message |
| AS-31 | A second take answers the first result and appends no event |
| AS-32 | A taken go or cancel is a pending confirmation; approve, deny and expiry move the proposal |
| AS-33 | Look re-opens a still valid stale proposal with a new guard and dismisses another |
| AS-34 | Dismiss and undo are owner commands; an undo after the queue moved is refused as today |
| AS-35 | `outside` and `not_recommended` are set by the call and shown |
| AS-36 | A set with a go, a cancel or a delete op is refused by `Check` |
| AS-37 | A set above the op limits is refused |
| AS-38 | `Check`: one row per rule (not queued, other project, cycle, scope rule, bad add, unresolved name) |
| AS-39 | `DryRun` changes nothing (the revision is unchanged) and its ready counts equal the scheduler's after a real apply |
| AS-40 | A selection without a dependency applies nothing and names it |
| AS-41 | Apply is all or none per project: a failing op at the end leaves the queue unchanged; each op has its event |
| AS-42 | Rebase drops exactly the ops of tasks that left the queue and their dependents and adds none |
| AS-43 | The inverse restores order, priorities, lanes, waits, scopes and models; added tasks stay and are counted |
| AS-44 | Taking the proposal queues one analysis task with origin and label; the day's count refuses the fifth |
| AS-45 | Valid decisions and a set are stored with the result; an invalid part is a contract violation |
| AS-46 | A finished analysis opens one owner-only question and one proposal |
| AS-47 | A decision answer is a decision row and moves the default selection; apply or dismiss closes the question |
| AS-48 | No process starts between the result and the apply (the fake runner sees none) |
| AS-49 | A limit below 1 or above its ceiling is refused in config and as a setting; a turn 24 h and 1 s old does not count |
| AS-50 | The effective values follow the settings order; an unreadable setting starts no turn |
| AS-51 | The stats measures; `via` on owner events; update equals rebuild |
| AS-52 | The views and states of the UI section, the three widths, light and dark |

## Slice plan

**Merged first.** The autopilot chain's tasks 1, 3, 10, 12 and 14 (stop cause, config pattern, `owner_settings`,
the digest read, the Settings view) and the operator run's slices **2** (proposals table, event pattern), **5**
(`Allowed` and the closed-tier ADR), **6** (run token, the route classification test, the MCP package
pattern), **7** (the headless runner with caps and restart safety) and **9** (proposals and `take`). The
operator's slices 4, 8 and 10 to 15 are not needed.

Each slice is one PR that starts with its spec change, moves its AS rows into `docs/dev/scenarios/AS.md` with
their tests, is test-first, and keeps `make ci` green. "Lane" names the path group the slice lives in, for a
project config with the lanes `ui` (`internal/api/web/**`, `scripts/render/**`) and `backend` (the rest); slices of
different lanes can run side by side once their predecessors are merged. Sonnet takes a slice whose shape this
spec and an existing pattern fix; opus takes a security boundary, process control or a change that touches
scheduling or one transaction over many commands.

| # | Slice | Files | Acceptance tests | Lane | Needs | Model, and why |
|---|---|---|---|---|---|---|
| 1 | `feat(model)`: threads, turns, files, the events, the proposal columns and states, `QuestionAnalysisResult`, `via` | `internal/model/assistant.go`, `internal/model/attrs.go`, `internal/store/migrations/`, `internal/store/assistant.go` | AS-1, 6 (store part), 8, 10 (store part) | backend | OR 2 | sonnet: constants, one migration and store methods in the pattern of `confirmations` |
| 2 | `feat(config)`: the `assistant` block, schema, ceilings, examples, reload class; the guard paths in the example config | `internal/config/assistant.go`, the embedded schema, `docs/user/configuration.md` | AS-27, 49 (config part) | backend | AU 3 | sonnet: schema and validation in the pattern of the `operator` block |
| 3 | `feat(owner)`: `assistant.Classify`, `Proposable`, `SettableKeys`, the propose commands with their request checks, guards, `take` extensions, look, dismiss, undo; ADR "the assistant proposes, the owner taps" | `internal/assistant/classify.go`, `internal/owner/proposal.go`, `docs/dev/adr/` | AS-24 to 26, 28 to 35 | backend | 1, OR 5, OR 9 | opus: the security boundary; an exhaustive table per kind and per guard, and the tie into ADR-0023 |
| 4 | `feat(api,mcp)`: the turn token, `/api/v1/assistant/tools/*`, `internal/assistantmcp`, `fanin mcp --tier assistant`, the classification column | `internal/api/assistant_tools.go`, `internal/assistantmcp/`, `cmd/fanin/cmd_mcp.go`, `docs/dev/openapi.yaml` | AS-21 to 23 | backend | 3, OR 6 | opus: an auth tier; the deny test must cover every route and fail closed |
| 5 | `feat(runtime)`: `headless.Stream`: streamed text, tool calls, usage, the quota notice, stop | `internal/runtime/headless/stream.go` and its test with recorded outputs | AS-14 (runtime part), 15 (runtime part), 18 (notice part) | backend | none | opus: process control on a streamed protocol with timeouts and partial output; read the CLI's current streaming documentation first, the flags are not in this repository |
| 6 | `feat(assistant)`: the turn runner: queue, prompt and history cut, caps, quota gate, restart, read log, the outside flag | `internal/assistant/runner.go`, `internal/assistant/prompt.md`, `cmd/fanind` wiring | AS-5, 7, 11, 13, 17, 18, 49 (counting part) | backend | 4, 5, OR 7 | opus: caps and restart safety under the injected clock; failure paths dominate |
| 7 | `feat(api)`: thread and turn routes, redaction, references, the stream route with replay, stop, again, wrong, the strip, close and delete, the prune pass | `internal/api/assistant_routes.go`, `internal/api/assistant_stream.go`, `internal/assistant/refs.go`, `internal/store` prune | AS-2 to 4, 6, 8 to 10, 14 to 16, 19, 20 | backend | 6 | sonnet: routes in the pattern of the task and live routes; the rules are this spec's |
| 8 | `feat(owner)`: assistant settings, the Settings card's API, `fanin assistant [show\|set\|reset]` | `internal/owner/settings_assistant.go`, `internal/api/settings_route.go`, `internal/cli` | AS-50 | backend | 2, AU 10 | sonnet: the pattern of autopilot task 10 |
| 9 | `feat(ui)`: the Assistant view and the panel: strip, thread list, thread, streaming, stop, the failure states, long and closed thread, the entries "Ask about this", keys and announcements | `internal/api/web/assistant.js`, `assistant.css`, `app.js`, `shell.js`, `scripts/render/assistant.test.js`, render fixtures | AS-52 (view part) | ui | 7 | opus: a new view with a live stream, reconnect and focus rules on phone and desktop |
| 10 | `feat(ui)`: proposal cards for single commands, settings and task drafts (the New task form prefilled), every state, the confirmation flow | `internal/api/web/proposal.js`, `newtask.js`, `confirmcard.js`, `scripts/render/proposal.test.js` | AS-52 (card part) | ui | 3, 9 | sonnet: components that exist (confirm card, New task) and states this spec lists |
| 11 | `feat(owner)`: the change set: ops, `Check`, `DryRun`, `ApplyChangeSet`, inverse, rebase; routes | `internal/changeset/`, `internal/owner/changeset.go`, `internal/api/changeset_route.go` | AS-36 to 43 | backend | 3 | opus: many commands in one transaction, a dry run that must equal the scheduler's rule, an inverse |
| 12 | `feat(ui)`: the change set card: counts, dry run, groups, selection with dependents, stale and re-check, undo | `internal/api/web/changeset.js`, `scripts/render/changeset.test.js` | AS-52 (change set part) | ui | 10, 11 | opus: selection state with dependencies, three result states and a list of hundreds of rows on a phone |
| 13 | `feat(sched,mcp)`: analysis from a proposal: origin and label, the two result tools of the worker MCP, the result question, the decision route | `internal/sched/shape_analysis.go`, `pkg/faninmcp`, `internal/report`, `internal/owner/analysis.go`, the worker prompt part | AS-44 to 48 | backend | 11 | opus: touches how an analysis ends and the worker contract; a wrong end strands a task |
| 14 | `feat(ui)`: the analysis result page: summary, report, decisions, the set | `internal/api/web/taskpage.js`, `analysisresult.js`, render fixtures | AS-52 (result part) | ui | 12, 13 | sonnet: one read, components of 10 and 12 |
| 15 | `feat(api,ui)`: pictures: the upload route, the turn directory rule, a task draft that carries a file into intake | `internal/api/assistant_files.go`, `internal/intake`, `internal/api/web/assistant.js` | AS-12, the files part of 8 | backend | 7, 9 | sonnet: the attachment checks exist (`model.ParseAttachmentName`); one route and one intake field |
| 16 | `feat(docs)`: embed the user docs and specs; `fanin_docs` | `docs/dev/embed.go`, `docs/user/embed.go`, `internal/assistant/docs.go` | the `fanin_docs` row of AS-21, a golden search | backend | 4 | sonnet: an embed and a plain text search over headings |
| 17 | `feat(stats)`: `via` on owner events and the measures | `internal/api/auth.go`, `internal/api/client`, `internal/store` stats, `internal/api/web/stats.js` | AS-51 | backend | 1, 7 | sonnet: counts over typed events, as autopilot task 17 |
| 18 | `feat(owner)`: project limits as owner settings (`max_parallel`, `max_active_prs`), only if the owner chooses it (open choice 2) | `internal/owner/settings_limits.go`, `internal/api/web/settings.js` | a setting wins over the file and shows its source; lowering stops no worker | backend | AU 10, AU 14 | sonnet: the pattern of the autopilot's limits |

Order and what each stage gives:

- 1 to 4 change nothing the owner sees. 5 has no predecessor and can start at once.
- After 7, 9 and 10 the assistant answers and proposes single commands: cases 1, 2, 3, 5, 6 and 8.
- 11 to 14 add the change set and the analysis result: case 4.
- 15 adds pictures: case 7 with a screenshot. Without it a bug report is text.
- 8, 16 and 17 can run beside 9 to 14. 17 is what shows whether the terminal agent is replaced; do it early.
