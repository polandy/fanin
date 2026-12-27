# fanin web UI: the target (Inbox, Work, Report, Ask)

Status: approved by the owner on 2026-12-22 (the target, the mockup and the six [decisions](#12-decisions-of-the-owner-2026-12-22));
nothing is built. Mockup: [`index.html`](index.html) (one self-contained file, no external request; the data is
invented). Rules of record: [ui.md](../../spec/ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built) and
D38 to D47 of the [design concept](../../design-concept.md); where this text and the spec differ, the spec wins.

This file is the critical review the target came from. Scope of the review: the planned final web UI (every mockup
and concept under `docs/dev/mockups/`, the design concept, `docs/dev/spec/ui.md` and the related specs, the assistant
concept, merged with #837), the UI as built in `internal/api/web` (rendered against the repo's render
fixture at 412 px and 1440 px, light and dark), and the 119 open tasks of the project on 2026-12-22.

Pictures of the mockup, in [`shots/`](shots/): the Inbox on a busy day
([phone](shots/inbox-phone412-light.png), [dark](shots/inbox-phone412-dark.png),
[320 px](shots/inbox-phone320-light.png), [desktop](shots/inbox-desktop-light.png)) and with nothing waiting
([phone](shots/inbox-clear-phone412-light.png)); Work ([phone](shots/work-phone412-light.png),
[desktop](shots/work-desktop-light.png), [Stuck](shots/work-stuck-phone412-light.png),
[Next](shots/work-next-phone412-light.png)); a [project](shots/project-harbor-phone412-light.png) and a
[task that takes too long](shots/task-orchard-sync-3-phone412-light.png); Report
([phone](shots/report-phone412-light.png), [desktop](shots/report-desktop-light.png),
[causes](shots/report-causes-phone412-light.png), [log](shots/report-log-phone412-light.png));
[Ask](shots/ask-phone412-light.png); [Settings](shots/system-settings-phone412-light.png); the states
[offline](shots/state-stale-phone412-light.png) and [read error](shots/state-error-phone412-light.png). The UI as
built before the target: [Now](shots/before-built-now-phone-light.png) and a
[task page](shots/before-built-task-fanin-cutover-2-phone-light.png) with the unstyled step bar.

Kept without discussion: fanin's safety rules (what needs the owner's confirmation; the confirm token is never seen
by an agent), no sideways scrolling, light and dark, no build step, accessibility. Everything else was open.

## 1. Verdict

1. The planned UI is a set of well-made views that grew one concept at a time. It answers "what is the state of X"
   in sixteen places and "what do I have to do, by when, and what does it cost if I do not" in none.
2. The owner's real failures (an approval that expired unseen, a mockup link that could not be found, "4 need you"
   without knowing which do) are not view bugs. They come from three structural causes: no single place for what
   waits on the owner, no named actor per waiting thing, and internal vocabulary as labels.
3. The target has four places (Inbox, Work, Report, Ask) and a System page. It is a larger change than a tidy-up
   and it earns it: the two most costly jobs drop from 4 taps to 2, two dead ends get a path, and sixteen views
   become four.

## 2. Who uses it

One owner, several projects, mostly on a phone (412 px, installed), for seconds at a time: understand, decide,
leave. Sometimes at a desktop to dig into one task or tune the system. An assistant and an autopilot do the routine
work, so the UI exists for trust, decisions and steering.

## 3. Jobs, ranked

Ranked by how often the owner comes for it, then by what a failure costs.

