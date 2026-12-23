# Planned and done: the burnup of Report

Draft of 2026-12-23 for the owner's approval. It extends the approved Report (docs/dev/mockups/report/, rounds one to
four). Mockup: mockup.html, the complete Report page with the new part. All names and figures are invented.
BU1 appends "Section 22" to the report concept and applies the changes of the earlier sections.

## Changes in the earlier sections

- Section 10, "Nine groups": Speed gains the figure "Open tasks" after "Merged pull requests" (not judged).
- Section 12: nothing of today's page moves or goes; the plan is new.
- Section 17, "The seven charts": Development opens with the card "Planned and done" across both columns. The charts,
  their order and the project row stay as approved. The closed group shows its finding as the first headline.
- Section 19: one read more, GET /api/v1/stats/plan, beside /stats/development.
- Section 21: rule 7 gains the reserved lines of the new card (22.6). Rule 8 gains: folds open and close as an
  accordion (owner rule of 2026-12-23, fanin-1538).
- The figure page of "Merged pull requests" links to the page of the plan. Health, "Recorded since", gains the row
  "Where a task came from". The folds ("Values as a table", "How this is counted") show a small triangle that turns.
- Every other view, figure, control and word is unchanged.

## Section 22. Planned and done

### 22.1 The questions and where they are answered

| Question | Answer on the page |
| --- | --- |
| How much is done against everything planned, how far apart? | the two lines and the gap; reading fields "Planned in total", "Done", "Open" |
| What was added, dropped, finished; does the plan grow faster than it is worked off? | the title in words; the ledger of the chosen range |
| How much is open, is it falling? | "Open now" with "was"; the view "Open only"; the tile in Speed |
| When is today's plan done? | the look ahead: a range with its basis, or words without a date |
| What makes the plan grow? | one sentence on the card; "Where the new work comes from" and "By project" on the page |

### 22.2 Definitions

| Id | Rule |
| --- | --- |
| BU-1 | **Done**: a task merged, or finished without a pull request. It counts at the moment of its merge, else of its end. |
| BU-2 | **Added**: a task was created. A replacement of a canceled or failed task is no new work and adds nothing. |
| BU-3 | **Dropped**: a task was canceled and nothing took its place. |
| BU-4 | **Open**: everything else, also backlog, paused, waiting for the owner, and failed until it is canceled or replaced. |
| BU-5 | **Planned in total** (other tools: scope) = open where the chart starts + added - dropped. |
| BU-6 | **open = planned in total - done**, and change of open = added - dropped - finished, at every moment. |
| BU-7 | **Replaced tasks** are one item from the first creation to the last end. A replacement takes over one task only: the earliest created of those that name it, in the same project, and not one created after the replacement. The others were folded into it and count as dropped. |
| BU-8 | A retry, a second run, a reopened task changes nothing. |
| BU-9 | A task without a creation time is in the opening figure, never in "added". |
| BU-10 | One task counts as one, whatever its size. No size is estimated. |

A supersede link that is set later corrects the past: the two tasks become one item from then on, so an older day can
show one task less. That is right (they were one piece of work) and is said in the spec.

The proof is check/plan-rule.js: seven written cases and 200 random histories, at every event time.

### 22.3 The chart

- **One form**: a burnup. Planned in total as steps, done as a line, the hatched gap is what is open. A burndown alone
  hides why the list does not get shorter: it cannot tell slow work from new work. A chart of added and finished per day
  would repeat "merged per day" and answer "how far apart" for nobody. Those numbers are in the reading and the table.
- The switch "Open only" gives the burndown reading of the same data. It is a view of the same chart, no second one.
- **Start of the line**: the first step of the shown span (section 18). Differences and the gap do not depend on where
  the count starts, and a chart from the first day of data would press years of finished work into the scale.
- **Today's plan as a fixed line**: the plan as it was at the start of the chosen range is the dashed line. What lies
  above it was added since.
- It is the approved chart: same span and steps, range band, compared frame, event marks, reading line shared with all
  charts, table. Compare stands in the ledger as "was <n>": a second pair of rising lines cannot be read.

### 22.4 The finding and the look ahead

- The title is one of: grows faster, finished faster, as fast as (a difference of at most 2 tasks or 5 %), a big batch on
  one day, nothing finished, nothing planned, not recorded.
- The look ahead always starts now, whatever range is chosen. Basis: the last four complete weeks. Early end: open
  divided by the finishing pace (nothing new goes first). Late end: open divided by the pace minus what comes in.
- **No date, in words**, when at least as much comes in as is finished; when fewer than 20 tasks were finished or fewer
  than 14 days are recorded; when nothing was finished in the last 7 days. Beyond 90 days it says "more than three
  months". Open tasks of a paused project are left out and named.
- The plan is not judged: no target, no green or red. A growing plan can be exactly what the owner wants.

### 22.5 Where new work comes from

