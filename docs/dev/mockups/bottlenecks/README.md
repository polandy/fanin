# Bottlenecks view: mockup for approval

Status: waits for the owner's approval; fanin-1141 builds the view only after it. [`index.html`](index.html) is one
self-contained file built from the tokens and components of the [design concept](../../design-concept.md). The data is
invented. The bar at the top (state, size, theme) and the messages after a click are mockup chrome; the same choices
work in the URL: `?state=normal|empty|loading|missing|error&size=full|tablet|phone&theme=system|light|dark`.

The view answers one question: what cost the most time in this range, and what would help?

## Place

The view is `#stats/bottlenecks`, a page under Stats: breadcrumb `Stats / Bottlenecks` on the desktop, up bar "‹ Stats"
on phone and tablet, Stats stays the current tab. It uses the range and project controls of the
[Stats view](../../spec/ui.md#stats-get-apiv1stats-ui-r20-ui-r21).

## The ranking

- **A bottleneck** is one cause in one project and lane: "CI runs in quill", "PR limit reached in atlas, normal lane".
- **Lane** is `normal lane` (the project's worker slots) or `fix lane`; "both lanes" when tasks of both were held up.
- **Time** is time on the clock: the minutes of the range in which the cause held up at least one task. Three tasks
  waiting through the same hour cost 1 h, not 3 h; how many waited stands in the line below the title. So no row
  exceeds the range and unlike causes compare. Rows overlap, so they do not add up, and the page says so.
- **Percent** is that time over the length of the range.
- **Order** is by time, longest first. Waits of 30 min or more are ranked, ten at most; five show at first. Every
  shorter wait is still in the cards below the list, where `#n` marks a ranked one.
- **What would help** is one sentence with the reason in numbers, and one link to the place where it is done. The list
  sends no command. When nothing is wrong it says so ("Nothing to change: …").
- **Amber** marks only what waits for the owner right now ("1 open now"), never a past wait.

## The inputs

Each minute of one task counts for one cause only. "Exists" means fanind records the facts today; no API serves the
clock time of any input yet, so fanin-1141 adds it and builds the ranking and its sentences in the daemon (P2).

| Input | What the number means | Source |
|---|---|---|
| Ready, but no worker | Time a lane had a ready task and started none, by what stopped it. A task that waits for its predecessor is not ready; a project the owner paused does not count. | Exists: `queue_waiting` events (`slots_busy`, `active_pr`, `parked_ceiling`, `fix_lane`, …) between a task's creation and its first run |
| Time by gate phase | Time at least one PR was in the phase. "Being fixed" counts under Fix rounds; "Waits for your go" and "Nothing drives this" count under Waits on you. | Exists: `gate_phase` events, each up to the next one |
| Waits on you | Time a question was open, a green PR waited for the go, or a failed run waited for a decision | Exists: `question_asked` and `question_answered`, `gate_phase` `waits_go`, `task_state` |
| Fix rounds | Time a PR was being fixed, by what turned it red | Exists: `gate_phase` `being_fixed` with the `red_cause` of the `gate_verdict` before it |

The facts behind the sentences: worker and PR limits from the config, free slots of a host from `slot_spans` and
`capacity_changed`, the slowest check from `ci_runs`.

## States

| State | What it shows |
|---|---|
| Ranked list | The top five, "Show 5 more", the four input cards |
| Nothing to report | A dashed box that names the 30 min limit and suggests a longer range; the cards keep the short waits |
| Loading | A skeleton in the shape of the list and the cards; only on a first read |
| One input missing | A notice says the ranking is incomplete and what it could hide; the other inputs are ranked, the card says "Missing" with the cause, never "none" |
| Error | The cause, Retry, and no numbers |

## Still open

1. **Limits.** Are 30 min and ten rows right for 7 and 30 days as well, or should the minimum grow with the range?
2. **Rules for the action.** fanin-1141 needs one fixed rule per cause that picks the sentence, and the neutral
   sentence for when no rule fits. The sentences here are examples.
3. **Cause of a review fix round.** The red cause key says only `review`. "4 of the 7 were for missing docs" needs a
   finer key; without it the sentence names the count alone.
4. **Old ranges.** Events are pruned, so a long range needs stored spans or a notice that names the first day covered.
5. **Night hours.** A question asked at 23:00 costs the whole night. Should Waits on you leave out quiet hours?
6. **Way in.** Whether Now or Pipeline also shows the top bottleneck as one line.