| # | Job | How often | Cost of failure |
|---|---|---|---|
| J1 | Decide what waits for me: answer a question, give the go for a merge | many times a day | work stands still |
| J2 | Approve or deny a pending approval before it expires (15 min) | daily | the action is lost silently; seen in real use |
| J3 | Glance: is everything moving, what is running | many times a day | low, but it is the reason to open the app |
| J4 | A task takes far too long: why, and how do we finish it | weekly | hours of worker time and cost |
| J5 | Something blocks a whole project (a pause, a red main, a green PR that does not merge): see it and clear it | weekly | a whole project stands still |
| J6 | From a push notification to the decision | daily | same as J1 and J2 |
| J7 | Open the mockup or result I am asked to approve | weekly | seen in real use: link not found |
| J8 | Add a task or an idea | daily | low |
| J9 | Change the order, start something sooner | weekly | low |
| J10 | Make it faster: see what costs time, pick a proposed change, see whether it helped | weekly | slow system stays slow |
| J11 | Trust: what did fanin decide and do without me | daily, short | wrong decisions go unseen |
| J12 | Cost and health (numbers, hosts, deploy, scheduled jobs) | rare, desktop | low |

## 4. The jobs walked through the planned UI

Phone counts start on `#now`, desktop on `#pipeline`. "Planned" means the approved mockups and `ui.md`; "built"
means the render of today's code. A tap is one press; typing and the unlock of approvals (confirm token, once per
8 hours) are named apart.

| Job | Planned path | Taps | Where it fails |
|---|---|---|---|
| J1 question | Now row, option, Send | 3 | fine; the review pass is a second view for the same list |
| J1 go | Now row, "Go", "Confirm go", then the new item "Approve" | 4 (+ unlock) | one decision, three confirmations; after the third tap a new item appears that must be found |
| J2 approval | Now row of kind "Confirm", "Approve" | 2 | no place of its own, no push, minutes computed at paint (no ticking), expired cards vanish, and the card names the task id only: no title, effect in one clipped sentence (owner note, 2026-12-22) |
| J3 glance | Now: six tiles, then sections | 0 | the first screen of the built Now shows the tiles and 4 of 7 items; Running starts 1.5 screens down; page is 3174 px (3.5 screens) |
| J4 too long | Now, Running row, task page | 1 | the page says "Running for N h" with no judgement, no usual duration, no cause and no way to finish except Cancel. Dead end; the owner asks in chat |
| J5 pause blocks | Projects tab, card, project actions, Resume, press again | 4 to 5 | a pause the owner set is not in "Needs you" at all; a paused task is filed under "Being fixed, no action needed"; items are ordered by kind, never by how much they block |
| J5 green PR | pill word on the card, sentence on the task page | 0 to 1 | depends on words like "Held", "Waits for merge turn", "Nothing drives this" |
| J6 push to decision | link to the task page, then as J1 | 2 to 3 (+ unlock) | approvals send no push at all |
| J7 mockup | Needs-you item, task page | no path | the question holds the file path as plain text; the planned task head drops the "Result" and attachment links the built page has |
| J8 add task | "⋯", "New task", form | 2 | the base frame has no form at all (both links open the Queue) |
| J9 reorder | Queue tab, Actions, Top | 3 | the built Queue shows 430 px of controls before the first row |
| J10 pick a change | Stats tab, "Bottlenecks" link, "Set to 3…", "Set to 3" | 4 | one link inside Stats is the only way in; "did it help" is gone after 7 days; learning results live in another view |
| J11 what fanin did | Digest (push link or a row), Decisions ("⋯"), Runs (from Settings), Learning | 1 to 3 each | four views for one question |
| J12 cost today | Now, scroll to "Today" | 0, 2.5 screens of scroll | - |

## 5. Findings

Severity: critical = a decision is lost or cannot be made; high = the owner cannot do the job in the UI and goes to
chat; medium = slower or confusing; low = polish.

