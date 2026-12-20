# Stats v2: design concept

Status: proposal, not approved. Nothing is built on it until the owner approves the mockup. Mockup:
[`index.html`](index.html) (one self-contained file, no external requests, invented data). Builds on the
[design concept](../../design-concept.md), the [UI spec](../../spec/ui.md) "Stats" (UI-R20, UI-R21, UI-R24) and the
[stats facts](../../spec/stats.md). Reference for the patterns: the Statistics page of honeycomb
(`src/components/StatisticsPage.vue`, spec STATS-001, ADR 0039 in that repository).

How to read the mockup: the grey bar on top is not part of the design. It switches layout (desktop, phone frame),
theme, the loading, empty and error states, and "Show data sources", which prints under each card the route that
serves it today or what is missing. Range, project and section are in the URL hash
(`#view=cost&range=30d&project=fanin`). Every underlined number and every KPI tile opens the tasks behind it.

## Today's view, rendered

Rendered from the fixture daemon (`renderfixture`, `#stats?range=30d`) at 1280 and 390 px, light and dark.

- It answers "how are the numbers now": six KPI cards, then ten cards of single values and bars by project.
- No number shows how it moved. The API has `series` and a `change` per measure; the view uses neither. A status
  says "worse than before" without saying by how much.
- Where the time goes is not shown. Flow has three percentiles; the queued, running, gating and owner-wait seconds
  that the facts hold never reach the page.
- Cost is tokens by model. Cost by project is served by the API and not drawn; what a failed task cost, what the
  tokens were and what a cold cache cost are not known.
- The Health card lists measure ids (`return_slot_wait_p50 0%`), which reads as an error and is not actionable.
- The Arbiter and Compare cards are empty most of the time and take two of ten slots.
- On a phone the page is 3100 px of equal cards; the fourth KPI row sits under the tab bar at first paint.
- The drill-down lists task, project, value and a samples column that is always 1. It does not say why a task was slow.

## What the owner wants to learn

One section per question. The page reads top to bottom as: is it fine, where is it not, which tasks.

| Section | Question | Answers it with |
|---|---|---|
| Overview | Is the system doing its job, and is it getting better? | six KPI tiles with change and trend, one trend chart, one line per section |
| Time | Where does the time of a merged PR go? | stages as shares (queued, running, gating by CI and review, waiting for you, waiting to merge), by project, queue reasons |
| Quality | How often is work right the first time? | first review ready, red CI and its causes, runs, review rounds, nudges |
| Autonomy | How much runs without me, and what pulls me in? | zero-touch, what a merged PR needed, questions by class, my answer time, interventions, worker decisions |
| Cost | What does a merged PR cost, and what is waste? | USD and tokens per merged PR, by project and model, token classes, unmerged work, cache losses, measured budgets |
| Capacity | Are the slots the limit? | slot use per host, weekday and hour heatmap, what holds the slots, slot waits |

## Honeycomb patterns

| Pattern in honeycomb's Statistics | In fanin |
|---|---|
| Overview first: four KPI tiles, value plus a muted note "+x % on the n days before" | Carried over. Six tiles; the note is the summary's `change`, in the same words. A sparkline and the target are added. |
| A muted secondary line of small counts joined by " · " | Carried over under the tiles: runs, tasks without a merge, questions, interventions, red CI runs. |
| One bar chart whose bucket follows the period (day, week, month), two series, a legend, labels thinned | Carried over as the one trend component of every section: hour, day or week buckets, stacked by project for counts and sums. A measure switch replaces the fixed two series. |
| Period chips, four of them, one default | Carried over: 24h, 7d, 30d, 90d, default 7d. Unlike honeycomb the choice is in the URL (UI-R20 keeps that). |
| Per-group breakdown as rows: name, bar, value (library progress per root) | Carried over for project, model, host, cause, kind and class. |
| A 100% stacked bar with its shares as a sentence (picked, rejected, unflagged) | Carried over three times: time by stage, what a merged PR needed, what the tokens were. |
| Calendar heatmap in four shades | Carried over as weekday by hour slot use. The question is "when are the slots full", not "on which days was I active". |
| Footnote on what the numbers cover ("Counted since …", caveats) | Carried over: replaces the Health card. Coverage below 100% moves next to the number it limits. |
| One failed part leaves the rest of the page standing | Carried over: the compare card and each drill-down fail on their own (already so today). |
| Hand-drawn HTML and CSS charts, theme variables only, no library | Carried over; it is also what ADR 0009 and the CSP ask for. Bar sizes go through the CSSOM. |
| Empty state that names the next step | Kept as it is today ("No finished work in this range", "Show 30 days, all projects"). |
| Drill-down to the items behind a number | Honeycomb has none: its daily counters cannot tell which photos (ADR 0039). fanin has the event log and UI-R21; the drill-down is kept and extended, and a bar of a trend opens the tasks of its bucket. |
| Year in review, streaks, "busiest day", active time | Not carried over. They reward a person's habit; fanin's numbers steer a system. The weekly `fanin stats report` covers the look back. |
| Progress towards a finite whole (library decided) | Not carried over. fanin's work has no end; targets and the service level expectation take that place. |
| No filter at all | Not carried over. The project filter stays. |
| Period lost on reload | Not carried over. |