First match wins: **fix** (the task is in the fix lane), **follow-up fanin queued** (a follow-up of a review, a learning
task, the upkeep of a verify skill), **planned by you** (everything else: queued by the owner or with the owner's key,
which the orchestrator agent uses too). Tasks archived before BU2 have no origin and are shown as "Origin not recorded".

### 22.6 Where it lives

- Report, Development: the first card. Title, question with "?", ledger, look ahead, switch, chart, reading, legend,
  table, one sentence on the origin, link to the page.
- Its own page #report/m/open: how it is counted, origin, by project, the tasks open longest, what to do.
- Small forms: the tile "Open tasks" in Speed; the first headline of the closed Development group on the phone.
- Address: bu=open for the view "Open only"; the rest is the page's query.
- Reserved lines: title three below 700 px and two above; look ahead five and three. The chart has the same place in the
  card for every range, project and case.
- Folds move as an accordion: height, 200 ms, both ways, the used head keeps its place, a second tap turns it round,
  reduced motion shows the final state at once. The "?" bubble is an overlay, not a fold: it lies over the page.

### 22.7 States

| State | What is shown |
| --- | --- |
| loading | the card at its final height as a skeleton |
| offline | the last numbers, under the page's banner |
| error | "Not readable right now." with "Try again" at the same height; the other charts stay |
| range before recording | the part before is hatched "not recorded before <day>"; a range wholly before shows dashes |
| recording began inside the range | counted from the first recorded day; the dashed line starts there |
| old events deleted | no effect: creation and end are kept with the task and its tombstone, not read from events |
| paused project | counted as open, left out of the look ahead and named there |
| big batch in one day | the title names the day and the number, the step carries a label |
| nothing finished | the title says so, no date |
| empty project | "nothing is planned"; with nothing else in the range the page's own empty state |

### 22.8 Data

Everything exists. Creation, state, replacement and end are in tasks and task_tombstones; the merge time is in
task_facts. Tombstones are never deleted, so the plan reaches back to the first task and the daily rollup of fanin-1340
does not need to carry it. A read-only check on a real store gave: the identity holds exactly; no creation time is
missing; reading all rows takes a small fraction of a second. Two findings shaped the rules: the oldest canceled tasks
have no state event, so their facts say "open" and the state of the row must decide; and several tasks folded into one,
and replacements older than what they replace, do occur (BU-7).

The one thing missing is the origin of archived tasks: labels and the fix-lane mark go with the task. BU2 adds one
column to the tombstone. Every day before it is merged loses the origin of the tasks archived that day.

### 22.9 API

GET /api/v1/stats/plan, parameters as /stats/development. Its answer (text of BU6): range, span, compare, recorded_from,
origin_recorded_from, points[], window, compared, projects[], finding, forecast, oldest[], open_total, events[]. The
server sends kinds and numbers, the page writes the words. An own route and not a part of /stats/development, because
that task is full, is read by other pages, and one failing must leave the other standing.

### 22.10 Requirement ids

| Ids | Subject | Slice |
| --- | --- | --- |
| BU-1 to BU-10 | the definitions above | BU3 |
| SF-88 | origin of a task, kept when archived | BU2 |
| SF-89 | items, windows and series of the plan | BU3 |
| SF-90 | the read of live and archived tasks | BU4 |
| SF-91 | finding and look ahead | BU5 |
| SF-92 | the route | BU6 |
| UI-T63 | the chart kind | BU7 |
| UI-T64 | the card on Report | BU8 |
| UI-T65 | the page, the tile, the Health row | BU9 |

### 22.11 Decisions

1. Burnup with a switch to "Open only", not two charts.
2. The count starts where the chart starts; the plan at the start of the range is the dashed line.
3. Finished without a pull request counts as done.
4. Backlog, paused and failed tasks are open.
5. A replacement continues one task; tasks folded into it are dropped.
6. A range of days for the end, from the last four weeks; words when a date would not be honest.
7. The plan is not judged and changes no verdict.
8. Compare stands as "was <n>" in the ledger, not as lines.
9. First card of Development; the approved charts follow unchanged.
10. Tasks are counted, not their size.
11. Origin from now on; older archived tasks stay "not recorded".

### 22.12 Open points

- A large and a small task weigh the same. If the lines mislead, a second reading by size class is possible later.
- The four-week basis is short after a change of pace; the sentence names it so that the reader can judge.
- "Planned by you" holds everything queued with the owner's key, also by an agent.

### 22.13 Self-check

Seen on the pictures and changed: the scale left half the chart empty; the label of the open tasks ran through the dashed
line and, on a 360 px phone, into the label of a batch; "added at once" claimed more than a day's sum can know; with
nothing finished the look ahead still promised days of work; the dashed line ran through the part that was not recorded;
the cards of the own page touched and had two widths; the list of old tasks gave reasons no source has. Kept on purpose:
a blank line under a one-line title, the price of a chart that never moves.