| # | Sev. | Finding | Evidence | Cause |
|---|---|---|---|---|
| F1 | critical | "Needs you" counts things that do not need a decision. | Built Now on the fixture: "7 need you" = 2 questions, 2 go, 1 failed run, 2 holds. `needsItems` also adds dead waits, undriven tasks and paused projects. Owner: "4 need you, which really?" | The list is built from task states, not from "who has to act". No item says why it is the owner's. |
| F2 | critical | A pending approval has no home, no clock, no push, and vanishes when it expires. | `confirmcard.js` computes minutes at paint; `notify` sends nothing for a confirmation; owner let cancels expire. | Approvals were added as one more item kind. |
| F3 | critical | A pending approval does not say what it belongs to. | Owner note 2026-12-22: no task number visible in the list. `confirmSentence` prints the id inside a sentence, never the title; the effect of a cancel (dependents, replacement) is one clause. | The card was written for the task page, where the task is known, and reused in lists. |
| F4 | critical | The link to a mockup that needs approval cannot be tapped. | The question text carries a path; page text is set as text; the planned task head has no links. Owner could not find it several times. | Links are part of free text, not typed data. |
| F5 | high | Sixteen views, heavy overlap. | The owner's list appears in 7 places (Now, review pass, inspector, lane band, project card, project page, task page); "what fanin did" in 4 (Digest, Decisions, Runs, Learning); "why work waits" in 5 (rail line, queue row, project sentence, Bottlenecks, Ask). | One view per concept; no view per job. |
| F6 | high | Blockers are not ranked by cost and the worst ones are hidden. | Owner pause absent from Needs you; paused task under "Being fixed"; order by kind (`pipeline-review.js`). | No "blocks n tasks for t" on an item; attention has no cost. |
| F7 | high | A task that runs far too long has no explanation and no way to finish. | Built task page: "Running for 575 h 12 min", "In this state since", Live, Cancel. None of the five rescue triggers fires for a task that is simply long. | Duration is shown, never judged against the usual; the finishing actions (note, restart, stop) sit in an unbuilt agent page. |
| F8 | high | Internal vocabulary as labels. | slots, lane, lock, hold, gate, chain, stop line, dead wait, "nothing drives this", expedite, overturn, p50, zero-touch, revision, "approval: mockup", raw config keys (`max_parallel`, `resumes_per_task`). "Ask" / "Ask me" / "Asks you" / "asks you" mean four things; "lane" three; "limit" four. | Labels come from the code's nouns. |
| F9 | high | One merge needs three confirmations in a row. | Go, "Confirm go", then "Approve" on a new item, plus the unlock. | The two-token rule (ask with one, approve with the other) is drawn as two separate user steps even when the same person does both in the same minute. |
| F10 | medium | The mockups contradict each other on navigation. | Five different tab bars; gear versus "⋯"; `#task-x` versus `#task/x`; `#run/x` versus `#operator/x`; Decisions as a tab in two mockups although UI-R19 forbids it; "Confirm" and "Accept all" in the digest although the routes answer 410. | Each concept drew its own frame. |
| F11 | medium | "Ask" as a fifth tab treats a symptom. | The owner's four chat questions ("what is running", "why five hours", "are the optimisations done", "can I influence the bottlenecks") are all questions the views should answer at a glance. | The views do not answer them; chat fills the gap. |
| F12 | medium | Density is spent on the wrong things. | Built Now: six tiles take the first 230 px and repeat the section heads; Stats is 7975 px on the phone (8.7 screens); Queue has 430 px of controls before row one. | Counts first, content second. |
| F13 | medium | After an action the trace is thin. | Expired approvals vanish; "Go asked: approve it" creates a new item elsewhere; only the Queue has Undo; no list of what the owner decided. | Each action was designed alone. |
| F14 | medium | Empty, error, stale and loading states are missing from the base frame. | The base frame draws happy paths plus one stale host. | - |
| F15 | medium | The built task page's step bar is unstyled on the phone. | Shot `before-built-task-fanin-cutover-2-phone-light.png`: "queued running verify gating merging done" as six plain lines. | Missing phone rule. |
| F16 | low | A token pair fails AA. | `--ok` (#15803d) on the green tint (#def5e6) is 4.37:1 at 12 px (axe). | - |
| F17 | low | Secondary controls below 44 px on the phone; "New task" and Settings are top-right, out of thumb reach. | Built header "⋯". | - |
| F18 | low | Samples disagree inside the base frame. | "41 USD" is today's cost on Now and seven days' on Stats; cancel text says "the pull request is closed" for a task without one. | - |

## 6. Directions

**A. Tidy the planned structure.** Keep Now, Projects, Queue, Stats, Ask and the "⋯" menu; split Needs you; add
the clock. Wins J1, J2 at low cost. Loses J4, J5, J10, J11: the same facts stay spread over sixteen views, and Ask
stays the escape hatch.

**B. Four places by intent** (chosen). Inbox (decide), Work (watch and steer), Report (trust and tune), Ask (the
long tail), plus System behind the gear. Every waiting thing has one actor; what is the owner's is in the Inbox and
nowhere else as a list. Wins every ranked job except J9 and J12, which stay level or cost one tap. Costs: two new
views built from existing parts, three views merged away, a daemon field per waiting item.

**C. Conversation first.** Ask is the home; the assistant presents cards; views are secondary. Wins open questions
and J8. Loses J3 and J6 (a model turn before a glance), fails closed badly (quota, offline, a wrong answer on a
merge), and puts a model between the owner and the safety-relevant facts.

Why B: the ranking is led by deciding and by not missing a deadline. Both need a deterministic list that works
offline, sorts by deadline and cost, and names the actor. A cannot give that without becoming B; C makes the most
frequent jobs depend on the least reliable part.

## 7. The target

### Structure

| Place | Answers | Replaces |
|---|---|---|
| **Inbox** (start page on every device) | What waits for me, by when, at what cost. One list: approvals with a live countdown first, then decisions, most costly first. The top item is open; finishing it opens the next. Below: "fanin is handling it (n), not counted" and "Decided recently". | Now, Needs you, the review pass, the pending-confirmation cards, the insight strip, the lane band |
| **Work** | What is moving, what is not and why, what comes next. Three segments: Now (per project: working, checking and merging, next, merged today; a board on the desktop), Stuck (what does not move and is not the owner's, with who acts), Next (the order, with the stop line and "start now"). | Pipeline, Projects, Queue |
| **Report** | What happened without me, what would make it faster, did the changes help, the numbers. | Digest, Decisions, Runs, Learning, Bottlenecks, Stats |
| **Ask** | Anything else, in the owner's words; also "add as a task". A proposal is acted on in its thread; the Inbox shows one uncounted item per thread with open ones ([rule](../../spec/ui.md#proposals-of-the-assistant-in-the-inbox)). | the "Ask" tab of the assistant concept, kept as the fourth tab |
| **System** (gear) | Settings, Hosts, Deploy, Scheduled jobs. | Settings, Hosts, Deploy, Jobs as separate entries |

Task page and project page stay as link targets. Phone: four tabs. Desktop: the same four in the header; the Inbox
has a side column. Routes: `#inbox`, `#inbox/<item>` (the push target), `#work`, `#work/stuck`, `#work/next`,
`#project/<name>`, `#task/<id>`, `#report`, `#report/causes`, `#report/numbers`, `#report/log`, `#ask`,
`#ask/<thread>`, `#ask/about/<id>`, `#new`, `#system`, `#system/settings|hosts|deploy|jobs`.

### Rules of the target

1. **One actor per waiting thing.** You, fanin, a worker, or nobody. "Nobody" is a defect and is shown as yours.
   Only "you" counts in the badge.
2. **Every Inbox item says four things**: what, why it is yours (one sentence from the daemon), what it costs
   (tasks blocked, time waiting, money), and until when.
3. **An approval names its object.** Action, task number, task title, effect (cancelled together with which tasks,
   or replaced by which task; for a merge the pull request and target), who asked and when, and a countdown that
   ticks. Expired approvals stay as "Expired" with "Ask again"; nothing vanishes.
4. **One confirmation per irreversible act**, as one sheet that lists the consequences. Reversible acts happen at
   once with Undo. No press-again buttons.
5. **Links are data.** A mockup, a result, a pull request are typed links with a button, on the item and on the
   task page.
6. **Plain words.** See the table below.
7. **Fail closed, visibly.** Offline: the last state with a banner, all action buttons off. Read error: nothing
   rather than something old. Assistant off: the views answer the same questions.
8. **A problem states its cost and the way out**, or says that nothing needs doing.

### Safety rules, unchanged

A merge and a cancel still need the approval tier. From the web the owner's one sheet asks and approves in sequence
(owner session for the ask, the 8-hour approval cookie for the approve); without the cookie the unlock comes first.
An approval asked for by an assistant, a worker or the command line appears as an Inbox item with a countdown: no
agent can approve, and the assistant in the mockup says so. Closing the sheet denies only a request this very sheet
created; someone else's request, or one that already existed, stays pending. Mockups and plans are never approved automatically.
"What always waits for you" is listed in Settings and cannot be switched off.

### Words

| Today | Target |
|---|---|
| slots, "1 of 2 slots", slot full | workers, "1 of 2 workers busy" |
| lane (project row), lane chip | project |
| fix lane, expedite | "start now as an urgent fix" |
| gate, gating, Gate & merge | checks, "Checking and merging" |
| hold, merge hold | "merges are stopped: <reason>" |
| lock #91 | "merging #91 now" |
| chain, "2 in chains" | "waits for <task>", "n tasks wait for this one" |
| dead wait, nothing drives this, undriven | "stuck: nothing moves it" (and it is yours) |
| needs_owner, asks you, Asks you | "waits for you"; the policy is "Ask me first" |
| being fixed | "fanin is handling it" |
| confirmation, Confirm | approval |
| ready for go | "Ready to merge" |
| operator run, intervention | rescue; "fanin was stuck" |
| overturn | "Change this…" |
| zero-touch merges | "Merged without you" |
| cycle time p50 / p85 | "Usual time from start to merge" / "Slowest 15 % took longer than" |
| PR limit a/m, parked | "open pull requests at once", "waits for a free place" |
| revision, question id, head | Details only |

### Tokens

Kept: the base frame's scale (12/13/15/18 px, spacing, radii, 44 and 52 px targets) and palette. Changed: amber
(`--you`) now means only "waits for you"; "being fixed" loses its warn-orange (D32) because amber and orange cannot
be told apart at a glance on a phone, and becomes neutral (`--auto`); red is kept for failed, expired and offline;
`--muted` darkened to #5f636b; a text colour `--ok-fg` #12733f for green pills (F16); display size 24 px.

### States in the mockup

Bad day, normal day, all clear (empty); live, loading, offline and stale, read error, assistant off; approvals
locked; expired approval; light and dark. Mockup controls sit in a folded bar at the top and can be hidden with
`?chrome=0`; every state is a URL (`?day=bad|normal|clear&state=live|loading|stale|error|askoff&lock=open|locked&theme=system|light|dark`).

## 8. Before and after

Phone, from the start page. "Before" is the planned UI (section 4). "After" was played by script in the mockup.

| Job | Before | After | Note |
|---|---|---|---|
| J1 answer a question | 3 taps | 2 (top item) or 3 | the top item is open |
| J1 merge | 4 taps (+ unlock) | 2 (+ unlock) | one sheet |
| J2 approve | 2 taps; no clock, no push, no task title, vanishes | 2 taps; countdown, task number and title, effect, who asked; expired stays | the gain is finding it in time |
| J3 glance | 0 taps; Running 1.5 screens down; count mixes kinds | 0 taps; headline and four numbers on the first screen; count is only yours | Inbox on the bad day: 2021 px against 3174 px |
| J4 too long | 1 tap, then dead end | 0 to 1 tap to the cause, 2 taps to decide | needs a daemon rule |
| J5 pause blocks | 4 to 5 taps, not surfaced | 1 tap, with "6 tasks wait · 21 h" | |
| J5 green PR | pill word | Work, Stuck: one sentence and who acts | 2 taps |
| J6 push to merge | 2 to 3 taps (+ unlock); approvals not pushed | 2 (+ unlock), lands on the open item | |
| J7 mockup | no path | 3 taps (open, choose, send) | |
| J8 add a task | 2 taps to the form | 1 tap ("+" on every page) | |
| J9 reorder | 3 taps | 3 taps | level |
| J10 pick a change | 4 taps | 3 taps; "did it help" 1 tap, kept | |
| J11 what fanin did | 1 to 3 taps over four views | 1 tap | |
| J12 cost today | 0 taps and a long scroll | 1 tap | one tap worse |
| Views | 16 | 4 + System | |

Checks on the mockup: 222 page renders for the pictures and 5033 page loads with 1625 clicks in the click-through (320, 412 and 1440 px; light and dark; every route and state) with no
sideways scroll, no console error and no external request; every visible button and link clicked once, sheets
included; axe (WCAG 2 A and AA, best practice) clean on 14 routes in both themes; no target under 44 px on the
phone.

## 9. Second look at the target, as a harsh reviewer

Found and fixed:
- Work, Stuck repeated the Inbox list: the overlap this review criticises. Now it lists only what is not the
  owner's, with one pointer to the Inbox.
- An expired approval counted as "waiting". It is shown, not counted.
- "9 moving" counted tasks that wait for the owner. Moving now means a worker or a check is on it.
- The four glance numbers wrapped to two rows at 412 px. They are one row down to 320 px.
- Footer links and small buttons were under 44 px. Fixed.
- The green pill failed contrast (4.37:1). Fixed with a darker text colour.
- Heading levels skipped. Fixed.
- Approvals did not show the task title and the full effect (owner note). Each now has Action, Task, Effect and
  Asked by, and the closed card shows number, title and effect in one line.

Still weak, and said openly:
- On 320 px the open top item fills the screen; the second item starts below the fold.
- Inbox on a bad day, Work and Report are each about two phone screens long (2021, 2074 and 1897 px at 412 px).
  Each is ordered so that the first screen holds the answer; none fits on one screen.
- The desktop task page is one column; a second column for facts would use the width better.
- Ask is canned in the mockup; the quota and fallback behaviour follows the assistant concept and is only sketched.
- J12 is one tap worse and J9 is level.

Decided against:
- A chat as the home page (direction C).
- A separate "Approvals" tab: one more place to forget. They lead the Inbox.
- Approving with one tap from the list: too easy to hit by accident on a phone.
- A longer expiry than 15 minutes: the push and the visible clock fix the cause.
- The six count tiles and the insight strip: replaced by one sentence and four numbers.
- The desktop pipeline graph with drawn dependency edges: replaced by the board; a dependency is the sentence
  "waits for <task>". The graph was the densest view and answered no ranked job better.
- A fifth tab, a "⋯" menu, swipe gestures, a device frame around the mockup.
- Heatmaps and percentile tables on the phone.
- A Learning view and a Digest view of their own.

## 10. Contradictions between the mockups, resolved

| Contradiction | Resolution |
|---|---|
| Five different tab bars (Hosts, Decisions, Stats or Ask as the last tab) | Inbox, Work, Report, Ask |
| Gear versus "⋯" for Settings | Gear opens System; no "⋯" |
| `#task-x` versus `#task/x`; `#run/x` versus `#operator/x` | Slash routes; a rescue is an entry of `#report/log` and of its task |
| Decisions as a nav entry versus UI-R19 | No entry; "Everything decided" under Report |
| Digest uses "Confirm" and "Accept all", which no longer exist | Read-only list with "Change this…" |
| Mockup approval: two or three buttons | Approve, Request changes (with a note), Reject |
| "Ask me" / "Asks you" / "asks you" | Policy "Ask me first"; state "waits for you" |
| "slots" in mockups versus "workers" in the projects spec | workers |
| Ready for go: in Gate & merge or in the band (D28) | In the Inbox; in Work it carries "waits for you" |
| New task: a form (spec) or a link to the Queue (base frame) | A form at `#new`, "+" in the header |
| Stop line exists only in the base frame | Kept under Work, Next; needs fanin-1058 |
| Stats: section tabs or one long list; "Cost" versus "Tokens" per merge | Six numbers on Report, one list at `#report/numbers`, cost in USD |
| Cancel text claims a pull request is closed when there is none | The daemon sends the effect lines |
| Learning mockup shows parts the loop concept lists as not built | Only "Changes, and whether they helped" |
| "Live view" in More actions or first button | "Watch it work" beside the note and stop actions of a working task |
| Paused task: an owner state (task view) or "Being fixed" (ui.md) | Yours when only you can resume it; otherwise under "fanin is handling it" |

## 11. Build order

Approved with the target (decision 6). Each slice is a chain of tasks that are each at most 8 files and 400 changed
lines, the daemon part before the UI part, each useful alone. A whole-file deletion does not count toward the 400
lines: the removal tasks (N5f, N5g, N8h, N8i, N8j) delete views the target replaced and say so in their text. The
model is the cheapest that fits [project-guidelines](../../project-guidelines.md) section 6; everything that touches
the confirmation or the approval code is opus. The task texts are queued by the owner; this file lists them.

| # | Slice | Tasks (model) | Helps at once with |
|---|---|---|---|
| N1 | Approval card: action, task, title, effect, who asked, a countdown that ticks | N1 (sonnet) | F2, F3; J2 |
| N2 | A confirmation records who asked; a push at once and 5 minutes before the end; an expired one stays 24 hours with "Ask again and approve…" (N2f follows the sheet of N6) | N2a (opus), N2b (opus), N2c (opus), N2d (opus), N2e (opus), N2f (opus) | F2; J2, J6 |
| N3 | Typed links on questions and tasks, with a button | N3a (sonnet), N3b (sonnet) | F4; J7 |
| N4 | Daemon: `snapshot.inbox` with actor, "why it is yours" and cost; what fanin handles is a list of its own | N4a (opus), N4b (opus) | F1, F6; J1, J3 |
| N5 | Inbox: the list, the actions, "Decided recently", start page and badge; Now and the review pass are removed; pushes open the item | N5a (sonnet), N5b (sonnet), N5c (sonnet), N5d (sonnet), N5e (sonnet), N5f (opus), N5g (opus), N5h (sonnet) | J1, J2, J3, J6 |
| N6 | One sheet for merge and cancel (N6a, the words of a confirmation, is queued before N4 because the Inbox uses them); no press-again button | N6a (opus), N6b (opus), N6c (opus), N6d (opus) | F9; J1 |
| N7 | Word pass: web UI, daemon sentences, push texts | N7a (haiku), N7b (haiku), N7c (sonnet), N7d (haiku) | F8 |
| N8 | Work: Now, Stuck, Next, the project page; Pipeline, Projects and Queue redirect and are removed | N8a (sonnet), N8b (sonnet), N8c (sonnet), N8d (sonnet), N8e (sonnet), N8f (sonnet), N8g (sonnet), N8h (opus), N8i (opus), N8j (opus) | J3, J5, J9 |
| N9 | Long runs: usual time, the flag, the question, stop and note | N9a (sonnet), N9b (sonnet), N9d (opus), N9c (opus), N9e (sonnet), N9f (sonnet), N9g (sonnet) | F7; J4 |
| N10 | Report: six numbers, all numbers, "Everything decided" with "Change this…", the changes list | N10a (sonnet), N10b (sonnet), N10c (sonnet), N10d (sonnet), N10e (sonnet) | J10, J11 |
| N11 | System behind the gear: hosts, deploy, look; no "⋯" menu | N11 (sonnet) | F10 |
| N12 (done) | The assistant's spec and concept take over the target in their slices: file names, routes, the Inbox item per thread (docs; the placement notes came with this target). The tab itself is the assistant's UI slice | N12 (sonnet) | F11 |
| N13 | States: offline banner with actions off, read error, skeletons, unknown route; every route in the check lists | N13a (sonnet), N13b (sonnet), N13c (haiku) | F14 |
| N14 | The step bar of the built task page on the phone | N14 (sonnet) | F15 |

Queue order: N1, N14, N2a to N2e, N6a, N3, N4, N5, N6b to N6d, N2f, N7, N8, N9, N10, N11, N13. N1, N3a, N5c, N9a, N12 and N14
depend on nothing new and can start at once.

Open tasks whose text changed with the target (each has a new full text):

| Task | Was | Is |
|---|---|---|
| fanin-1141 | Bottlenecks view at `#stats/bottlenecks` | "What would make it faster" on Report and `#report/causes` |
| fanin-1201 | Digest note linking to `#digest/<date>` | Daily summary note linking to `#report?date=<date>`, in the target words |
| fanin-1202 | Settings view, header gear, Away pill, lane chip | Settings under System, the Away pill, the policy as a sentence on the project page |
| fanin-1203 | Reason chips, the limit item, fanin's decisions in the Decisions view | "Why it is yours" from the class, the limit as an Inbox item, fanin's decisions in `#report/log` |
| fanin-1204 | Digest view | "What happened without you" on Report |
| fanin-1213 | Learn facts printed for a Learning card | The same facts as fields for "Changes, and whether they helped" |
| fanin-1054 | Agent chip on pipeline cards, inspector, review, Now | The agent in a task's Details, in a Work row and on Hosts |
| fanin-1059 | Stop marker in the Queue view | The stop line in Work, Next, with a sheet instead of a press-again button |
| fanin-1156 | A Stats card "time by gate phase" | "Time in checks, by step" on `#report/causes` |
| fanin-1159 | Explore panel beside the verify views | The section "Exploration" on the project page |

fanin-1177 (the Bottlenecks link in the head of Stats) has no place in the target and should be cancelled by the
owner. The other open tasks that touch the web UI or feed a view (27) keep their text.

Requirement IDs (`UT-<n>` daemon, `UI-T<n>` render) with their slices:
[ui.md](../../spec/ui.md#requirements-of-the-target).

## 12. Decisions of the owner (2026-12-22)

Nothing is open. The owner approved the target and these six decisions:

1. Four places, Inbox, Work, Report, Ask; the gear opens System. The Inbox is the start page on phone and desktop;
   the pipeline becomes a board under Work (D38, D39).
2. Ask is the fourth tab, not a fifth, and never the only way to an answer or an action (D42).
3. A merge and a cancel can be confirmed from the web with one confirmation sheet. The approval code stays and is
   remembered for 8 hours per device. A request made by someone else (an assistant, the autopilot, an agent) stays
   an entry of its own with its clock (D41).
4. An approval request pushes at once and again 5 minutes before it expires. It is valid for 15 minutes; an expired
   one stays visible for 24 hours with "Ask again" (D40).
5. The new plain words of section 7, including "rescue" for an operator run and "workers" for slots (D43).
6. The build order of section 11 and its effect on the open tasks.

The decisions are recorded as D38 to D47 in [design-concept](../../design-concept.md#9-decisions-in-this-concept) and as rules in
[ui.md](../../spec/ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built).

## 13. Settled after the review (2026-12-22)

The review of this target left these points open. They are settled here by recommendation and change none of the six
decisions; the rules are in the linked documents.

| Point | Decision | Why |
|---|---|---|
| Proposals of the assistant | Acted on in the thread, on the card. The Inbox shows one item per thread with open proposals; it is not counted, not pushed and last. Only go and cancel create an approval request ([rule](../../spec/ui.md#proposals-of-the-assistant-in-the-inbox)) | a proposal is a draft nothing waits for; a badge that counts drafts is not trusted |
| Closing the one sheet | Denies only a request this very sheet created; the answer of the request says so with `created` ([approvals](../../spec/ui.md#approvals-d40-d41)) | looking at someone else's request must not decide it |
| Approval pushes while away | Sent, the first and the reminder ([notify](../../spec/notify.md#target-approvals-and-inbox-links-approved-2026-12-22-not-built)) | an approval expires after 15 minutes |
| Text of the push | One definition, in [notify](../../spec/notify.md#target-approvals-and-inbox-links-approved-2026-12-22-not-built) | two documents had two texts |
| Tasks that are held, or whose question or approval is open | No item of kind "stuck" ([inbox data](../../spec/ui.md#inbox-data-snapshotinbox)) | the same thing would be listed twice, or a planned wait shown as a defect |
| Display size | 24 px on every device, defined once in the [type scale](../../design-concept.md#type) | three documents had three sizes |
