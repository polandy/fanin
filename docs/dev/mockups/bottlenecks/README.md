# Bottlenecks view: approved mockup

Placed by the [target of the whole web UI](../ui-target/concept.md) (approved 2026-12-22): the two top suggestions are the section "What would make it faster" of `#report` and the full ranking is `#report/causes` "Where the time went"; there is no page `#stats/bottlenecks` and no link in the head of Stats. Rules, preview, watch and undo hold as approved here. Where this text names another place, tab, menu or word, the target wins.

Status: approved by the owner on 2026-12-22 (round 3, with the [decisions](#decisions-of-the-owner-2026-12-22) below);
nothing is built. [`index.html`](index.html) is one self-contained file built from the tokens and components of the
[design concept](../../design-concept.md). The data is invented. The bar at the top and the messages after a click are mockup chrome; the same choices work in the URL:

- `?state=normal|empty|loading|missing|error|old`, `&size=full|tablet|phone`, `&theme=system|light|dark`, `&more=1`
- `&act=` puts one row into a state: `other`, `preview`, `applied`, `undone`, `helped`, `nochange`, `left`, `refused`,
  `offline`, `changed`, `second`, `answer`, `go`, `task`, `queued`, `open`. The buttons lead through the same states.

The view answers three questions: what cost the most time in this range, what can I do about it, and did it help?

## Place

The view is `#stats/bottlenecks`, a page under Stats: breadcrumb `Stats / Bottlenecks` on the desktop, up bar "‹ Stats"
with the title on phone and tablet, Stats stays the current tab. The way in is one link "Bottlenecks" in the page head
of Stats. It uses the range and project controls of the
[Stats view](../../spec/ui.md#stats-get-apiv1stats-ui-r20-ui-r21).

## The ranking

- **A bottleneck** is one cause in one project for one group of tasks: "CI runs in quill", "PR limit reached in
  atlas, normal tasks".
- **Which tasks**: "normal tasks" start in the project's worker slots, "fix lane tasks" in the slots of the fix lane;
  "all tasks" when both were held up.
- **Time** is time on the clock: the minutes of the range in which the cause held up at least one task. Three tasks
  waiting through the same hour cost 1 h, not 3 h; how many waited stands in the line below the title. So no row
  exceeds the range and unlike causes compare. Rows overlap, so they do not add up, and the page says so.
- **Percent** is that time over the length of the range.
- **Order** is by time, longest first. Waits of 30 min or more are ranked, ten at most; five show at first. Every
  shorter wait is still in the cards below the list, where `#n` marks a ranked one.
- **Open now** ("1 open now") is a neutral chip on a wait that still runs. Amber stays with the Needs you counter and the
  confirmation card of a go; a past wait is never amber.

## Suggestions

Each row offers one to three suggestions. The recommended one is first, marked and open; "2 other suggestions" unfolds
the rest. Each says:

- **Change**: old value → new value.
- **Effect**: the time it can save at most, with the number it comes from. An effect fanin cannot compute reads "Unknown"
  with the reason. It is never estimated.
- **Risk**: what it costs or can break.

One button per suggestion opens the preview and ends with "…". Nothing is sent before the confirm. A row without a useful
action says "No suggestion" and why.

**Preview and confirm.** The preview replaces the suggestions inside the row; it is no dialog. It adds where the value is
stored, what happens right after, how to undo it and the `fanin` command that does the same. One filled button named
after the effect ("Set to 3") sends it. That a list row sends a command is an exception of the design concept for this
view only ([D37](../../design-concept.md#9-decisions-in-this-concept)). A task to queue shows its full text first;
"Edit first" opens it in the New task form. A question shows its options, and "Send: …" is the confirm. "Give the go…"
asks for the go as today and shows the [confirmation card](../../design-concept.md); Approve with the confirm token
stays the only way to merge.

**Leave as it is** folds the suggestions of that row for everybody who opens the view; the row stays in the ranking. They
come back when one of these is true:

1. The cause costs at least half as much time again as when the owner left it, and at least 30 min a day more. Both sides
   are the average per day over the last 7 days, so the selected range does not matter.
2. Another rule of the table below fires, for example because a question is open now.
3. The owner taps "Show suggestions".

An undo leaves the row in the same state, so fanin does not repeat the suggestion the owner just took back.

**Never offered**: a change that loosens a check, a gate, a guard, a coverage limit or a permission, and anything that
touches secrets. Setting `merge.policy` to `auto` is such a change, so the sentence of round 2 that proposed it is gone.
A cancel is not offered either. Every fix task says in its text that it must not remove or weaken a check.

**A past range** has no suggestions, because they are only made for now.

## The rule per cause

The daemon takes the first line whose condition holds, top to bottom inside a cause, as the recommended action; further
lines that hold follow in this order, three at most. No model is called. "+1" is always one step.

| Cause | Condition | Action | Effect shown |
|---|---|---|---|
| Every worker busy, normal tasks | the project has no lanes and is not serial; `max_parallel` + 1 is below `max_active_prs` and at most 16; the limit was not changed in the last 3 days | `max_parallel` +1 | the minutes in which exactly one ready task waited |
| | at least 2 ready tasks wait now | priority of the longest waiting one: high | unknown for the row; its wait so far |
| | a ready task has waited 2 h or more | start it now in the fix lane, past the limit | ends the wait of this task only |
| | the limit was changed in the last 3 days | `max_parallel` +1, last and not recommended | unknown: no numbers with the new limit yet |
| Every worker busy, fix lane tasks | always | none: `fix_lane_slots` is no owner setting | |
| PR limit reached | a green PR of the project waits for the go now | give the go | ends this wait now |
| | no lanes, not serial, `max_active_prs` + 1 at most 32 | `max_active_prs` +1 | the minutes in which exactly one ready task waited and a worker was free |
| Parked PRs at the limit | a parked task has an open question | answer it | ends this wait now |
| | a parked task is paused or failed and can be resumed | resume it, the oldest first | frees one place; the rest unknown |
| Lane busy | a waiting task's paths all lie in another lane, and that lane is free | move it to that lane | the task can start now; its wait so far |
| CI runs | the open fix task of this check is queued and not high | link it, priority high | the places it gains; the rest unknown |
| | one check finished last in at least half of 5 or more runs, at least 5 min after the next one | queue a fix task for this check | runs it finished last × minutes after the next check |
| Your answer | a question is open now | answer it, the oldest first | ends this wait now |
| Your go | a green PR waits now | give the go, the oldest first | ends this wait now |
| A failed run | a failed task can be resumed | resume it | ends this wait now |
| | a queued task waits only for failed or canceled tasks | release it | the task can start now |
| Review not ready, CI red, Conflict | the open fix or learn task of this cause is queued and not high | link it, priority high | the places it gains; the rest unknown |
| | learning is off, 3 or more fix rounds of the same red cause, not `infra` or `other` | queue a fix task for this cause | at most the time of this row |
| | learning is on, no open task | none: "fanin queues a fix task by itself from `learn.threshold` rounds on" with the count | |
| Review runs, catching up, merge turn, held | always | none | |
| Any | no line holds | none, with the sentence "No setting of fanin changes this." or the reason of the failed condition | |

- A fix round after a review shows the count only. The red cause key says `review` and nothing finer.
- The goal in a CI fix task is the larger of half of today's median and the time of the next check.
- "Minutes in which exactly one ready task waited" is the honest limit for +1: with two or more waiting, one more worker
  shortens the wait but does not end it.
- The Risk of `max_parallel` names the most workers the host has run at once (`peak_workers`). fanin has no load limit
  for a host: its slot count is only the sum of the projects' limits, so a "free slot" there proves nothing. The sentence
  of round 2 that used it is gone.

## What each action calls

| Action | Command | State |
|---|---|---|
| `max_parallel`, `max_active_prs`, and their undo | `PUT` and `DELETE /api/v1/projects/{p}/limits/{key}` with `if_value` | **needs a new API**: "Project limits as owner settings" of the assistant spec (PR #837, AS-71 to AS-75). Same routes, limits and words; no second way |
| priority, and its undo | `POST /api/v1/projects/{p}/queue/batch` with `revision`; the answer holds the undo | exists (OA-61) |
| start now in the fix lane | `POST /api/v1/tasks/{id}/expedite` with `now` and a reason | exists (OA-95) |
| move to a lane, and its undo | `POST /api/v1/tasks/{id}/lane` | exists (CH-66) |
| resume, release | `POST /api/v1/tasks/{id}/resume`, `/release` | exists (OA-11, OA-12) |
| answer | `POST /api/v1/tasks/{id}/answer` with `question_id` and `revision` | exists |
| go | `POST /api/v1/tasks/{id}/go`, then approve or deny the confirmation | exists (OA-68) |
| queue a fix task | `POST /api/v1/tasks/check`, then `POST /api/v1/tasks` with the id and label the suggestion carries | exists; the text and the label come from the new read |
| the ranking, the suggestions, watch and result | `GET /api/v1/stats/bottlenecks` | **needs a new API** |
| leave as it is, show again, keep | `PUT` and `DELETE /api/v1/stats/bottlenecks/{id}/mark` | **needs a new API** |

An action whose command is not built yet is not offered; the next line of the rule moves up.

## After the confirm

The watch is read from what fanind stores anyway (the event of the limit, the task or the answer), so a limit changed in
Settings or with the CLI is watched too.

| Action | The row says | The watch ends |
|---|---|---|
| a limit | "Applied, watching", who set it and when, the time per day before, when the result is due, Undo | after 3 days, with the result |
| a queued fix task | "Queued, watch starts at the merge", a link to the task | 3 days after its merge, with the result |
| priority, lane, start now, resume, release | "Applied, watching", Undo where the command has one | when the task starts |
| an answer, a go | "Done" | at once |

**Did it help?** The result compares the time per day of this cause in the 3 days before and after:

- "It helped": at least 25 % less. "It got worse": at least 25 % more. In between: "No clear change".
- Both sides need 5 started tasks, and neither may have more than twice the tasks of the other. Else the watch goes on,
  for 7 days at most, and then says "Cannot tell: too little work" or "Cannot tell: the amount of work changed".
- Releases and config changes of the same days (the change markers) stand beside it as "Also new", since they can be the
  reason too.
- "Undo" and "Keep 3" close the result. It goes by itself after 7 days.
- A cause that helped usually leaves the ranking. Its result then stands above the list under "Your changes", which is
  only there while it has something to show.

## Failure states

| What happened | The row says | What the owner can do |
|---|---|---|
| The command refused | "Refused." and the daemon's own sentence. "Nothing was changed." | Look again (a new read), Cancel |
| fanind does not answer | "Not confirmed.": it is unknown whether it was set. A notice on top, every acting button off | wait; the page reads the row again first and sends nothing by itself |
| The state changed since the view loaded | "Changed meanwhile." with the old and the new value. The tap changed nothing | go on from the new state, shown below the message |
| A second limit change on a watched cause | "Already watching." in the preview: the first watch would end without a result | Set it anyway, Cancel |

A repeated tap is harmless: a limit carries the value the page read, a queue change the queue revision, an answer the
question, and a fix task its fixed id, which fanind refuses a second time.

## The inputs

Each minute of one task counts for one cause only. "Exists" means fanind records the facts today; no API serves the
clock time of any input yet. The daemon builds the ranking, the suggestions and every sentence (P2); the browser
draws them.

| Input | What the number means | Source |
|---|---|---|
| Ready, but no worker | Time a project had a ready task and started none, by what stopped it, up to the first run of the task. A red PR that waits for a slot to go back to its worker is not in here: it is still being fixed and counts under Fix rounds. A task that waits for its predecessor is not ready; a project the owner paused does not count. | Exists: `queue_waiting` events (`slots_busy`, `active_pr`, `parked_ceiling`, `fix_lane`, …) between a task's creation and its first run |
| Time by gate phase | Time at least one PR was in the phase. "Being fixed" counts under Fix rounds; "Waits for your go" and "Nothing drives this" count under Needs you. | Exists: `gate_phase` events, each up to the next one |
| Needs you | Time a question was open, a green PR waited for the go, or a failed run waited for a decision | Exists: `question_asked` and `question_answered`, `gate_phase` `waits_go`, `task_state` |
| Fix rounds | Time a PR was being fixed, by what turned it red | Exists: `gate_phase` `being_fixed` with the `red_cause` of the `gate_verdict` before it |

The facts behind the sentences: worker and PR limits from the config, free slots of a host from `slot_spans` and
`capacity_changed`, the slowest check from `ci_runs`.

## States of the page

| State | What it shows |
|---|---|
| Ranked list | The top five, "Show 5 more", the four input cards |
| Nothing to report | A dashed box that names the 30 min limit and suggests a longer range; the cards keep the short waits |
| Loading | A skeleton in the shape of the list and the cards; only on a first read |
| One input missing | A notice says the ranking is incomplete and what it could hide; the other inputs are ranked, the card says "Missing" with the cause, never "none" |
| Error | The cause, Retry, and no numbers |
| Range in the past | A notice names the first day covered; no suggestions. The mockup leaves the cards out; the view keeps them |

Every target is at least 44 px high on phone and tablet, nothing scrolls sideways at 360 px, and nothing needs a hover.
After a tap the focus moves to the preview or the result of that row.

## Decisions of the owner, 2026-12-22

1. **Limits of the ranking.** 30 min and ten rows for every range.
2. **Rules.** One fixed rule per cause (the table above), and a neutral sentence when none fits.
3. **Review fix rounds.** The count only, no cause.
4. **Old ranges.** A notice names the first day covered; no stored spans.
5. **Night hours** count.
6. **Way in.** Only the link in Stats.
7. **Thresholds.** Watch 3 days, 25 % for a clear change, half as much time again to bring a left suggestion back.

No question is open.