## The page

- **URL.** `#stats?view=<section>&range=<r>&project=<name>`; `view` defaults to `overview`. The drill-down stays
  `#stats/<measure>?…` and gains `bucket=`. 1h, 12h and 2d stay valid in the URL and leave the switch.
- **Controls.** Range (segmented), project (segmented on the desktop, a select on phone and tablet, so the row does
  not scroll), section (segmented, sticky under the header, scrolls sideways on a phone).
- **KPI tile.** Label, value, change against the window before, sparkline with the target as a dashed line, target
  and status. Order as today; the fifth tile leads with USD and keeps the tokens beside it. The whole tile is the
  drill link; Slot utilisation opens Capacity.
- **Trend.** One component. A bar is a button; picking one fills the readout line under the chart (bucket, value,
  "Show the tasks"), so nothing is hover-only and a 10 px bar on a phone needs no 44 px target of its own. Change
  markers are diamonds on the axis and a text line under the chart. A bucket without a sample is a dash, not a zero.
- **Where to look** (overview). One row per section with two or three numbers and a button that opens the section.
  The values come from the API; the page ranks nothing itself (P2).
- **Drill-down.** As UI-R21 (drawer from 1100 px, a page below), plus the bucket in the sub line and per row the
  time by stage as a small bar, runs, nudges and "asked you", so the list explains itself. Built as `<dialog>`
  (design concept D14).
- **Compare.** Unchanged (UI-R24), folded at the end of the overview until opened.
- **States.** Loading, empty and error as today. A section whose data needs a newer fanind than the one running
  shows its cards with "Not counted yet" and the cause, never zeros.
- **Phone.** Tiles in two columns, cards in one, the trend at full width. The longest section is about 2000 px
  instead of 3100. No tab for Stats (unchanged); "← Now" stays. *Changed by the owner on 2026-12-20 (design concept D27, D24): Stats is a tab on phone and tablet, and the back link gives way to the page header and the up bar.*
- **Capacity and the project filter.** Slots belong to hosts. With a project chosen the section says so in one line.

### New tokens and components

To add to the design concept in the PR that first uses them:

- `--chart-1` to `--chart-4`: a ramp of the accent for series that are neither a project nor a state (models,
  token classes). Projects keep the project palette, stages the state colours; amber stays "waits for you".
- `--heat-0` to `--heat-4`: the heatmap shades, also from the accent.
- Components: **Sparkline** (decorative, `aria-hidden`; the change line carries the meaning), **Trend chart**,
  **Share bar** (always with its legend and numbers), **Heatmap** (one `role="img"` with the busiest cell in its
  name and as a sentence below).

## Measures and their source

"Has" names the measure in `GET /api/v1/stats/summary`, `series`, `breakdown` or `tasks`. "Needs" is a follow-up.

