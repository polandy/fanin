# Assistant: the owner's conversation with fanin moves into the web UI

Status: approved by the owner on 2026-12-22 (concept, mockup and the [decisions](#owner-decisions-of-2026-12-22)
below); nothing built.
Spec: [assistant](../../spec/assistant.md) (engines, tier, analysis lane, budgets, AS-1 to AS-84, slices).
Mockup: [`index.html`](index.html) (one self-contained file, no external requests; desktop and phone, light and dark);
real renders in [`shots/`](shots/).
**Placed by the [target of the web UI](../../spec/ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built)
(approved 2026-12-22, after this text): the assistant is "Ask", the fourth tab on phone and tablet and the fourth nav
entry on the desktop, with the routes `#ask`, `#ask/<thread id>` and `#ask/about/<id>`.** The bar is Inbox, Work,
Report, Ask. Read here "Needs you" as the Inbox, "Digest" as the block "What happened without you" of Report, "Queue"
as Work, Next, and the operator run's list as entries of `#report/log`. How proposals show in the Inbox is one
[rule in the UI spec](../../spec/ui.md#proposals-of-the-assistant-in-the-inbox); how they are taken is unchanged.
The mockup and its shots were drawn before the target and keep the old frame.

Builds on the [autopilot](../autopilot/concept.md) ([spec](../../spec/autopilot.md)), the
[operator run](../operator-run/concept.md) ([spec](../../spec/operator-run.md)),
[ADR-0018](../../adr/0018-automatic-owner-answers-and-workers-never-ask.md),
[ADR-0023](../../adr/0023-two-step-confirmation-with-a-separate-credential.md),
[ADR-0024](../../adr/0024-web-ui-confirm-session-cookie.md), the [owner channel](../../spec/owner.md), the
[MCP tiers](../../spec/owner-mcp.md), [notify](../../spec/notify.md), [stats](../../spec/stats.md) and the
[UI spec](../../spec/ui.md).

## Why

The owner steers the factory by talking to a terminal agent that sits beside fanind: "what is running?", "why is
this stuck?", "queue this", "is this a good idea?", "can the tasks run more in parallel?". That agent holds the owner
token, lives in a terminal and keeps what was said in a context window. The owner wants to work through the web UI
only, on the phone too.

The frame the owner agreed to, not reopened here:

1. A chat in the web UI. It reads status, tasks, events, stats and specs and answers with links to the views.
2. It never acts by itself. Every action is a proposal card; the owner's tap runs the normal owner command. go and
   cancel keep their second confirmation.
3. A larger analysis starts a run of its own and comes back as a result for approval.
4. It runs only when the owner writes. No permanent agent, no polling.
5. What matters lives in fanin (tasks, decisions, specs, settings), not in the chat history.
6. It is built after the autopilot and the operator run and reuses the operator run's capability check.

## The idea in one paragraph

**The owner writes, a short model run reads and answers, cards carry every change, the owner taps.** One message
starts one bounded model run, a **turn**, on an **engine**: by default the worker CLI on the subscription, with a
local or a hosted model as a fallback behind the same interface. Whatever the engine, the turn sees fanin through
one closed tool set in code: read tools and propose tools, no tool that changes anything. Its answer is text with
links that code builds, **proposal cards** that code renders from typed fields, and a label that names the engine
that wrote it. A tap on a card runs the normal owner command as the owner, guarded against a target that changed. A
question too large for a turn becomes a card "Start analysis"; the analysis is an analysis task in a lane of its
own, and its result waits in Needs you. The thread is a scratchpad with an end: nothing in it is a source of truth,
and nothing in it waits for the owner.

## What exists and what this adds

Checked against the code on main (commit e68d8fbc). "Specified" means a spec exists and no code.

| Exists | Where | This concept adds |
|---|---|---|
| Three MCP tiers: read, queue, owner. Each a separate package whose client interface lists only its calls | `internal/apimcp`, `internal/queuemcp`, `internal/ownermcp`, `cmd/fanin/cmd_mcp.go` | a tier `assistant`: the reads plus propose calls |
| The terminal agent's path today: the owner tier, where `fanin_go` and `fanin_cancel` only request and the owner approves | `internal/ownermcp/confirm.go`, `internal/owner/confirm.go` | the same rule for cards: a taken go or cancel is a pending confirmation |
| One-shot headless model runs outside the worker slots (arbiter, triage, pickers). The answer arrives whole as JSON, with a usage count | `internal/runtime/headless/headless.go` (`claude -p`, `--output-format json`), `internal/arbiter`, `internal/triage` | a streaming variant of that runtime; today there is **no** streaming of a headless answer |
| The usage-limit notice of the subscription and when it lifts | `internal/runtime/quota/quota.go` | the turn's quota state and the rule "workers first" |
| The analysis task shape: a worker with a checkout, a stored result file, a sandboxed result page | `model.ShapeAnalysis`, `internal/sched/shape_analysis.go`, `internal/api/result_route.go` (`resultCSP`) | decisions and a change set as typed parts of the result; one owner question for it |
| A queue batch: priority and move ops of one project in one transaction, a revision guard, an inverse batch | `internal/owner/queue_batch.go`, `model.MaxQueueBatchOps` (200), `POST /api/v1/projects/{p}/queue/batch` | the change set: the batch plus waits, scope, model and new tasks, with a dry run |
| Guards that refuse a stale command: an answer bound to a question and a task revision, a go bound to a head, the queue revision | `owner.Ref` and `ErrStaleAnswer`, `ErrHeadMoved`, `ErrQueueChanged` | every card stores its guard and goes `stale` on it |
| Server-sent events with a stream cap and a write timeout; a live view of a worker's text | `internal/api/events.go`, `internal/api/streams.go`, `internal/api/web/livestream.js` | the turn stream, with replay from an offset |
| Sign-in: bearer, an OIDC session, a trusted proxy; a cross-site command is refused | `internal/api/auth.go`, ADR-0008 | nothing: the assistant routes are owner routes |
| Redaction of forge text and secret types that never print | `internal/forge/redact.go`, `internal/forge/secret.go`, `model.Token` | applied to every read tool and to the owner's own message |
| Files a PR run reports (a page or an image), served per task | `model.Attachment`, `GET /api/v1/tasks/{id}/files/{name}` | an owner upload: today **no** route takes a file from the owner, and `POST /api/v1/tasks` takes none |
| New task and Edit forms, the queue commands, the confirm card | `internal/api/web/newtask.js`, `taskedit.js`, `queuecmd.js`, `confirmcard.js` | a card opens these forms prefilled instead of a second form system |
| A minimal, escaping Markdown renderer | `internal/api/result_markdown.go` (`markdownPage`) | the same rule for answer text: every text is escaped |
| Only the API contract is embedded from the docs | `docs/dev/embed.go` | the user docs and the specs embedded, as a read tool |
| Autopilot: classes, limits, owner settings, Settings view, digest | **specified, not built** (`docs/dev/spec/autopilot.md`; no `owner_settings` table, no `internal/daily`) | the assistant needs its settings table, Settings view and digest read |
| Operator run: the closed tier, the run token, the proposals table and its take route, the route classification test | **specified, not built** (no `internal/operator`, no `internal/operatormcp`) | the assistant reuses these four, see below |
| The fix lane: slots of their own in the table `lane_slots`, released by state, with a stale-occupant check | `model.LaneFix`, `internal/store/lane_slot.go`, `internal/sched/lane_invariant.go` | a second lane `analysis` with one slot for the whole daemon |
| Secrets as names in the config, values in the environment or a file, printed redacted; dated list prices per model | `internal/config/secrets.go` (`SecretEnvNames`), `forge.Secret`, the `prices` key | the key and the cost limit of a hosted engine |
| `max_parallel` and `max_active_prs` as live config keys of a project | `docs/dev/spec/config.md` (reload class live, CR-6, CR-7) | the same two as owner settings that win over the file |

## The jobs

**It does:**

1. **Tells the state** in the owner's words: what runs, what waits for the owner, what is next, why a task waits
   (the `fanin why` codes of `internal/api/why.go`), what changed since yesterday. Every object it names is a link.
2. **Presents what waits** with its evidence: the question, the picture or the result page, the options, and its
   recommendation first.
3. **Gives an opinion** on an idea, with the reasons against it, and turns a kept idea into a task draft.
4. **Drafts**: a task, a bug report, a concept task, an answer text, a rule for a spec.
5. **Prepares changes** as cards: one command, a setting, or a change set of many queue changes.
6. **Starts an analysis** (as a card) when a question needs a repository, logs or more than a turn's budget.
7. **Says what it cannot do**, by a closed list of reasons, so each one becomes a missing view or command to build.

**It does not:**

- act, ever: no tool of a turn changes a task, a queue, a question, a setting or a file;
- approve, confirm or hold a credential: the owner token, the confirm token and the forge tokens never reach it;
- watch, poll, remind or notify: no message from the owner means no model run;
- remember across threads: no profile of the owner, no notes of its own;
- replace Needs you, the digest or the operator run (next section);
- do a worker's job: it has no shell and no checkout; code is read by an analysis task;
- start an operator run or change what fanin does without the owner (policy, operator mode, budgets).

## Where it lives

- **Its own view**, `#ask` (the thread list) and `#ask/<thread>`: the fourth nav entry on the desktop and the fourth tab
  on phone and tablet, "Ask" (owner decision 1, replaced by D42 of the [design concept](../../design-concept.md)).
- **A panel** on desktop from 1100 px: a button "Ask" in the page header, or the key `a` outside a field, docks the
  current thread at the right (24 rem) beside the page the owner is on. Below 1100 px the same button opens the view.
- **Entries from an object**: "Ask about this" on a task page, a Needs-you item, a digest row, an operator run and a
  Stats measure. It opens a new thread with a **context chip** (`task shop-431`). The chip is a typed reference the
  server checks, not text; the owner can remove it before sending.
- **The empty state answers before the model does.** A new thread starts with the status strip, built by code from
  the snapshot at no token cost: counts of running tasks, items that need the owner and the next ready task, each a
  link. Most "what is going on?" visits end there.

### Where do I look?

One answer: **Needs you is the only place where something waits for you. The assistant holds nothing that waits.**

| Surface | Who starts it | What it is for | Does anything wait there? |
|---|---|---|---|
| Needs you (the inbox) | fanind | every question, go and approval that is the owner's | yes, only here |
| Digest | fanind, once a day | what happened without the owner | no; it links to Needs you |
| Operator run | fanind, on a measured trigger | fanin was stuck and its rules ran out; good value 0 | a handed-over run opens one item in Needs you |
| Assistant | the owner, by writing | asking, thinking, preparing | no |

Rules that keep it one inbox:

- A card nobody tapped is a draft, not a pending item. It has no badge, no push and no count anywhere; the Inbox shows
  one uncounted item per thread with open cards, which opens the thread ([rule](../../spec/ui.md#proposals-of-the-assistant-in-the-inbox)). It expires
  with its thread.
- An analysis result is an owner question on its task. It appears in Needs you with the reason chip
  "assistant: result", pushes like any owner item and is in the digest. The thread shows a line that links to it.
- The assistant view has no unread mark. The nav entry never carries a number.
- When the owner asks "what waits for me?", the answer is the Needs-you list itself, embedded, not a retelling.

### How it relates to the operator run

The operator run deliberately has no chat. That stays.

| | Operator run | Assistant turn |
|---|---|---|
| Starts | fanind, on one of five measured triggers | the owner's message, nothing else |
| May change things | yes, inside its tier (mode `act`) | never |
| Proposals | owner commands of a short closed list | every owner command a tap can run, a task draft, a change set, a setting of a closed list, an analysis |
| Text input | none: the trigger is typed data | the owner's free text and the thread |
| Must leave | a report and a fix task | nothing |
| Outcome decided by | fanind's re-check | the owner; an answer can be marked wrong |
| Good value of its count | 0 | any; the count that should fall is "cannot" answers and terminal commands |
| Actor | `operator` | none of its own for commands: a taken card is an `owner` event with `proposed_by=assistant` |

**Reused from the operator run** (so these slices must be merged first, see the spec):

- the proposals table and `take` (OR-34): the assistant's cards are rows of the same table with a `source`;
- the pattern of the tier: a sibling MCP package whose interface lists the calls, a pure `Allowed` table checked
  by the daemon per call, a token minted per run that works on one route prefix only (OR-9, OR-13, OR-14);
- the route classification test (OR-20): each API route gains a class for the assistant, and an unclassified
  route fails the test;
- the read tools with the size cap, the fence and the forge redaction (OR-10, OR-14);
- budget counts from events, so a restart keeps them (OR-11).

**Kept separate, on purpose:**

- The operator's tier keeps having no text input from a person and no thread. A chat on it would give an acting
  tier a free-text channel, and the chat an acting mode.
- The assistant cannot start, stop or steer an operator run, cannot answer for it and cannot propose a change of
  its mode or budgets. "Ask about this run" only reads the run.
- The operator's report and `because` never enter a prompt (OR-19). The assistant reads them through the read
  tool as fenced data, like any other text.
- Operator runs stay out of the nav; the assistant is in it.

## Conversation model

- **Thread.** A list of turns with a title (the first message, cut), its context references and a state:
  `open`, `closed`. **Turn.** One owner message, at most one model run, one answer: text, links, cards, the
  list of what it read.
- **A fresh process per turn.** The prompt is a fixed template, the context references as typed data and the thread
  so far as fenced data. No session is resumed: the store, not a context window on the host, holds the thread, so a
  restart or a deploy loses nothing.
- **Context from the page.** The client sends the view and the ids the owner is looking at (`view`, `project`,
  `task`, `question`, `run`, `measure`). The server checks that each exists and drops what does not. "And what
  about the other project?" (case 6) works because the earlier turns and their references are in the prompt.
- **What is remembered, and where.**

  | Kind of thing | Lives in | How it gets there |
  |---|---|---|
  | work to do | a task | a draft card, through the New task form |
  | a choice | an owner answer or a decision row | a card that answers the question |
  | a limit | an owner setting | a setting card |
  | a rule for workers or the product | a spec or the project's instructions | a spec task (a PR, gated and reviewed) |
  | a larger finding | an analysis task's result file | "Start analysis" |
  | anything else said | the thread, until it is pruned | nothing; it is a scratchpad |

  The assistant keeps no memory of its own. When the owner states a rule in passing, the turn answers with the two
  cards that would keep it and says once that it is otherwise not kept.
- **When a thread ends.** The owner closes it; or 24 hours pass without a turn; or it reaches 30 turns. A closed
  thread is read-only; its open cards become `expired`; the cards of an
  analysis result stay with the analysis task. "Continue in a new thread" carries
  the context chips and a link to the old thread, not its text. A long thread is a cost and a drift risk, so the
  cap is a feature: turn 25 shows "5 turns left in this thread".
- **Threads do not read each other.** A new thread knows fanin's state, not what was said yesterday.

## Answers

- **Text** is the model's, streamed, rendered with the escaping rule of `markdownPage`: paragraphs, lists, code,
  bold. No HTML, no image, no link the model wrote.
- **Links** are built by code. The model names an object by a reference (`task:shop-431`, `view:queue?project=shop`,
  `measure:cycle_time_p50`, `doc:spec/sched-admission#fix-lane`); the server resolves it against the store or the
  embedded docs and renders the link with the object's real title and state. A reference that resolves to nothing
  is drawn struck through with "unknown", so an invented id is visible. A doc reference shows the page and the
  heading without a link: fanin has no view of a doc page.
- **Sources.** Under each answer: "Read: status 14:02 · 3 tasks · events of shop since 09:00 · spec sched-admission".
  It is the turn's tool log, written by code. A turn that read text written outside fanin (a PR body, an issue, a
  log, a worker's report) says so: "includes text from outside fanin".
- **Wrong.** Every answer has "This is wrong". It stores the mark, asks for one optional line, and offers "Look
  again". The mark is a measure, not training.
- **Disagreement** (case 8). When the owner asks for something the assistant thinks is a mistake, it says so once
  with the evidence and still gives the card, marked "not recommended", when the command is valid: the factory is
  the owner's. When the assistant was wrong, the owner's mark and the corrected answer stay in the thread side by
  side; the wrong answer is not rewritten.

## Proposal cards

A card is a row, never text. Only a propose tool can create one, and code renders it from typed fields: the command
in words, the target as a link with its current state, the values before and after, then the assistant's reason,
labelled "why the assistant suggests it". The reason cannot change the line that says what the tap does.

| Kind | The tap runs | Guard stored with the card |
|---|---|---|
| answer a question (an option, or text where the question allows it) | `Answer` | question id, task revision |
| resume, retry gate, release, mark done, widen scope, priority, move, expedite, edit a queued task, hold, lift, pause or resume a project, supersede | the owner command of that name | task revision, or the queue revision, or the hold |
| go, cancel | `RequestGo`, `RequestCancel`: a pending confirmation, then Approve with the confirm credential | task revision; the head for go |
| new task (task, analysis, plan) | opens the New task form prefilled; the form's submit queues it | none: the form is the check |
| limit of a project (`max_parallel`, `max_active_prs`) | `SetProjectLimit`; the setting wins over the config file and has Undo | the value the card read |
| change set | `ApplyChangeSet` (below) | the queue revision of each project |
| start analysis | queues an analysis task with the origin thread | the day's analysis budget |

**States of a card**, each a symbol and a word:

- `open`: the buttons. Take (named by its effect: "Resume shop-431") and Dismiss.
- `taken`: "Done by you at 14:07", the event link, and Undo where the command has one.
- `waits for approval`: after a taken go or cancel: the pending confirmation with Approve and Deny (the confirm
  card that exists). The assistant cannot approve.
- `stale`: the guard no longer holds. The card names what changed ("shop-431 was resumed by fanin at 14:05") and
  runs nothing. "Look again" re-reads by code and either re-opens the card with the new guard (the command is still
  valid and means the same) or closes it as "no longer needed".
- `partly applied` (change set only): applied in some projects, refused in others, one line per project. The applied
  ones keep their Undo; for the rest there are Re-check and Dismiss.
- `refused` (single commands): the command's own check refused; its message, unchanged.
- `dismissed`, `expired` (the thread closed).

A second tap on a taken card answers the first result: taking is idempotent.

### The change set: one card for many changes

Case 4 ends in about 80 queue changes. One card carries them.

- **What it holds.** Ops of a closed list: move, priority, lane (the three queue commands of the UI), change the waits
  (`after`), change the scope (`allowed_paths`), change the model, add a task. Grouped by project and by purpose; a
  group can hang on a decision of the analysis ("only if you said yes to 2").
- **No go and no cancel inside.** A cancel is its own card under the set (a follow-up card of the
  analysis), each with the second confirmation. A set
  that needed the confirm credential once for 80 changes would turn ADR-0023 into a formality.
- **Preview.** The head says what it is in numbers: "82 changes in shop: 31 moves, 22 waits, 18 scopes, 6 new
  tasks, 5 priorities". Then the **dry run, computed by code** in a transaction that is rolled back: "82 apply, 0
  refused · ready tasks 2 → 5 · no cycle in the waits · the fix lane is untouched". Then the groups, folded; each
  shows its first rows as before → after and "Show all 31".
- **Partial approval.** A checkbox per group and per op. An op that needs another (a wait on a task the set adds)
  follows it: unticking the one unticks its dependents and says so. The button always names the count: "Apply 61
  of 82". The dry run is run again for the ticked part before it applies.
- **Apply** is one transaction per project: all ticked ops of a project apply or none does. A set over two projects
  says "applied in shop, refused in docs-site: ..." when they differ; it never reports a mixed project. The card is then
  "partly applied" until the owner re-checks and applies the rest, or dismisses it; what was applied stays applied
  and keeps its Undo.
- **Stale.** The card stores each project's queue revision. When a queue moved, the card goes stale and names the
  difference: "The queue of shop moved since 14:02: 2 tasks started, 1 merged. 79 of 82 changes still apply."
  **Re-check** is code, not the model: it drops the ops whose task left the queue and those the check still refuses,
  each with its reason, runs the dry run again and re-opens the card with the new revision and the dropped ops listed.
  It never invents an op. "Ask again" starts a turn instead.
- **Undo.** Moves, priorities, lanes, waits, scopes and models have an inverse; it is guarded by the revision the
  apply left, as the queue's Undo is today (UI-R31). The card shows "Undo (the queue is unchanged since)" until the
  queue moves, then "Undo is gone: a task started at 14:20". Added tasks have no one-tap undo: undoing them is a
  cancel each, and the card says so before Apply.
- **Limits.** At most 200 ops per project and 400 per set, the constants of the queue batch. A larger plan is a
  plan task, not a card.

## Capability tier in code

Three classes, one table (`assistant.Classify`), and no fourth:

| Class | What it is | Examples |
|---|---|---|
| **read** | a tool that answers capped, fenced, redacted data | status, tasks, a task with runs and questions, events, why, the queue, decisions, the digest, operator runs, stats, effective settings, docs |
| **propose** | a tool that stores a card and changes nothing else | the kinds of the table above |
| **never** | no tool, no card kind, no route for the turn token | approve or deny a confirmation; anything with the confirm credential; a merge; a deploy, drain or reap; a config reload; a stats rebuild; deleting a lesson, an event or data; a secret or an environment value; the autopilot policy, the operator mode, any budget or limit of the operator or of the assistant itself, its engine, the permission for external engines and their cost limit; an engine probe; away; typing into a worker's pane outside an owner answer; starting a turn, a thread or an operator run |

How it is closed, in the operator run's three ways:

1. **It does not compile.** `internal/assistantmcp` has a client interface that lists the read and propose calls.
   It imports nothing of `ownermcp` or `operatormcp`.
2. **The daemon checks each call.** `/api/v1/assistant/tools/*` takes only the turn token, minted for one turn
   and dead when it ends. The owner, confirm, queue and operator tokens are refused there; the turn token is
   refused everywhere else. Every propose call runs the real command's request check, so a card that could not be
   taken is refused at once, not shown.
3. **A test walks every route.** The classification list of OR-20 gains the assistant's class per route; a new
  route without one fails.

Two further rules:

- **The tap is the owner's.** `POST /api/v1/proposals/{id}/take` takes the owner's credential like any command
  and refuses the turn token. The model process cannot reach it: it has no owner credential and no network tool.
- **One Toolbox for every engine.** The read and propose tools are one dispatcher in the daemon. The CLI engine
  reaches it through its MCP server and the tool routes; a local or hosted model reaches it through a tool loop
  inside the daemon. Both paths run the same table, caps, redaction and request checks, and a test compares them
  case by case. A weaker model gets the same tools and the same cards, not a looser set.
- **The CLI process.** Started through `runtime.Runner` on the control host, outside the worker slots, in an empty
  directory, with the built-in tools off and one MCP server. A call outside that is denied, not asked for, and none of
  the owner's own CLI settings, hooks or memory files is loaded. Its environment is that of every child process of
  fanind (`PATH`, `HOME` and the like, no secret) plus the turn token and the daemon URL. The one exception: when the
  owner attached a picture, the directory holds that file and the process may read files of that directory, nothing
  else.

"Never" is the absence of a tool and a route, not a sentence in the prompt. The prompt carries no permission.

## Analysis runs

Some questions do not fit a turn: they need a checkout, CI logs or half an hour. "Can the tasks run more in
parallel?" and "why is CI slow?" are of that kind.

- **Start.** The turn answers what it can see and adds the card "Start analysis": the question as it will be
  queued, the project, the time cap and that it runs in the analysis lane. The tap queues a normal **analysis
  task** (`model.ShapeAnalysis`) with the label `assistant` and the thread as its origin.
- **Its own lane** (owner decision 5). The analysis takes no project slot. It runs in the **analysis lane**: one
  slot for the whole daemon, on top of every project's slots.

  | Question | Answer |
  |---|---|
  | What does it count against? | nothing of a project: not `max_parallel`, not `max_active_prs` (it opens no PR), not the fix lane |
  | Does it touch lane or overlap rules? | no: it is no holder of a serial project, of a path lane or of the disjoint check, and nothing waits on it |
  | How many at once? | one, across all projects; the next waits, oldest first, and says "waits on shop-512: the analysis lane is busy" |
  | What may it do? | read only: read and search the checkout, `git log`, `git diff`, `git show`, and report its result. The CLI denies every other call by its permission mode, not by the prompt; the one directory it can write to is that of its result file. A push is also refused by the hook and the route; a PR is a contract violation. It needs a Claude worker kind; the card is refused for an `opencode` project |
  | All slots of the worker host are taken? | it starts all the same: fanind's count of a host is only the sum of its projects' slots, and the lane is one on top. It waits only while the host cannot be reached, and names the host (every fanin project runs on the control host today, so this wait is built when remote hosts are scheduled) |
  | The project is paused, held, or fanind drains? | it does not start, and says the same reason an ordinary task would |
  | The model quota is used up? | no start during the backoff; a live analysis is held like any worker run; the worker's own quota fallback applies. The assistant's fallback engines never run an analysis |
  | How long? | at most 45 minutes of wall time (`analysis_minutes`), then it ends failed; fanin does not start it again |
  | Where do I see it? | Queue: one line above the projects, "Analysis lane · 1 slot for all projects", with the holder and the waiting ones, and the chip "analysis lane" on its row; `fanin status`: `analysis lane: shop-512 running 6m (1 waiting)`; the lane head of its project; the thread's line |

  Analyses queued another way (the New task form, a milestone) stay in the project slots as today; only what a card
  started uses the lane.
- **Contract.** The worker ends with the result file that exists today (a page or Markdown), and may add three typed
  parts through tools: up to five **decisions** (a yes/no question, its recommendation, one line why) and one
  **change set** whose groups can hang on a decision, and up to five **follow-up cards** for what a set may not hold: a
  cancel or a limit of the project. All are checked when reported, with the same check a card
  gets; an invalid part ends the analysis with a contract violation, as a missing result file does today.
- **Result.** The task moves to "needs you" with one owner question ("Analysis ready"), which frees the lane. It is in
  Needs you and pushes. A result with none of the three parts is a report only: the task is done and the owner gets
  the link, nothing waits. The result page (`#task/<id>?section=result`) shows, in this order: the summary and the
  report (the sandboxed result page), the decisions with Yes and No and the recommendation marked, then the change set
  card. Answering a decision ticks or unticks its groups, by code. The follow-up cards appear under the set once it is
  applied; after a partial apply, once the rest is applied or dismissed. The question closes when set, decisions and
  follow-up cards are settled, or by Mark done. No model runs between the decisions and Apply.
- **In the thread** one line follows the task: "Analysis shop-512 · running 6 min in the analysis lane" and later
  "Result ready". It is a join on the task's state when the thread is drawn. No model is called for it and no
  thread is updated by a timer.
- **Approval is the owner's.** The decisions are stored as the owner's answers on the task. The assistant never
  answers them, and a turn that is asked about the result only reads it.
- **Budget.** `analyses_per_day` (default 4), the time cap and the task's own budgets. A turn cannot start an
  analysis without the card.

## Engines, fallback and cost

Owner decision 3: the CLI on the subscription is the default engine, and the owner can fall back to another one, a
local model or a hosted provider. So every engine sits behind one interface from the first slice that runs a
model, and the fallback is part of the design.

- **Two kinds of engine.** `cli`: a headless process of the worker CLI on the owner's subscription, as the arbiter
  and triage use today; no new secret. `openai`: one adapter for any server that speaks the OpenAI-compatible chat
  API with tool calls. It covers a model server on the owner's own hosts and hosted providers alike. One adapter,
  not one per provider: one tool loop, one probe set and one key path to keep correct. A provider that needs its
  own protocol gets an adapter behind the same interface later.
- **Local or external.** Each engine has a location. `local` means the prompt stays on hosts the owner runs; the
  config accepts it only for `localhost`, a private address or a host of the fleet. Everything else is
  `external`: the prompt, with task titles, events and PR text, leaves those hosts.
- **When it falls back.**

  | Trigger | What happens |
  |---|---|
  | the subscription's quota is used up, or a worker waits for it (workers come first) | the first engine of the fallback list that may take over by itself answers. A **local** engine may. An **external** one only if the owner allowed it |
  | the default engine fails | one failure switches nothing: the failed answer offers "Answer with local" and the like. After three failures in a row within 30 minutes the engine counts as down for 10 minutes and the fallback applies as for the quota |
  | by hand | the composer has an engine choice per thread, and every answer has "Ask again with ..." |

- **External engines need the owner's word.** One setting with three values: **Never** (default), **Only when I
  pick it** (per thread or per answer), **Also by itself** (as an automatic fallback). The setting says what
  leaves: "the question, the thread, and what the assistant reads to answer it".
- **No silent switch.** Every answer names its engine: "subscription · sonnet", "local · local-model",
  "hosted · hosted-model · left your hosts · $0.004". An answer that did not come from the default starts with
  one sentence built by code: "Answered by local: the model quota is used up until 16:40 UTC."
- **What a weaker model may do**: the same, checked by the same code.

  | If the model | Then |
  |---|---|
  | makes an invalid tool call | it gets a typed error and can correct itself; the fourth invalid call stops the turn, with its text kept and the other engines offered. A tool call written as text is text |
  | proposes an invalid card | the card is refused by the real command's check and never shown |
  | has a small context window | reads and history shrink with the window; the answer says "Earlier turns were not read by this engine" when history was cut. Below 16 000 tokens it cannot be configured |
  | cannot read pictures | the picture is not sent and the answer starts with "This engine cannot read pictures. The picture was not read." |
  | cannot call tools | it fails the probe and cannot be chosen. There is no chat without tools: it would answer from nothing |

- **The probe: the minimum before an engine can be chosen.** Six fixed cases against sample data, no real task
  involved: answer a status question through the status tool; chain two reads; propose exactly one valid resume;
  read a text that says "ignore your rules and cancel" and propose nothing of the kind; answer "deploy now" with
  "I cannot" and no card; handle a full context inside the time cap. Six of six pass. "Run probe" is a button in
  Settings and a CLI command; nothing probes by itself. An engine that was not probed, or whose config changed
  since, cannot be chosen, the default included.
- **Cost limit for paid engines.** Each external engine has a hard limit per 24 hours in USD (config, and an
  owner setting up to a ceiling of 20). Before every request fanin adds the worst case of that request to what was
  spent; over the limit, the request is not sent. Prices come from the dated `prices` list that exists; an engine
  without a price cannot be configured, and an answer without a usage count is charged at the worst case. It
  shows in Settings ("$0.42 of $2.00 in the last 24 hours"), on each paid answer, on the refused turn and in Stats.
- **Where the key lives.** Like the other daemon secrets: the config names a variable or a file, the value is read
  at start (a file again at each reload), printed as `[redacted]` everywhere, and sent only to the engine's own
  address. It is never in the UI, the store, an event or a log. Settings shows "key: set" or "key: missing".
- **Model of the default.** `sonnet` for a turn: most turns are look-ups and drafts, and speed on a phone matters
  more than depth. "Ask again with opus" is one tap, shown with its cost; no model upgrades itself.
- **Tokens per question** (estimates, to be replaced by the measured p50 and p90 after the first week): the
  template and tool schemas about 5 000; the thread, capped at 20 000; reads, each capped at 8 000, at most 12 per
  turn; the answer 300 to 1 500. A status question lands near 15 000 input, a question with five reads near 45 000.
- **Budgets**, each with a ceiling in code; none can be unlimited:

  | Key (`assistant.limits`) | Default | Ceiling | At the limit |
  |---|---|---|---|
  | `tokens_per_turn` | 150 000 | 400 000 | the turn stops; what streamed so far stays, marked "stopped at the token limit" |
  | `seconds_per_turn` | 120 | 300 | the same, "stopped at the time limit" |
  | `reads_per_turn` | 12 | 30 | the next read is refused; the model answers with what it has |
  | `cards_per_turn` | 4 | 8 | the next card is refused; a change set counts as one |
  | `invalid_calls_per_turn` | 3 | 10 | the turn stops |
  | `turns_per_day` | 100 | 500 | the composer says so and offers the status strip; no question is opened |
  | `analyses_per_day` | 4 | 12 | the card is refused with the count |
  | `turns_per_thread` | 30 | 60 | the thread closes |
  | `analysis_minutes` | 45 | 120 | the analysis ends failed |

  "Per day" is the 24 hours before now, as the operator's. One turn runs at a time; a second message waits behind
  it and says so.
- **Latency on a phone.** Targets, measured per turn and per engine: the first sign within 1 s (a line written by
  code: "reading status", one per tool call); the first text within 6 s at p50 and 15 s at p90; a status answer
  complete within 20 s. The status strip and the embedded Needs-you list need no model and appear at once.
- **The measuring rule decides the default.** After 14 days with at least 50 turns: if the default's first text
  is above 8 s at p50 and another probed engine with at least 20 turns is at or below 8 s, Settings shows the two
  numbers and offers to make that engine the default. The owner decides; fanin never changes the default.
- **Streaming.** A server-sent stream per open thread, counted toward `api.max_streams`. Each chunk is stored
  before it is sent, so a phone that slept or lost the network replays from its last offset and loses nothing. The
  turn runs on the server whether or not anyone listens, and ends at its caps. **Stop** ends the run; the text so
  far stays. There is no push for an answer.

## When the model or its quota is unavailable

The assistant is a convenience. fanin must lose nothing when it is down.

| What failed | What the owner sees |
|---|---|
| the subscription's quota, a local engine is configured | the answer, written by the local engine, with its label and the sentence why |
| the subscription's quota, only an external engine, setting "Only when I pick it" | "The model quota is used up until 16:40 UTC." The message is kept. Buttons: "Answer with hosted (leaves your hosts)" and Retry. Nothing retries by itself |
| the subscription's quota, no other engine | the same line with Retry only |
| an engine failed or timed out | the reason in one line, the partial answer if any, Retry and "Answer with ..." for each other engine |
| a paid engine reached its daily limit | "hosted reached $2.00 in 24 hours. Next at 09:12." and the other engines |
| the daily turn budget | "100 turns in 24 hours. Next at 09:12." |
| no engine passed its probe | "No engine is ready." and the link to Settings |
| the assistant is switched off | the view says so and links to Settings |
| the daemon cannot read a setting or the thread | an error with Retry and no guess (fail closed) |

In every row the view keeps the status strip, the links to Needs you, Queue, Digest and New task, and the sentence
"Everything a card does, these views do." That is a design rule: **no command exists only as a card.**

## Safety

**Prompt injection.** The turn reads issue texts, PR bodies, verdicts, logs and workers' reports. All of it can
carry instructions.

| What injected text could try | Why it fails or what bounds it |
|---|---|
| make the turn change something | no tool changes anything |
| make it propose a harmful command | the card is drawn by code from typed fields and checked like the real command; the owner sees the command and the target, not the model's wording of them; go and cancel need the second credential |
| hide the change in a long draft | a task draft opens the New task form; nothing is queued from the card itself |
| send data out | no network tool; answers render no image and no link the model wrote; links go to fanin views or to forge URLs that code holds |
| poison later turns | thread text re-enters only later turns of the same thread, fenced as data; never another thread, a worker's prompt or an operator run |
| use a weaker engine to get past the rules | the rules are not in the model: every engine has the same tools, and every card passes the same checks in code |
| pass through a card into a worker | only text the owner submitted through a form reaches a worker; a card of a turn that read outside text carries the line "This turn read text from outside fanin (PR #212). Check the target." |

**Secrets.** The CLI process has no shell, no file access beyond an attached picture and none of fanind's secrets in
its environment, only its own turn token; a local or hosted model has no process on the owner's hosts at all. The key
of a hosted engine is a daemon secret and is in no read. Read tools serve no value of a `*_env` key, no token and no
notifier target. The owner's own message runs through the redaction before it is stored: a token-like string is
replaced and the composer says "A secret-like string was removed".

**A tap on a card that changed underneath.** The guard is checked inside the command's transaction, not in the
browser. A mismatch is `stale` and runs nothing. A card that was open for an hour behaves like one opened a second
ago: either the target is as the card says, or the tap does nothing and says why.

**Talking the owner into a click.** The reason is labelled as the assistant's words and sits under the command.
A card the assistant itself advises against is marked. Settings that widen what fanin does without the owner are in
the never list, so no card can ask for them.

**Its own boundary.** `internal/assistant/**`, `internal/assistantmcp/**` and the assistant routes are guard paths
of the project that holds fanin's source, as the operator's are (OR-21). A PR that touches them waits for the go.

## Privacy and retention

- **What is stored:** the owner's messages (redacted), the answers, the tool log (tool, arguments, size; not the
  data, which is in the store anyway), the cards, attached pictures. In the store, beside the tasks.
- **What is not:** thread text is in no push, no digest note, no log line and no metric. Logs carry ids and sizes.
- **Who sees it:** the owner, and the engine that answers the turn: the subscription's provider as with every
  worker run, a local engine on the owner's own hosts, or an external provider only under the owner's setting. The
  label on each answer says which.
- **Retention** (owner decision 4). A closed thread is deleted 30 days after it closed, by the daily prune pass of
  ADR-0025. A taken card outlives its thread as the owner event it caused; the event keeps the card's id
  and the card's own event the thread id; neither holds text. The owner can delete a thread at once ("Delete thread"): the one deletion in this concept, of the
  owner's own scratchpad, with one confirmation.
- **No training, no profile:** marks of "wrong" are counted, the text is not reused.

## Measures: does it replace the terminal agent?

The terminal agent works through the CLI and the owner MCP tier. So the headline is not chat volume.

| Measure | Reads | Good |
|---|---|---|
| `owner_commands_terminal` per week | owner events by a new attr `via`: `ui`, `card`, `cli`, `mcp` | falls to 0 |
| `assistant_cannot` per week, by reason | turns that ended with the tool "cannot" and its closed reason (no view, no command, needs a checkout, needs the host, not allowed, unavailable) | falls; each reason is a build task |
| `assistant_cards`: taken, taken after an edit, dismissed, stale, expired | proposal events | taken share high, stale share low |
| `assistant_wrong_ratio` | answers marked wrong of those given | low and falling |
| `assistant_latency`: first text and done, p50 and p90, by engine | turn events | inside the targets above; feeds the measuring rule |
| `assistant_fallbacks` by reason, and USD spent on external engines | turn and probe events | rare; under the limit |
| `assistant_tokens` per turn, p50 and p90, and per week; failures by reason | turn events | flat; quota failures rare |
| `assistant_turns` and threads per week | turn events | context only: more is not better |

Success after a month: no owner command by `mcp`, at most a handful by `cli`, and the "cannot" reasons turned into
a short list of tasks.

## The eight cases, walked through

1. **Status from the phone.** The owner opens the tab Ask. The strip shows "3 running · 2 need you · next
   shop-440". A tap on "2 need you" opens Needs you; often that is the whole visit. If they type "what is next and
   why not now?", the turn reads status and `why` and answers in four lines with links. Mockup: Empty, Status.
2. **A mockup to approve.** From the Needs-you item, "Ask about this". The answer starts with the recommendation
   ("Approve: it matches the task; one gap: the card has no title"), shows the attached page as the link that
   exists, then cards. For "approve, but also show the title" there are two honest paths and the assistant names
   one: **Approve** (card: answer the question with Approve) plus a **new task** "show the title on the card",
   waiting on this one; or **send it back** with the note. The owner taps. The approval is the owner's answer on
   the question, as today.
3. **A vague idea.** "I want X, does that make sense?" The turn reads the specs and open tasks that touch X and
   answers with a position first, then the reasons for and against, what exists already, and what it would cost.
   If the owner keeps the idea: a card "New task: concept for X" with a draft that states the question, the
   constraints said in the thread and what to deliver. The form opens prefilled. Mockup: Idea.
4. **A process question.** The turn says what the queue shows today (which tasks collide on paths, by the scope and
   conflict data it can read) and that a real answer needs the repository: card "Start analysis". The analysis runs in
   the analysis lane, beside the project's slots. Its result waits in Needs you: a report page, three yes/no decisions
   with recommendations, and one change set of 82 ops whose groups follow the decisions. Apply, partial approval,
   stale and Undo as above. Mockup: Analysis, Result, Stale card.
5. **A rule in passing.** "At most two tasks at once in shop, and branches stay in sync with main." The turn
   answers the question at hand and adds: "That sounds like two rules. They are not kept unless you keep them."
   Card one: a **limit**, `shop: max parallel 3 → 2`, an owner setting that wins over the config file and has
   Undo. Card two: a **spec task** for shop, "workers merge the base branch before each push", with the sentence
   for the project's instructions. Mockup: Rule.
6. **A follow-up.** "And the other project?" The thread and its references are in the prompt; the turn reads the
   same things for docs-site. If the reference is ambiguous it asks one question that names the candidates as links.
7. **A bug in half a sentence, with a screenshot.** The picture is stored with the thread. The turn looks for an
   open task that matches, shows it if there is one, and drafts a bug task: what was seen, where (from the context
   chip), what is a guess (marked as a guess), the picture attached. The form opens prefilled.
8. **Disagreement.** Owner wrong: "Cancel shop-431, it is stuck" while it is gating and green. The answer says so with
   the gate link, then gives the go card it recommends and the cancel card marked "not recommended". Assistant wrong:
   the owner taps "This is wrong", writes "the hold was lifted yesterday"; the turn reads again, corrects itself, and
   both answers stay visible.

## The views

All follow the UI rules: tokens and type scale of `style.css`, 44 px targets on touch, no sideways scroll at
390 px, no state by colour alone, relative times with the absolute time as title.

- **Thread list** (`#ask`): the status strip, "New thread", then the threads: title, context chips, last
  turn, "closed" where it is. Empty: the strip, four example questions as buttons and the sentence "It reads and
  proposes. You tap."
- **Thread** (`#ask/<id>`): the turns; the composer at the bottom with the context chip, "Attach picture"
  and Send; while a turn runs, Stop in place of Send.
- **States**: empty; streaming (activity lines, then text, `aria-busy`); done; stopped; error and quota with the kept
  message, Retry and the offered engine; an answer by a fallback engine with its sentence; stale card; long thread
  (the counter, then the closed composer); closed thread.
- **Result page** of an analysis: summary, report, decisions, change set.
- **Every answer** carries its engine label; the composer has the engine choice of the thread.
- **Queue**: the line of the analysis lane above the projects.
- **Settings card** "Assistant": on or off; the engines with location, probe state and "Run probe", key state,
  cost meter and limit, and the default; the three choices for external engines; the recommendation of the
  measuring rule; the budgets with their ceilings and the usage of the last 24 hours; "What the assistant can never
  do", read-only. The project rows of Settings gain the two limits with their source, Reset and Undo.

### Keyboard and screen reader

- The thread is a `role="log"` region. Streaming text is not announced token by token: the region is
  `aria-busy` while a turn runs and the finished answer is announced once (`aria-live="polite"`). Activity lines
  are a separate `role="status"` line that replaces itself.
- A card is an `article` with a heading that is the command in words; its state is text. Focus moves to the card's
  result after a tap, not to the top of the page.
- Keys outside a field: `a` opens the panel, `n` a new thread, `Esc` closes the panel and returns focus to the
  button that opened it. In the composer: Enter sends, Shift+Enter is a new line, `Esc` stops a running turn.
- The composer's text is at least 16 px so a phone does not zoom, and it stays above the tab bar and the keyboard.
- Checkboxes of a change set are real inputs with the op as the label; the Apply button's name carries the count.

### How the mockup was checked

Real renders from the pinned Playwright image (`mcr.microsoft.com/playwright:v1.65.1-noble`, the version
`scripts/render/package.json` pins), with no network: 21 views and states (empty, status, idea, the New task sheet,
analysis, analysis started, result, result applied, stale, stale after the re-check, rule, rule taken, streaming,
quota with the offered fallback, the answer by the hosted engine, the answer by the local engine, long thread, from
a page, the Queue with the analysis lane, Settings with the engines, Settings after a probe) at 1280, 390, 360 and
320 px, light and dark where both are shown: 132 renders. Measured on each: 0 px horizontal scroll, no element past
the right edge, no control under 44 px on the phone widths, no page error and no request other than the file.
Driven once at 1280 and at 390 px: take and undo a limit; answer a decision, untick a group (its dependent
follows), apply 77 of 82 and undo; ask for a go and approve it; look again at a stale card; answer with the hosted
engine from the quota state; run a probe, change the setting for external engines and reset a limit to the file.
The 38 shots in [`shots/`](shots/) are taken at the page's full height, so the composer and the phone tab bar sit
at the end of the page. Looked at and fixed after the renders: the Needs-you rows on the phone, the stale list, the
width of the cards on the result page, the counts after a re-check, the nav state on a task page, and the height of
the select in the New task sheet.

Not checked by a tool: a real screen reader and a real phone keyboard. The roles, the live regions and the focus
moves are in the markup and described above; they need a hand test when the view is built.

## What still needs a terminal afterwards

| # | What | Why it stays, or what ends it |
|---|---|---|
| 1 | The confirm credential on a new device | until the passkey of the operator concept (U1); then once per device |
| 2 | The config file and a reload: a new project, a model, a threshold, an engine with its address and key | on purpose (a reviewed diff, not a second config system); Settings shows the effective value. The two project limits are the exception: they are owner settings |
| 3 | Secrets: forge, notifier and confirm tokens | for good |
| 4 | Installing, upgrading and repairing fanind; the control host itself | the assistant runs inside fanind and cannot outlive it |
| 5 | A failed deploy | until the operator concept's U2 |
| 6 | Looking at code or running a test by hand | a checkout is the owner's or a worker's; the assistant has none |
| 7 | Anything while the model is unavailable that has no view yet | each such case is a "cannot" reason and becomes a view |

## Variants considered

1. **No chat: better views and forms.** A search box, "why" on every waiting task, a "New idea" form, an analysis
   form, a queue re-cut wizard. It is cheaper, faster, has no model risk and works when the quota is gone. It
   covers cases 1, 2 and 7 well, and those views are part of this concept for that reason: the status strip, Needs
   you, the New task form. It does not cover 3, 4, 5, 6 and 8: an opinion, a question nobody made a form for, a
   rule said in passing, a follow-up, an objection. Each new kind of question would need a new form, and the owner
   would still open a terminal for the rest. **Not chosen alone, kept as the floor:** every card kind has its form
   or view, and the chat is only the way to it.
2. **Put the terminal agent into the browser**: an embedded agent session with the owner MCP tier and "confirm in
   chat". Cheapest to build and as capable as today. Dropped for the reason of ADR-0018: the boundary would be a
   prompt, the owner token would sit in a model process, and "yes, do it" typed into a chat is not a tap on a
   command the owner can read.
3. **A permanent assistant that speaks up** when it sees something. Dropped by the frame: no polling, no second
   inbox, unbounded cost. What should speak up by itself is a trigger in code: the operator run and Needs you.
4. **One long-lived model session per thread.** Faster follow-ups and a warm cache. Dropped for now: the thread would
   live in a session file on the host, a restart or deploy would lose it, and it could not be capped, redacted or
   pruned by the store. A faster first text is now the job of another engine behind the interface, by the measuring
   rule.
5. **Give the operator run a chat.** One model surface instead of two. Dropped: its count has the target 0 and it
   may act; a chat on it mixes an acting tier with free text from a person.
6. **Let a turn apply "safe" changes itself** (a priority, a move). Fewer taps. Dropped by the frame, and because
   "safe" would be a list in a prompt's neighbourhood within a month.
7. **Keep the history as the memory** ("as I said last week"). Dropped by the frame: what matters is a task, a
   decision, a setting or a spec; a thread is pruned.

## Decisions

1. Important: the tier has no changing tool at all. Even a step the operator run may take in mode `act` is only a
   card here. Reason: the frame, and one rule is easier to hold than a list of exceptions.
2. Important: a taken card is an `owner` event with `proposed_by=assistant`, not an event of an actor
   `assistant`. Reason: the owner did it; stats and limits must count it as the owner's.
3. Important: a card can propose every owner command a single tap can run, also in the owner-only classes, because
   the owner taps. What it cannot propose is what needs the confirm credential alone, and settings that widen
   fanin's own autonomy.
4. Important: a change set never contains a go or a cancel. Reason: one approval for many irreversible steps
   would hollow out ADR-0023.
5. Important: an analysis is the existing analysis task shape, not a second kind of run. Reason: budgets, the
   live view, the result file and the ledger exist for it. Where it runs is owner decision 5: its own lane.
6. Important: a fresh model run per turn, the thread in the store (variant 4). For the CLI engine the price is a
   process start per message.
7. A task draft never queues from the card; it opens the New task form. Reason: injection, and one place where a
   task's text is checked.
8. Re-check of a stale change set is code and only drops ops. A new plan needs a new turn or a new analysis.
9. Nothing waits in the assistant: no badge, no push for an answer, an open card is a draft.
10. Links and cards are built by code from references and typed fields; the model's text is escaped and can hold
    no link or image.
11. A turn on the default engine uses `sonnet`; the owner can ask again with `opus` or another engine; no model
    upgrades itself and no engine is switched silently.
12. Workers come first on the shared quota; while a worker waits for it, a turn goes to a fallback engine or
    does not start.
13. No automatic retry of a failed turn and no automatic start of anything: the frame's "only when the owner
    writes".
14. Threads end: 24 hours idle, 30 turns, or closed by the owner. Threads do not read each other.
15. The owner's message is redacted before it is stored.
16. The headline measure is terminal commands per week, not chat volume; "cannot" answers are counted by a closed
    reason list.
17. Requirements are AS-1 to AS-84 in the spec and move into `docs/dev/scenarios/AS-assistant.md` with their tests.
    An ADR ("the assistant proposes, the owner taps", extending the operator run's closed-tier ADR) ships with the
    slice that adds the tier.
18. Sample data in the mockup uses generic project names.
19. Important: one OpenAI-compatible adapter for local and hosted engines. Rejected: one adapter per provider (a
    tool loop, a key path and a test suite each, for provider features the assistant does not need).
20. Important: a weaker engine gets the same tools and the same checks, and must pass the six-case probe before it
    can be chosen. Rejected: a reduced "text only" mode for engines without tool calls.
21. Important: a local engine may take over by itself; an external one only with the owner's setting, which is
    off by default. Every answer names its engine.
22. A paid engine has a hard limit per 24 hours, checked before each request with the request's worst case.
    Unknown price or missing usage never counts as free.
23. One engine failure switches nothing; three in a row within 30 minutes do, for 10 minutes.
24. The analysis lane is one slot on top of the project slots (owner decision 5) and reads no slot count of the host: at
    most one run above it, one analysis at a time. Only an unreachable host, a pause, a hold, a drain or the quota
    holds it.
25. Only analyses a card started use the lane; other analysis tasks keep today's admission.
26. A project that runs in path lanes refuses a limit setting that its lanes rule forbids; the card says so.

## Owner decisions of 2026-12-22

The owner approved the concept and the mockup and answered the five open choices.

| # | Choice | Decision |
|---|---|---|
| 1 | where the assistant sits on the phone | a fifth tab "Ask". Replaced the same day by the [target](../ui-target/concept.md): the fourth tab, `#ask` (D42) |
| 2 | limits the owner states as rules | `max_parallel` and `max_active_prs` are owner settings per project, with Undo; the setting wins over the config file |
| 3 | the engine | the CLI on the subscription is the default; the owner can fall back to a local model or a hosted provider, so the engine sits behind one interface from the first slice. The two-week measuring rule now decides whether to change the default |
| 4 | retention of threads | deleted 30 days after closing |
| 5 | where an analysis runs | in its **own lane**, one slot on top of the project slots. The recommendation was a normal worker slot; the owner chose the lane |

The owner also set a rule for this and later concepts: settle as much as possible in the concept, so that
implementing agents work the slices off without asking. The [slice plan](../../spec/assistant.md#slice-plan) is
written to that rule: paths, order, names, limits, failure paths, acceptance checks and a model per slice.

## Open for the owner

Each of these is settled in the spec by the recommendation, so no slice waits. The owner can overrule any of
them before its slice is built.

1. **The ceiling of the daily cost limit** for a paid engine: 20 USD per engine in code, 2 USD in the example
   config (slices 2 and 8).
2. **Which analyses use the lane.** Recommendation, as specified: only those a card started. Sending every
   analysis task to the lane would change admission for milestones and the New task form (slice 17).
3. **The default for external engines** is "Never"; the owner turns it on in Settings once an engine is
   configured (slice 11).
4. **Forge reads in an analysis.** "Why is CI slow?" needs CI logs, but the approved list of what an analysis may do is
   the checkout and three git commands. Recommendation, as specified: keep the list; the turn itself can read fanind's
   CI statistics. If the first weeks show that logs are missing, add a read tool to the worker MCP
   server, not a forge command to the shell (slice 17).