| Section | Measure | Has | Needs |
|---|---|---|---|
| Overview | Merged PRs, cycle time p50, first review ready, zero-touch, tokens and USD per merged PR, slot utilisation | `merged`, `cycle_time_p50`, `first_review_ready_ratio`, `zero_touch_ratio`, `tokens_per_merge` (`usd_eq`), `slot_utilisation`, each with `target`, `status`, `change` | |
| Overview | Sparkline per tile | `series` per measure | the six series in `stats/view`, so the page stays one read |
| Overview | Trend stacked by project | `series?project=` per project | `series` with `by=project` in one read |
| Overview | Change markers | `series.markers` | |
| Overview | Range 90d | | `90d` in the routes, weekly buckets |
| Time | Lead and cycle time, PR open time, slot wait after the gate, service level | `lead_time_p50`, `cycle_time_p50/p85`, `pr_open_time_p50`, `return_slot_wait_p50`, `sle` | |
| Time | Queued, and why | `queued_wait`, `by=kind` | |
| Time | Running, gating, waiting for you, per stage mean, p50, p85, by project | facts `working_seconds`, `gating_seconds`, `owner_wait_seconds` | measures `working_time`, `gating_time`, `owner_wait` |
| Time | Gating split into CI and review; waiting to merge | | new facts per task from the gate events |
| Quality | First review ready, red CI, red CI by project, runs per merged PR | `first_review_ready_ratio`, `ci_red_ratio` (`by=project`), `runs_per_merge` | |
| Quality | Why CI was red | taxonomy stored with `ci_runs` | `ci_red_ratio` with `by=cause` |
| Quality | Nudges per merged PR, by kind | `conflict_nudges_per_merge` only | `nudges_per_merge`, `by=kind` |
| Quality | Runs a merged PR needed, review rounds | | `merged` with `by=runs`, `by=review_rounds` |
| Autonomy | Zero-touch, questions, interventions by kind, arbiter agreement | `zero_touch_ratio`, `real_questions`, `owner_interventions` (`by=kind`), `arbiter_agreement` | |
| Autonomy | What a merged PR needed | | `merged` with `by=touch` |
| Autonomy | Questions by class | | `real_questions` with `by=class` |
| Autonomy | Your answer time | fact `owner_wait_seconds` | `owner_wait_p50`, `owner_wait_p85` |
| Autonomy | Worker decisions recorded and overturned | | `decisions_recorded`, `decisions_overturned` |
| Cost | Tokens, USD, per merged PR, by project, by model | `tokens`, `tokens_per_merge` (`by=project`, `by=model`) | |
| Cost | Cost of work that did not merge | | `tokens_unmerged` |
| Cost | What the tokens were (input, cache write, cache read, output) | the ledger's four counts | `tokens` with `by=class` |
| Cost | Runs that lost the prompt cache while waiting, their cost, where they waited | | run facts `cache_lost`, `cache_lost_tokens`, the wait kind; measures and `by=wait` |
| Cost | Measured token budgets per project, shape and model | `run_facts` tokens | shape on `run_facts`; route `stats/budgets` with n, p50, p85 and the configured budget |
| Capacity | Slot use per host, peak workers, slots held by class, slot waits | `slot_utilisation` and `peak_workers` (`by=host`), `slot_occupancy` (`by=class`), `return_slot_wait_p50`, `queued_wait` (`by=kind`) | |
| Capacity | Weekday and hour heatmap | `slot_hourly` (90 days) | hourly slot use over more than 2 d |
| Capacity | Hosts out of reach | `slot_hourly.unreachable_seconds` (always 0) | the reachability probe, then `unreachable_share` |
| Drill-down | Tasks behind a number, of one bucket | `tasks?metric=&bucket=` | per row: seconds by stage, runs, nudges, questions |
| Footnote | Counted since, up to date, gaps, coverage | `health` | |

## Implementation tasks

In order; each is one PR with its scenarios and tests. A UI task starts only when the tasks it reads from are merged.
Sonnet takes a task whose shape is fixed by this concept, the mockup and an existing pattern in the code; opus takes
one that defines a measure, derives facts from the event log or restructures the view.

| # | Task | Model | Why this model |
|---|---|---|---|
| 1 | API: `stats/view` carries the six KPI series; ranges gain `90d` with weekly buckets | sonnet | one formula exists (`model.Compute`); a wider window and one more field |
| 2 | UI: the v2 shell. Sections in the URL, range set and default, project select on the phone, KPI tile with change and sparkline, footnote instead of the Health card, today's cards moved into their sections, new tokens and components in the design concept | opus | restructures `stats.js`, touches UI-R20, R21 and R24 and their browser tests, sets the patterns every later UI task copies |
| 3 | UI: trend chart with measure switch, markers and bucket drill-down | sonnet | routes exist; the component is drawn in the mockup |
| 4 | API: `series` with `by=project` in one read; UI: stacked trend | sonnet | a group-by over an existing read |
| 5 | Stats: measures `working_time`, `gating_time`, `owner_wait` (mean, p50, p85, by project) | sonnet | the facts exist; rows in the measure table |
| 6 | Facts: gating split into CI and review seconds, time waiting to merge (facts version bump, rebuild, legacy events) | opus | new derivation from gate events, with the legacy parser and a rebuild |
| 7 | UI: Time section | sonnet | reads 5 and 6; shapes exist after 2 and 3 |
| 8 | Stats: `nudges_per_merge` by kind, red CI by cause, merged by runs and by review rounds | sonnet | counts over stored facts and `ci_runs` |
| 9 | UI: Quality section | sonnet | as 7 |
| 10 | Stats: merged by touch, questions by class, `decisions_recorded` and `decisions_overturned` | sonnet | counts over events that carry typed attributes |
| 11 | UI: Autonomy section (the Arbiter card folds into it) | sonnet | as 7 |
| 12 | Stats: tokens by class, `tokens_unmerged` | sonnet | sums over the ledger and `task_facts` |
| 13 | Stats: measured token budgets per project, shape and model (the queued task): shape on `run_facts`, route `stats/budgets`, minimum sample, the configured budget beside the measured p85 | opus | defines what a budget is measured against and when a group has too little data; feeds a config decision |
| 14 | Stats: runs that lost the prompt cache while waiting (the queued task): detect it per run from the ledger and the run's waits, book the re-written tokens, break down by where it waited | opus | a new fact with a definition to get right (cache lifetime, which wait counts, no double count across handovers) |
| 15 | UI: Cost section with budgets and cache losses | sonnet | reads 12 to 14 |
| 16 | Stats: hourly slot use over the range for the heatmap | sonnet | `slot_hourly` holds it; one route or a bucket parameter |
| 17 | UI: Capacity section with the heatmap | sonnet | as 7 |
| 18 | Drill-down v2: `tasks` rows carry seconds by stage, runs, nudges, questions; the drawer becomes `<dialog>` | sonnet | fields from `task_facts`; D14 is a known pattern |
| 19 | Render: `stats` joins `compare.txt` with this mockup beside the shot; `fanin stats report` gains the new measures | sonnet | mechanical |

Tasks 13 and 14 are the queued stats work. They do not wait for the UI: their numbers are useful in
`fanin stats breakdown` and the weekly report as soon as they merge, and task 15 draws them. The reachability
probe behind "Hosts out of reach" is not a stats task; the card stays out until the probe exists.

## Decisions in this concept

| Question | Decision | Why |
|---|---|---|
| One long page or sections? | Overview plus five sections, chosen in the URL | Three levels (overview, section, tasks) keep a phone screen short; each section is one PR |
| Which ranges? | 24h, 7d, 30d, 90d; default 7d | A trend needs samples; 24 h mostly reads "too little data". 7d is the API's default |
| Where does Health go? | A footnote, and coverage beside the number it limits | It is a caveat on the numbers, not a result |
| Lead the cost tile with tokens or USD? | USD, tokens beside it; the target stays in tokens | The owner compares cost across models; the budget is set in tokens |
| A chart library? | No | ADR 0009, CSP, and honeycomb shows the hand-drawn bars are enough |
| Colours of series | Project palette for projects, state colours for stages, a new accent ramp for the rest | A colour keeps one meaning (P3) |

## Open for the owner

- The mockup's numbers are invented. Whether a split is worth its card (review rounds, hosts out of reach) is best
  judged once task 2 shows real data; a card can be dropped without touching the others.
- Targets for the new measures (cost of unmerged work, cache losses, your answer time) are not proposed here.
