# fanin Report: the statistics, fourth round

Date: 2026-12-22. This replaces the first-round concept. Its review of the built Stats page, its inventory and its
validation of the numbers stand and are repeated here unchanged (sections 3 to 7). Its answer, a short Report with
four figures and a list called "All numbers", was not approved. The owner's words: "Somehow it now has far fewer
metrics. The time range selection has got worse." This round keeps every figure and control of today's page, adds
the ones the API serves but the page hides, corrects the misleading ones, and makes the range control stronger than
today's. Mockup: `index.html` beside this file. The pictures this text names (`shots/...`, `*.png`) were part of the
review and are not in the repository; the mockup shows every state they show.

## 0. Round four: nothing moves while reading

One defect from the owner, on an iPad mini in portrait: "When I move the point in time in a chart, the whole page
jumps because the labels change. The page must be stable and not jump." Reproduced, measured, fixed and proven by
a test; section 21 has the numbers and the rule. Everything else of round three is unchanged. The round-three
text below is kept as it was, except the parts of section 17 that described the reading line as running text.

## 0a. Round three: charts that show the development

The owner on round two: "I still miss meaningful charts that give me a feeling for how things develop." Nothing else was criticised, so the figures, tiles, blocks, the range bar and the four decisions of round two
are unchanged. What is new:

- A section **Development** directly under the verdict and the four key figures, open by default on the phone and
  at the desk: six large charts, one row of project charts on a shared scale, and the list of events.
- Every chart shows more past than the chosen range, with the range tinted, the period compared with as a quiet
  dotted line, the target as a dashed line, a smoothed trend over the single days, and the events on the time axis.
- The title of every chart is its finding in words and leads to the figure page with one tap.
- One finger (or the pointer, or the arrow keys) reads the same day in all charts at once; every chart has its
  values as a table.
- The figure page of every figure has the same chart in place of the bar chart of round two; the groups Autonomy,
  Quality and Capacity each gained one chart over time.

Sections 17 to 20 describe it: the charts and why each has its form (17), the time span and step rule (18), the data
behind it and what is missing (19), the added build slices and the self-check (20). Sections 1 to 16 are round two,
unchanged except where a sentence says "round three".

## 1. What changed since round one

| | Round one | Round two |
|---|---|---|
| Figures on Report | 4 key figures; 19 more behind "All numbers"; cost, routing, hosts left on the old Stats page; arbiter, lessons, compare and health cards removed | 4 key figures and 32 figure tiles in nine groups on the one page, each with status, trend and a small chart, plus 38 blocks (tables, bars, charts). Nothing of today's page is behind a second page |
| Hidden figures the API serves | named, mostly as "guard figures" in a list | on the page: merged without anyone stepping in, touches by kind and by cause, who stepped in, causes of red checks, workers held by kind of work, wait by cause, pull request open time, wait for a worker, conflicts, cache loss, change and series on every figure |
| Range | two buttons: 7 days, 30 days | a bar that stays at the top while scrolling: earlier and later period, six presets (Today, Yesterday, 7, 30, 90 days, All), three more in the panel (24 hours, This month, Last month), calendar and typed From/To, compare with the period before or a chosen one, projects; all of it in the URL |
| Today | not offered | offered; numbers so far against the same hours of yesterday; no verdict |
| Compare | fixed: the 7 days before | on by default against the period before (same weekdays, same time of day), a chosen period, or off |
| A figure not recorded for the whole range | one line on a "trust" page | a mark on the figure ("since 2 Nov"), a notice under the title, a table under Health |
| The verdict and four key figures | the page | the summary on top of the page |
| From a figure to reasons and tasks | for the four key figures | for every figure: one tap |

Kept from round one because the evidence has not changed: the four corrected key figures and their definitions, the
verdict rule, the corrections (per push instead of per check run, queue time in the speed figure, one cost per
merge, one count of stepping in), medians beside means, small samples not judged.

## 2. Verdict

1. The owner is right. Round one answered "is it good" and threw away "show me everything". A statistics page for the
   person who runs the tool has to do both: a verdict in one sentence, and under it every number with its trend, dense
   and grouped. Removing figures because they were mislabelled was the wrong cure; the cure is a right label and a
   corrected twin beside it.
2. The built range control is better than round one's and has real gaps: no step to the period before, no "yesterday",
   no comparison with another period, it scrolls away, and the phone hides five of eight presets behind "More". Round
   two keeps every part of it (list in section 8) and closes the gaps.
3. The numbers themselves are unchanged from round one: the arithmetic of the daemon is right, three headline figures
   mislead on real data, and no figure says since when it is recorded. Those fixes come first in the build and help
   on today's page on the day they merge.

## 3. Who reads it, and what "works well" means

One owner, several projects, mostly on a phone for a few minutes. He delegates: a worker does the task, fanin drives
it to a merge, an orchestrator agent queues and repairs. fanin works well when a queued task becomes a correct merge
**without anybody stepping in, at the first attempt, soon, and at a bearable price**. That gives four dimensions. The
task brief named the same four; they were challenged as follows.

- Throughput (merged per day) is not one of them. It follows what the owner queues. The API flags a week with fewer
  merges as "regressed" (red) although less was queued. It is the base of every other figure and is shown as that.
- Utilisation (workers busy) is a cause, not a result. It belongs to "what would make it faster".
- Autonomy must count every actor who is not fanin. In the reviewed installation nearly all owner events carry the
  owner key and only a few a named person, and the owner key acts around the clock. So "the owner" in the figures is
  mostly the orchestrator. That is the right thing to count for delegation, but the page must say so, and the split is
  worth having.

## 4. Inventory

B = built on the Stats page, A = served by the API but not on the page, S = specified, P = planned in an open task or
a slice of the UI target. Marks: **missing** (specified, not on the page), **twice** (planned in two places),
**clash** (two definitions under one name), **nobody** (needed, planned nowhere).

| Figure or chart | Built | Specified | Planned | Mark |
|---|---|---|---|---|
| Merged PRs (count, by project) | B headline, Throughput | stats.md | N10a, N10b, N8g (Inbox glance) | twice: three places show "merged" |
| Cycle time p50, p85 (first start to merge) | B headline, Flow | stats.md, target 45 min / 2 h | N10a "Usual time to merge", N10b | clash: called "start to merge", the owner waits from queue to merge |
| Lead time p50 (created to merge) | B Flow | stats.md | - | - |
| Service level (share within p85 target) | B Flow | stats.md | - | - |
| First review ready | B headline, Quality | stats.md, target 60 % | N10a, N10b | - |
| Zero-touch merges | B headline, Autonomy | stats.md, target 40 % | N10a, N10b as "Merged without you" | **clash** with touch-free (section 4, V4) |
| Touch-free merges, owner touches by kind and cause | A, CLI line | stats.md SF-59 to SF-61 | - | **missing** on the page |
| Owner interventions (events, by kind) | A | stats.md, owner.md | - | **missing**; third name for nearly the same thing |
| Real owner questions, runs per merge | B Autonomy | stats.md | - | - |
| Questions fanin answered itself, refusals, owner wait by class | - | autopilot.md | fanin-1205; N10b row "auto_answers" | - |
| "Times fanin had to rescue itself" (operator_runs) | - | ui target | N10b row | **nobody** serves it |
| Tokens, tokens per merged PR (mean), by model | B headline, Tokens | stats.md, target 1.5M | N10a "Cost per merge" from its usd_eq | **clash**: three costs per merge (V2, V8) |
| Tokens per PR: median, p90 per project and model; sonnet candidates | B Tokens | stats.md SF-48 to SF-50 | fanin-1143 uses it | - |
| Routing by worker model and size class | B Routing | stats.md SF-62 | fanin-1143, fanin-1124 (per ladder level) | - |
| Cost: paid, API equivalent, value factor, trend, limits, by project, model, kind, top 10 tasks, prices | B Cost section (13 blocks) | stats.md SF-56 to SF-58 | - | empty when no prices are configured (V2) |
| Slot utilisation, by host; peak workers | B headline, Utilisation | stats.md, target 35 to 80 % | fanin-1172 (fix), N10a "Workers busy" | wrong when runs are stored without a host (V3) |
| Slot occupancy by class, return-slot wait, PR open time, queued wait by kind, conflict nudges | A | stats.md | fanin-1218 reads the same events | **missing** on the page |
| Red CI on PRs (share of check runs), by project | B Quality | stats.md, target 10 % | - | misleads (V5) |
| Red causes (gate verdicts by cause) | A | stats.md, prompt.md RC-6 | learn loop (fanin-1206 ff.) | **missing** on the page |
| Arbiter rulings, answered, agreed, agreement | B Arbiter | stats.md | - | hardly any sample: vanity today |
| Health: watermark, version, gaps, 30-day coverage | B Health | stats.md | - | does not flag V2, V3, V6 |
| Status per figure (on target, missed, worse, too little data) | B dot and word | stats.md M08 | N10a, N10b (on target / missed only) | trend dropped in the target |
| Change against the window before | A (`change`), page shows it only in the compare card | stats.md M08 | - | **missing**: no trend on any figure |
| Series per figure (trend chart) | A (`/stats/series`), page never calls it | stats.md | - | **missing** |
| Change markers and before/after compare | B Compare card | stats.md M12 | fanin-1213 (learn marker), fanin-1219 (watch) | twice: compare card and the "did it help" watch |
| Learning card (learn tasks, verdict) | B, empty until a learn task exists | learn.md, LR | N10d, fanin-1206 to 1213 | - |
| Lessons memory card | B | stats.md RC-14 | fanin-1210 | not a statistic; belongs to the project page |
| Cache loss while waiting | CLI report only | stats.md SF-45 to SF-47 | - | **missing** on the page (fine: detail) |
| Time by gate phase | task page only | observability.md | fanin-998 (Stats section), fanin-1156 (Stats card), target causes row | **twice** (three places) |
| Bottleneck ranking, suggestions, watch | - | bottlenecks README (approved) | fanin-1218, 1219, 1141 | - |
| Daily digest counts | - | autopilot.md | fanin-1200, 1201, 1204 | twice with Report's "What happened without you" (resolved by the target) |
| Six numbers on Report, nine on #report/numbers | - | ui target | N10a, N10b | twice with #stats, which stays |
| A verdict (good / mixed / bad) | - | - | - | **nobody** |
| Who stepped in: person or orchestrator | - | - | - | **nobody** |
| Share of merges that are repairs; time main was red; pushes with a red check; work cancelled after it ran | - | - | - | **nobody** |
| Time from ready to merged (planned waiting taken out) | - | - | - | **nobody** |
| Since when each figure is recorded | - | - | - | **nobody** (V6) |
| Key figures kept longer than 400 days | rollup keeps finished, zero-touch, nudges, questions, red gates, tokens, slots | stats.md M06 | database hygiene (in work) | **nobody** keeps first review, touches or durations |

Counts on the built page (fixture, 412 px): 27 headings, 196 numbers, 905 words, 7,935 px high (8.7 screens of
915 px; 8,424 px at 320 px), 40 controls of which 22 are under 44 px high. Desktop 1280 px: 3,446 px (4.3 screens).

## 5. Validation

The figures of the built page were recomputed for one window of seven days from a copy of the database of the
reviewed installation and compared with the API's answers for the same window (`from` and `to`). The measured values
of that installation are not published here: this repository is public. Where a finding needs a number to be
understood, the number is an invented example and is marked as such.

### Recomputed against the API

`W` stands for the window as two instants in nanoseconds (`f`, `t`).

```sql
-- core counts
select outcome, count(*) n, sum(zero_touch) zt, sum(owner_touches=0) touch_free, sum(owner_touches) touches,
       sum(runs) runs, sum(billable_tokens) tok, sum(first_review='ready') ready, sum(first_review!='') reviewed
from task_facts, W where finished_at>w.f and finished_at<=w.t group by 1;
-- percentiles, nearest rank
with m as (select (finished_at-first_started_at)/1e9 cyc, (finished_at-created_at)/1e9 lead, billable_tokens bt
           from task_facts, W where finished_at>w.f and finished_at<=w.t and outcome='merged'),
r as (select *, row_number() over (order by cyc) rc, row_number() over (order by lead) rl,
             row_number() over (order by bt) rb, count(*) over () n from m)
select (select cyc from r where rc=(n*50+99)/100), (select cyc from r where rc=(n*85+99)/100),
       (select lead from r where rl=(n*50+99)/100), (select bt from r where rb=(n*50+99)/100) from r limit 1;
-- ledger
select count(*), sum(input_tokens+1.25*cache_creation_tokens+0.1*cache_read_tokens+5*output_tokens),
       sum(usd_eq is null) from token_usage, W where at>w.f and at<=w.t;
```

| Figure | Own query against the API |
|---|---|
| Merged | equal |
| Cycle time p50 / p85 | equal |
| Lead time p50 | equal |
| First review ready | equal |
| Zero-touch | equal |
| Touch-free | equal |
| Runs per merge | equal |
| Tokens per merge (mean) | equal; the median is about half the mean |
| Tokens in the window | one ledger row apart, see V9 |

The arithmetic of the daemon is right. What follows is about what the figures mean.

### Findings from the data

**V1. No figure says what the cut-off hides.** Besides the merged tasks, a noticeable number of tasks were cancelled,
part of them after work had started, and others ended "done" without a merge; together they took a visible share of
the spend. Every headline figure is computed over the merged ones only. A week in which half the work is thrown away
looks the same.

**V2. Cost in USD does not exist without configured prices.** With an empty price list and no subscription entry,
nearly every ledger row is unpriced, `api_usd` is 0 and every `usd_eq` in the summary is null. The whole Cost section
(13 blocks) and the target's "Cost per merge" in USD are then empty or zero. The fixture has prices, so no render
shows it. Health lists "unpriced tokens" as one gap line several screens down.
`select model, count(*), sum(usd_eq is null) from token_usage, W where at>w.f and at<=w.t group by 1;`

**V3. Workers busy shows zero, "target missed", with full coverage.** Known as fanin-1172 (runs are stored without a
host). `slot_occupancy` (the slots held on average) is right and unused. One of six headline cards can be wrong for
weeks while the page says "coverage 100 %".

**V4. "Merged without you" is the wrong figure.** Zero-touch means: merged with no nudge by fanin, no real question
and exactly one run. It does not look at what the owner did. Touch-free means: merged with no owner touch.
`select project, count(*), sum(zero_touch), sum(owner_touches=0), sum(zero_touch=1 and owner_touches>0),
sum(zero_touch=0 and owner_touches=0) from task_facts, W where ... and outcome='merged' group by 1;`
In the reviewed window more than a third of the merges were classified differently by the two figures: some count as
zero-touch although the owner key acted on them, more merged untouched but are not zero-touch. The target labels
zero-touch "Merged without you" (N10a, N10b); touch-free, the figure built for exactly this, is on no page.

**V5. Red CI per check run hides red pushes.** The ratio is red check runs over all check runs. One push starts many
checks, so one red check is diluted that many times. Invented example: 100 pushes with 18 checks each, 20 of them
with one red check, give 1.1 % red check runs and 20 % red pushes.
`select conclusion, count(*) runs, count(distinct head_id) heads from ci_runs, W where finished_at>w.f and
finished_at<=w.t group by 1;` With the figure per check run the target of 10 % can hardly be missed.

**V6. Longer windows mix times with and without recording.** Owner interventions, review verdicts, task edits and
gate phases began to be recorded on different days. The days before show 100 % untouched and almost no first review.
So a 30-day touch-free value comes out far higher than the 7-day value, and the API reports coverage 1 for it. No
figure knows since when it is recorded.

**V7. "Today" compares the morning with last night.** The previous window is the same length directly before
(`Window.Previous`). Invented example: at 14:00 "today" is 00:00 to 14:00 and is compared with yesterday 10:00 to
24:00; the page then shows "worse than before" on a handful of merges. The target's Report opens on "Today".

**V8. Means where the reader expects "usual".** Tokens per merge is a mean, about twice the median, and has the
target; queued wait is a mean several times the median. And there are three costs per merge: the mean of the merged
tasks' tokens (headline), all spend over merges (cost route), and the paid share.

**V9. A past window is not stable.** A worker's ledger row grows in place and counts in the hour of its last booking;
between the database copy and the API read one row left the window. Small, but "last week" can change after it ended.

**V10. Cycle time measures a small part of what the owner waits.** From creation to merge, by far the largest part
of the time is queued; working, checks and waiting for the owner are small beside it. The headline cycle time is
first start to merge. Queued time has causes of two kinds: an earlier task first and a paused project are the owner's
plan; another open pull request, busy workers and stopped merges are fanin's capacity. With planned waiting taken
out, the usual time from ready to merged is several times the headline cycle time, and the slowest 15 % take far
longer still.

**V11. A good part of the merges are repairs.** Fixes of a red main, of reds outside the diff, other fix tasks,
follow-ups and maintenance. Some merged tasks are replacements of a cancelled one whose time and runs are not
counted. Throughput counts all of them as output.

**V12. Status words without a rule behind them.** A figure without a target shows "on target" (`ok`). A cycle time
that improved a lot shows only "target missed". Merged fell and is red although fewer tasks were queued.
A change for the better is never shown.

**V13. The touch rule misses two actors.** A touch is an event whose actor is exactly `owner`. An action in the
web UI by a signed-in person (actor is the user name) and a confirmed cancel (`owner-confirm`) are not counted.
Today that is rare; with the Inbox as the main place for decisions it becomes the normal case.

**V14. Small samples.** One project had a single merge in the window. The arbiter card rests on one ruling. The
compare card offers far more markers than anyone can pick from (mostly releases). The Learning card is empty (no
learn task yet).

## 6. The owner's questions, ranked, walked through

Phone 412 px from the start page (built: Now; target and proposal: Inbox), desktop from the same page. "Target" is
the approved mockup of PR #860 with the slices N10a to N10e and fanin-1141. Taps were counted on the rendered pages;
the proposal column was played by script.

| # | Question | Built: taps, screens to scroll, found? | Approved target | Round one (measured) |
|---|---|---|---|---|
| 1 | Does it work well right now? | 2 taps ("More", "All stats"); six cards to combine by hand, six terms to know; **no verdict** | 1 tap; four counts, no target; **no verdict** | 1 tap, first screen, one sentence |
| 2 | Better or worse than before? | **not on the page** (only "worse than before" past 20 %; better never) | **not there** (on target / missed only) | 1 tap, first screen, on every figure |
| 3 | How often did somebody have to step in, and for what? | 2 taps + 3.3 screens: a figure that counts something else; reasons **not there** | 1 tap + 1.5 screens: same figure, mislabelled; reasons **not there** | 1 tap: figure and largest reason; 2 taps: all reasons |
| 4 | Which tasks are behind a bad number, and can I act? | 3 taps: ids without titles, "Samples 1" per row, **no action** | 4 taps (Report, All numbers, row, task): same list | 3 taps to the task with what happened, 4 to an action |
| 5 | How long from queue to merge, and where does the time go? | 2 taps + 1.2 screens: start-to-merge only; causes **not there** | 2 taps to "Where the time went" (needs fanin-1218) | 1 tap: figure; 2 taps: causes |
| 6 | Is the work right the first time? How much is repair? | 2 taps: first review yes; repairs and red main **not there** | 1 tap + 1.5 screens; repairs **not there** | 1 tap; repairs and red main 2 taps |
| 7 | What does a merge cost, and why? | 2 taps + 4 screens; **empty when no prices are configured** | 1 tap; **empty when no prices are configured** | 1 tap; reasons 2 taps; tokens when no price is set |
| 8 | Which project runs badly? | 2 taps per project and figure, compare from memory; **not answered** | "all projects" only; **not there** | 2 taps, each against the target, small ones not judged |
| 9 | What should I change, and did my last change help? | 2 taps + 8 screens: compare card with a very long list of markers; **not answered** | 1 tap + 0.5 screens; apply in 3 taps; helped: on the page | same (kept from the target): 3 taps; helped: 1 tap + 1.5 screens |
| 10 | Can I trust the numbers? | 2 taps + 3.7 screens: Health, which misses V2, V3, V6 | **not there** (3 taps + 3.7 screens in #stats) | 1 tap: "counted up to"; 2 taps: what is solid, limited, missing |

Answered: built 2 of 10 (4 and 6, both partly), target 4 of 10 (5, 6 partly, 7 on fixture data, 9), proposal 10 of
10. Screens of the page on the phone: built 8.7, target about 2.1 (1,897 px), proposal 2.2 (2,039 px).

The last column is round one's proposal. The same questions through round two are in section 13.

## 7. Findings

Severity: critical = the page states something false or the owner decides on it wrongly; high = a ranked question has
no answer; medium = slower or confusing; low = polish.

| # | Sev. | Finding | Evidence | Cause |
|---|---|---|---|---|
| F1 | critical | Three headline numbers are wrong or mislabelled on real data: workers busy at zero, cost empty, "merged without you". | V2, V3, V4 | The page trusts every served value; fixtures have prices and hosts, a real installation may have neither. |
| F2 | critical | No verdict. Six cards, each with its own dot, and nothing that combines them. | shot `built-stats-412-7d-first.png` | The page lists measures; nobody defined what "good" is. |
| F3 | high | No trend. The API serves `change` and a series for every figure; the page uses neither. Improvement is invisible. | V12; `stats.js` reads `change` only in the compare card and never calls `/stats/series` | Trend was specified as a status word, not as a number. |
| F4 | high | From a bad figure there is no way to its cause. The drill-down is a list of task ids worst first, with "Samples 1" in every row and no title. | shot `built-drill-412.png` | The drill-down was built for checking the sum, not for acting. |
| F5 | high | Figures that flatter: red CI per check run (far below the share of red pushes), cycle time without the queue (a small part of the wait), tokens per merge as a mean with a target at the mean, merged counted with its repairs, cancelled work invisible. | V1, V5, V8, V10, V11 | Each figure is correct by its own definition and was never read against the question. |
| F6 | high | A longer period is silently wrong where recording began inside it; "today" is judged against last night. | V6, V7 | Coverage counts rows, not the time since a kind of event exists. |
| F7 | high | Projects cannot be compared. One count per project (merged), everything else needs the filter twice per project. | walk 8 | The filter was the only tool. |
| F8 | medium | Too much: 27 sections, 196 numbers. Thirteen cost blocks, four arbiter numbers on one sample, routing tables, lessons memory text. | counts in section 3 | Every measure the API serves got a card. |
| F9 | medium | Jargon in every label: cycle time p50, p85, zero-touch, slot utilisation, first review ready, service level, arbiter, API equivalent, lead time, billable tokens. | first screen | Labels are the code's names. (The target's words fix most; "Merged without you" is the exception.) |
| F10 | medium | Status is a 10 px dot plus a grey word; the top border colour is the only strong signal. "On target" is shown where no target exists. | V12; shot | One status style for four meanings. |
| F11 | medium | The range head prints two full timestamps with seconds; the default range is 24 hours, too short for any ratio. | shot; V7 | - |
| F12 | medium | Three names for stepping in (owner touches, owner interventions, real questions), each with a different count, and three costs per merge. | V4, V8 | Measures were added per task, never merged. |
| F13 | medium | The approved Report's first screen is the digest (four counts). The six numbers with targets start 1.5 screens down, without trend, for all projects only. | shot `target-report-412.png`; N10a "out of scope: per-project numbers" | The digest came first in time (autopilot concept) and kept the top place. |
| F14 | medium | "Did it help" exists three times: compare card with markers, the bottleneck watch, the learn verdict. | section 3 | Three concepts, one question. |
| F15 | low | 22 of 40 controls on the phone page are under 44 px high. | measured | Card links are text links. |
| F16 | low | Key figures other than counts are lost after 400 days; only finished, zero-touch, nudges, questions, red gates and tokens are rolled up. | `stats_rollup.go` | The rollup predates the newer measures. |

## 8. What the built range control offers, from the code

Read from `internal/api/web/statsrange.js`, `statsfilter.js`, `stats.js`, `stats.css` and `internal/api/stats_params.go` at 33f01e63.

| Part | Built today |
|---|---|
| Presets, 700 px and wider | eight chips in one row: Today, 24h, 7d, 30d, This month, Last month, 90d, All; then Custom |
| Presets, phone | four buttons: 24h, 7d, 30d, More. "More" opens a bottom sheet with all eight presets and the calendar |
| Ranges the daemon knows but the page does not offer | 1h, 12h, 2d (URL only: `range=1h`) |
| Default | 24h (the last 24 hours, rolling) |
| Rolling and calendar | Today, 1h to 90d end now. This month, Last month, All and Custom are whole days in the browser's time zone, sent as from/to with `tz` |
| Custom range | calendar, two months side by side (one on the phone), earlier and later month; first tap is the first day, second tap the last; typed From and To (inclusive) as date fields; days before the first recorded day and after today are disabled; hint "Data since ... · days in your time zone · n days selected"; the button reads "Show 3 Nov – 20 Nov 2026"; Cancel; Escape closes; focus returns to the button that opened it |
| All | starts at the first recorded day the answer names (`data_from`), 400 days back before the first answer |
| Projects | one button with the project colours; a checklist with "All projects" and each project with its tokens in the range; a tick applies at once; from All a tick picks that project alone; the last ticked project stays; every project ticked is All again |
| URL | `#stats?range=7d&project=a&project=b` or `#stats?from=2026-11-03&to=2026-11-20`; a filter click replaces the history entry; anything unknown falls back to the default; the drill-down `#stats/<measure>?...` keeps the filter |
| Head line | "11/27/2026, 12:00:00 PM – 11/28/2026, 12:00:00 PM · all projects" |
| Clip note | "No tokens were recorded before <day>. The range counts from there." |
| Empty range | "No finished work in this range" with the button "Show 30 days, all projects" |
| Compare | none in the toolbar. A status word "worse than before" appears on a figure that moved more than 20 % against the window of the same length directly before; an improvement is never shown. Separately the card "Compare before and after a change": a change marker (newest first) and a window (1h, 12h, 24h, 2d, 7d, 30d, 90d), equal windows before and after, with the hours and the samples on each side; it uses the project filter only when exactly one project is ticked; its choice is not in the URL |
| Position | at the top of the page; it scrolls away (no `position: sticky` in stats.css). The page is 8.7 phone screens long |
| Step to another period | none. Looking at "the week before" means opening Custom and tapping two days |
| Yesterday | none |
| Reads | one read per filter, shown for 60 s before it is read again; loading skeleton; error card with Retry |

## 9. The new range bar

One bar under the page head of Report and of every figure page. It sticks to the top while scrolling (measured: its
top stays at 0 px after 2,500 px of scroll at 412 and 1280 px; a range change keeps the scroll position).

- **Earlier, later.** Two arrow buttons step by one period of the same length: 7 days to the 7 days before, a
  calendar month to the month before, today to yesterday. The label of each names where it goes ("Earlier period:
  9 – 15 Dec"). Later is off at now, earlier at the first recorded day. Two steps forward from two steps back are the
  preset again, and the URL says `range=7d`, not two dates.
- **Range button.** Shows the name and the days ("7 days · 16 – 22 Dec", "Today · until 14:02", "3 – 20 Nov ·
  18 days"). It opens the range panel: nine presets (Today, Yesterday, 24 hours, 7 days, 30 days, 90 days, This month,
  Last month, All), the calendar as built (two months from 700 px, one on the phone), typed From and To, the hint, the
  button that names the days, Cancel, Escape, focus back. Typing a From later than To moves To along instead of
  swapping the two.
- **Presets in reach.** Today, Yesterday, 7 days, 30 days, 90 days, All: in the bar from 1100 px, as two rows of three
  with full words directly under the title on the phone (today: 24h, 7d, 30d and "More").
- **Compare.** A button "vs 9 – 15 Dec" opens three choices: the period before (default), a period I choose (a date
  field for its first day; same length), nothing. It applies to every figure: each shows an arrow, the change and the
  old value ("↓ 16 points worse · was 49 %"). "The period before" for a range that ends now is the same days shifted
  by whole days and cut at the same time of day: today until 14:02 is compared with yesterday until 14:02, not with
  yesterday afternoon (finding V7). "All" has nothing before it and says so.
- **Projects.** As built (All, each project, a tick applies at once, the last one stays), with merged and tokens per
  project in the range. A tap on a project in any "by project" list sets the filter.
- **URL.** `#report?range=7d&cmp=prev|none|2026-10-05&project=a&project=b&open=speed,cost&marker=5&mwin=7d`;
  `from`/`to` for a free range; the URL-only ranges 1h, 12h and 2d still work; unknown values fall back to the
  default; a filter change replaces the history entry; a reload shows the same page. `#stats?...` redirects
  with its query. The open groups on the phone and the marker and window of "Before and after a change" are in the
  URL too (today the latter is lost on reload).
- **Every figure follows the range.** Measured in the mockup: 31 of 32 figure tiles change between 7 and 90 days
  and 31 of 32 with one project ticked (the one that stays is a maximum). Exceptions are said on the block: "Subscription limits now" (only a current
  reading exists), "Prices used", the lessons memory.
- **Recorded since.** A figure whose recording began inside the range counts from its first day and carries a mark
  "since 2 Nov"; the trend chart leaves the days before empty instead of drawing zeros; a notice under the title
  counts such figures and links to the table under Health. A range that ends before the first day shows "recorded
  since 2 Nov" instead of a number. A compare period before the first day shows "not recorded before 2 Nov" instead of
  a change.
- **Today.** Offered as a preset. The figures show the day so far, against yesterday until the same time; the day is
  hatched in every chart; the verdict card says "Today is not over: no verdict". With fewer than 20 merged tasks each
  figure says "too few to judge (10)" and shows its value.
- **Default.** 7 days (today: 24 hours). One day is too short for a ratio.
  Owner decision 2.

Not changed: the read (one per filter, 60 s), the time zone rule (calendar days in the browser's zone), the 400-day
reach of All.

## 10. The page

**Top.** Title, one line with the days, the projects, the compare period and "counted up to 14:02" (a link to
Health), the presets, notices. Then the verdict sentence and the four key figures, unchanged from round one in
definition and rule (section 11). They are the summary of the page, not the page.

**What would make it faster.** The approved block with its suggestions and actions, unchanged, directly under the
summary; on the phone open by default.

**Nine groups**, each a section with a jump mark (`#report/g/<group>`), the question it answers, and a pill
"2 of 3 targets missed" or "all 5 targets met":

| Group | Question | Figures (tiles) | Blocks |
|---|---|---|---|
| Autonomy | Can I leave it alone? | merged without anyone stepping in; times someone stepped in; questions that reached you; questions fanin answered itself; merged at the first run, without a reminder; runs per merged pull request; reminders fanin sent | why someone stepped in; what they did; who stepped in; when a second opinion was asked (arbiter) |
| Speed | How long do I wait? | from ready to merged; slowest 15 %; from queued to merged; from first start to merged; slowest 15 % from first start; merged within 2 h of the first start; merged pull requests; open tasks (not judged); a pull request was open for; waited to get a worker back; conflicts | where the time of a merged task went; merged per day; time in checks, by step |
| Quality | Is the work right the first time? | review passed first time; pushes with a red check; red check runs; merges that were repairs; main branch was red for; cancelled after work started | red pushes by project; why checks were red; what became of the tasks |
| Cost and tokens | What does a result cost? | cost per merged pull request; tokens per merged pull request; tokens; spent on cancelled work; tokens lost to an expired cache | paid against list price; cost per day by model with the paid line; by model; tokens by kind against their cost; by project; tokens per merged pull request (median, top 10 %); a smaller model would likely do; most expensive tasks; subscription limits now; prices used |
| Capacity | Are there enough workers? | workers busy; workers held on average; most workers at once; ready tasks waited for a free worker | busy by host; workers held by kind of work; why ready tasks waited |
| Learning | Did a change help? | | before and after a change (marker, window, table); changes, and whether they helped (approved); learn tasks; lessons memory |
| By project | Which project runs badly? | | every project against the targets (eight figures per project); merged, tokens, ready to merged by project |
| By model | Which model for which task? | | by worker model; by size class; share of tokens by model |
| Health | Can I trust these numbers? | | counted up to, facts version; what limits these numbers; recorded since; coverage |

**A figure tile** holds, top to bottom: the name in plain words; the value; the status as a sign and words ("✓ on
target", "✕ target at least 50 %", "too few to judge (10)", "not judged"); the change against the compare period as
arrow, size, the word better or worse, and the old value; the mark "since ..." where it applies; a row of up to eight
bars over the range with the target as a dashed line and the unfinished day hatched. Colour is never the only signal.
A share changes in points ("16 points"), everything else in per cent; a count is compared per merged task, so a
quieter week is not "better". A figure without a target is never "on target"; one that follows the owner's planning
(merged, from queued to merged, tokens) says "not judged".

**One tap from a figure**: the tile is a link to `#report/m/<figure>`: value, target, trend sentence, a bar per day
or week with the target line (a tap on a bar gives its number and its base), "How this is counted" (definition,
formula, the name on today's page, since when it is recorded, the minimum sample), the reasons as bars, the same
figure by project, the tasks behind it worst first with title and one sentence of what happened, and what to do. A
reason is a link to its tasks; a task is a link to the task page.

**Phone.** The groups are closed; each closed group shows its pill and two headline figures with value, target sign
and arrow, so the closed page is the dashboard at a glance: 3.1 screens at 412 px with the groups closed (today's
page: 8.7). "Open all" and each opened group are in the URL. Tables turn into labelled lists below 900 px. Every
control is at least 44 px high.

**Desktop.** All groups open, a section rail on the left that stays in view and shows each group's missed targets,
tiles five in a row, blocks three in a row: 8,900 px at 1280 px for everything (today's page: 3,446 px).

**States.** Loading (skeletons, the range bar usable), catching up (amber, "counted up to 13:20"), offline (the last
numbers, actions off), error (no number at all, "Try again"), empty range (the built text and "Show 30 days, all
projects"), too few tasks (values without judgement), no prices configured (cost in tokens, a notice in the Cost
group and a line under Health).
`index.html?week=good|mixed|bad|thin&state=live|loading|behind|offline|error|empty&theme=system|light|dark&chrome=0`.

## 11. The four key figures and the verdict

Unchanged from round one.

| | Merged without anyone stepping in | Review passed first time | From ready to merged | Cost per merged pull request |
|---|---|---|---|---|
| Question | Can I leave it alone? | Is the work right the first time? | How long do I wait? | What does a result cost? |
| Definition | Share of merged tasks with zero touches by anybody who is not fanin: the owner key, a signed-in person, a confirmed cancel. Planning (order, priority, start now) is no touch. | Share of merged tasks whose first review verdict is "ready", of those that had a review. | Median, and the value the slowest 15 % exceed, of: merged minus created minus planned waiting (earlier task first, project paused). | All cost booked in the period, also for work not merged, over the merged tasks of the period. In USD at list prices; in tokens when a model has no price. |
| Formula | `sum(touches = 0) / count(merged)` | `sum(first_review = 'ready') / sum(first_review != '')` | `median(finished_at - created_at - queued_by_kind[predecessor] - queued_by_kind[project_paused])` | `sum(ledger usd_eq) / count(merged)`; fallback `sum(billable tokens) / count(merged)` |
| Target (first value, to revisit after four weeks) | at least 50 % | at least 60 % (as today) | at most 4 h | at most 1.5M tokens or 4 USD (as today) |
| Direction | up | up | down | down |
| Needs | the touch rule to count every non-fanin actor (V13) | nothing new | nothing new: `queued_by_kind` holds it | prices configured; a health gap when they are not |
| Kept per day and project | merged, untouched merges, touches by reason, touches by actor kind (owner key, person) | reviewed, ready | merged, and the durations as counts in fixed classes (up to 15 min, 30 min, 1 h, 2 h, 4 h, 8 h, 1 d, 3 d, more) so medians can be rebuilt | tokens and USD by model, merged |
| Retention | per task 400 days (as today); per day unlimited | same | same | same; ledger rows 30 days raw as today |
| When it is bad | open the largest reason; a question kind that repeats goes to "Ask me first" in Settings or into the task text | read what the reviews found most; a finding that repeats belongs in the project rules (the learn loop does this) | "What would make it faster" ranks the causes and offers a change | check the largest cost reason: small tasks on the largest model, repeated runs, cancelled work |

### The verdict

One sentence, computed by the daemon from the four figures, no model:

- **Today is not over / less than a day: no verdict.** The range ends now and is shorter than a day.
- **Too few tasks to judge**: fewer than 20 merged tasks in the range (the existing `min_sample`). Numbers are
  shown, nothing is judged, nothing is coloured.
- **Working well**: every key figure on target and none worse than in the compare period.
- **Mixed**: exactly one misses its target, or all are on target and at least one got worse.
- **Not working well**: two or more miss their target.

"Worse" is a change of 5 % or more in the bad direction (the compare card's noise limit). The sentence names the
count, the largest reason behind the worst figure and its base: "Based on 106 merged tasks, compared with 9 – 15 Dec,
until 14:02 (138)." With compare off it judges targets only.

## 12. Completeness: today's page, and where each part is now

Nothing of today's page moves or goes; the plan (section 22) is new.

"Kept" means the same figure with the same definition. "Corrected twin" means the old figure stays visible under a
plain name and a corrected figure stands beside it. Groups are those of section 10; "tile" is a figure tile.

### Controls

| Today's Stats page | New Report | Note |
|---|---|---|
| Range chips Today, 24h, 7d, 30d, This month, Last month, 90d, All | bar: Today, Yesterday, 7 days, 30 days, 90 days, All; panel: all nine with 24 hours, This month, Last month | kept; three presets one tap deeper, Yesterday new |
| Phone: 24h, 7d, 30d, More | six presets under the title, the bar always in reach, the panel as a bottom sheet | improved |
| Ranges 1h, 12h, 2d by URL | still by URL | kept |
| Default 24h | default 7 days | **changed: owner decision 2** |
| Custom range: calendar, typed From/To, disabled days, hint, "Show ...", Cancel, Escape, focus back | the same in the range panel | kept |
| Projects button and checklist with tokens per project | the same, plus merged per project; a tap on a project row filters | kept, extended |
| URL: range or from/to, projects; replace on filter change; unknown falls back; drill-down keeps the filter | the same, plus compare, open groups, marker and window | kept, extended |
| Head line with two timestamps and the project set | days, "until 14:02", projects, compare period, "counted up to" | improved |
| Note "No tokens were recorded before ..." | notice for the range, mark on each figure, table under Health | kept, extended |
| Empty range card with "Show 30 days, all projects" | the same | kept |
| Loading skeleton; error card with Retry | the same ("Try again") | kept |
| One read per filter, 60 s | unchanged | kept |
| Status word "worse than before" (more than 20 %) | arrow, size and "better"/"worse" on every figure against the chosen compare period (from 5 %) | improved |
| Compare card: marker, window, hours on each side, table with samples, noise and "too few runs", project mix | Learning, "Before and after a change": the same, choice in the URL, "Add a marker now" | kept, extended |
| Drill-down per measure: tasks worst first with value, the sum line; hosts for utilisation | figure page: tasks with title and what happened, "8 of 106", reasons, by project, trend chart; hosts under Capacity | improved |
| Drill-down column "Samples" | removed | **open point O1**: it is 1 in every row |
| Drill-down as a drawer over the page on the desktop | a page on every width | **open point O5**: one layout to build and test; the drawer can stay if the owner prefers it |
| "← Now" on the phone | "‹ Report · <group>" on figure pages; Report is a main place | changed with the approved navigation |
| Phone block "Today" on Now (median cycle time, tokens) | the Inbox glance of the approved target; "Today" as a range here | outside this page |

### Figures, charts and tables of today's page (B)

| Today's Stats page | New Report | Note |
|---|---|---|
| Headline: Merged PRs | Speed, tile "Merged pull requests" with "Merged per day"; By project | kept; not judged; its figure page links to the page of the plan (section 22) |
| Headline: Cycle time p50, with p85 and target 45 min | Speed, tiles "From first start to merged" and "Slowest 15 % from first start" (targets 45 min, 2 h) | kept; corrected twin "From ready to merged" is the key figure |
| Headline: First review ready, reviewed PRs, target 60 % | key figure and Quality, tile "Review passed first time" | kept |
| Headline: Zero-touch merges, target 40 % | Autonomy, tile "Merged at the first run, without a reminder" | kept, renamed; corrected twin "Merged without anyone stepping in" is the key figure |
| Headline: Tokens per merged PR with USD, target 1.5M | Cost, tile "Tokens per merged pull request" | kept; corrected twin "Cost per merged pull request" is the key figure |
| Headline: Slot utilisation, target 35 to 80 % | Capacity, tile "Workers busy" | kept |
| Target and status on each card | status line on every tile, target on the tile when missed and always on the figure page, dashed line in the small chart | kept, extended |
| Throughput: total and bars per project | Speed tile; By project, "Merged by project" | kept |
| Flow: Lead time p50 | Speed, tile "From queued to merged" | kept; not judged |
| Flow: Cycle time p50, p85 | as above | kept |
| Flow: service level sentence | Speed, tile "Merged within 2 h of the first start", target 85 % | kept as a figure with trend |
| Utilisation: figure and bars by host | Capacity, tile and "Busy by host" with worker hours | kept |
| Quality: First review ready | as above | kept |
| Quality: Red CI on PRs, target 10 % | Quality, tile "Red check runs" | kept; corrected twin "Pushes with a red check" |
| Quality: Red CI by project | Quality, "Red pushes by project" (per push) | **open point O2**: the per-check-run split by project is not shown |
| Tokens: total with USD | Cost, tile "Tokens"; "Paid against list price" | kept |
| Tokens: by model | Cost, "By model"; By model, "Share of tokens by model" | kept |
| Tokens: per merged PR table (all, project, model: PRs, median, P90) and the count left out | Cost, "Tokens per merged pull request" | kept |
| Tokens: likely solvable by sonnet | Cost, "A smaller model would likely do" | kept |
| Routing: by worker model; by size class | By model, both tables with merged added | kept |
| Autonomy: zero-touch, real owner questions, runs per merged PR | Autonomy, three tiles | kept |
| Arbiter: rulings, answered, agreed, agreement per project | Autonomy, "When a second opinion was asked" | kept, with the note on small numbers |
| Health: up to date or catching up, facts version, gaps, coverage | Health, four blocks; "counted up to" in the head and the bar | kept, extended by "Recorded since" and the row "Where a task came from" |
| Cost: tiles Paid, API equivalent, Value and the line under them | Cost, "Paid against list price" | kept |
| Cost: trend per bucket by model with the paid line, readout, "Show the tasks" | Cost, "Cost per day, by model, and what you paid" | kept |
| Cost: subscription limits now | Cost, "Subscription limits now" | kept |
| Cost: by project (API eq., paid, per PR) | Cost, "By project" | kept |
| Cost: by model with the kind split per model | Cost, "By model" (tokens, list price) | **open point O3**: the kind split is shown once for all models, not per model |
| Cost: tokens by kind against their cost | Cost, same title | kept |
| Cost: most expensive tasks, top 10 | Cost, "Most expensive tasks" with titles | kept |
| Cost: prices used, subscription, footnote | Cost, "Prices used" | kept |
| Compare before and after a change | Learning | kept (see controls) |
| Learning: learn tasks table | Learning, "Learn tasks" | kept |
| Lessons memory per project | Learning, "Lessons memory", folded per project | kept |

### Served by the API, not on today's page (A)

| Served today | New Report |
|---|---|
| Touch-free merges | key figure; Autonomy, "Merged without anyone stepping in" |
| Owner touches by kind and by cause | Autonomy, "What they did", "Why someone stepped in" (rows open the tasks) |
| Owner interventions by kind | Autonomy, "Times someone stepped in": **open point O4**, one count instead of two that differ by a few events |
| Red causes | Quality, "Why checks were red" |
| Slot occupancy by class | Capacity, "Workers held on average" and "Workers held, by kind of work" |
| Return-slot wait | Speed, "Waited to get a worker back" |
| PR open time | Speed, "A pull request was open for" |
| Queued wait by kind | Speed, "Where the time of a merged task went"; Capacity, "Why ready tasks waited" |
| Conflict nudges; nudges | Speed, "Conflicts fanin had to point out"; Autonomy, "Reminders fanin sent to workers" |
| Change against the window before | the trend line of every tile |
| Series per figure | the small chart of every tile; the chart of every figure page |
| Cache loss while waiting (command line only) | Cost, "Tokens lost to an expired cache" |
| Time by gate phase (task page only) | Speed, "Time in checks, by step" |

### New

Merged without anyone stepping in as corrected (every actor that is not fanin); who stepped in; from ready to merged
and its slowest 15 %; pushes with a red check; merges that were repairs; main branch was red for; cancelled after
work started; what became of the tasks; spent on cancelled work; cost per merged pull request as one definition; the
verdict; every project against the targets. Shown as not recorded yet: questions fanin answered itself before its
first day (task fanin-1205), times fanin had to rescue itself (no measure serves it).

### Open points for the owner (default: keep)

| # | What is not carried over | Reason | If the owner wants it kept |
|---|---|---|---|
| O1 | "Samples" column in the task lists | 1 in every row | one more column |
| O2 | Red CI per check run, split by project | the per-push split replaces it; the total per check run stays | one more block in Quality |
| O3 | Kind split per model in "By model" | shown once for all models | a second bar per row |
| O4 | Two counts of stepping in (touches, interventions) | they differ by a few events and nobody can say which is right | a second tile |
| O5 | Drawer for the drill-down on the desktop | one layout for every width | keep the drawer |

## 13. Self-check

Round three reran the script with the chart checks added; the numbers of that run are in section 20.

Script (Playwright in the pinned container): 3,605 page loads and 1,377 clicks at 320, 412, 820 and 1280 px,
light and dark: the four data sets times six states; 36 range and compare combinations, free ranges, project sets
and an unknown URL; every figure page in four variants; every jump mark; then every visible control of the
dashboard, of the three panels and of two figure pages clicked once. After each step: no sideways scroll, no console
error, no request outside the file, no "undefined" or "NaN" in the text, no control under 44 px below 1100 px (chart
bars excepted). 78 behaviour checks of the range bar at 412 and 1280 px, among them: earlier and later and
their limits, the URL after each step, each preset, calendar and typed range, Escape and focus, compare off and
chosen, projects and "the last one stays", reload keeps everything, 31 of 32 tiles change with the range (the
thirty-second is "most workers at once", a maximum), the since mark at 90 days and not at 7, the bar at 0 px after
2,500 px of scroll, a range change keeps the scroll position, one tap from a tile to reasons and tasks. All green.

The script found three defects that were fixed: Escape did not close the range panel after paging the calendar
(focus was lost), the URL kept two dates after stepping back to a preset, and typing a From after the To swapped the
two fields.

Counts in the mockup at 1280 px: 4 key figures, 32 figure tiles, 38 blocks, 11 tables on one page of 8,900 px.
Phone 412 px with the groups closed: 2,845 px, 3.1 screens (today's page: 7,935 px, 8.7 screens).

The ten questions of section 6, played again on the phone:

| # | Question | Round two |
|---|---|---|
| 1 | Does it work well right now? | 1 tap, first screen, one sentence |
| 2 | Better or worse than before? | 1 tap, on every figure; the period to compare with is one more tap |
| 3 | How often did somebody step in, and for what? | 1 tap: the figure; 2 taps: all reasons |
| 4 | Which tasks are behind a bad number, and can I act? | 2 taps to the tasks with title and what happened, 3 to a task, 4 to an action |
| 5 | How long from queue to merge, and where does the time go? | 1 tap: the figure; 2 taps: where the time went |
| 6 | Is the work right the first time? How much is repair? | 1 tap; repairs 2 taps |
| 7 | What does a merge cost, and why? | 1 tap; reasons 2 taps; the whole cost section 2 taps |
| 8 | Which project runs badly? | 1 tap and a scroll: the closed group names it; 2 taps: every project against the targets |
| 9 | What should I change, and did my last change help? | 1 tap: the suggestions (open by default); helped: 2 taps |
| 10 | Can I trust the numbers? | 1 tap: counted up to, and the notice on figures recorded later; 2 taps: Health |

Ten of ten answered, as in round one, with every figure of today's page still there.

Second look as a harsh reviewer. Fixed:
- The change of a share read "32 % worse" for 49 % to 33 %. Shares now change in points.
- Counts were "better" in a quieter week. Counts are now compared per merged task.
- Table cells broke names in the middle ("harbo r"). Tables turn into lists below 900 px.
- Sums of hours read "21.6 d". They stay in hours.
- The bad week was red in all four key figures; it now has one on target and worse.

Still weak, said openly:
- With everything open the phone page is 21 screens. Closed groups with headline figures are the answer; a reader
  who opens all ten has a long page.
- The bars of a 30-day chart are about 9 px wide on the phone: readable, hard to tap. The readout names the bar.
- At 320 px the first screen holds the verdict and half of the key figures.
- "Who stepped in" separates the owner key from a signed-in person. An orchestrator that signs in as the person
  counts as the person.
- The reasons behind "review passed first time" are the causes of red checks until review findings are classified.
- The targets of the two new definitions (50 %, 4 h) and of "pushes with a red check" (15 %) are first values.

Decided against:
- A second page "All numbers" or keeping `#stats` beside Report: two places for one question was the reason
  round one lost figures.
- Tabs per group instead of one page: the owner cannot see two groups at once and the browser's search finds nothing.
- One score from 0 to 100; throughput as a judged figure; a ranking of projects against each other.
- Hiding the old definitions (zero-touch, red check runs, start-to-merge target): they stay, named for what they
  count, beside the corrected figure, so older numbers remain comparable.
- A range slider or a brush on a chart: precise days are faster with presets, steps and two taps in a calendar.
- "Compare with the same period last year": there is one season of data.

## 14. Inside the approved Report

The place (third of four), the blocks "What would make it faster", "Changes, and whether they helped" and "What
happened without you", the log link and the navigation hold. What changes against the approved slices:

- N10a: the range is the full bar instead of three buttons; the six numbers become the verdict and four key figures;
  default 7 days; "Today" stays a preset.
- N10b: `#report/numbers` is not built; its content is the nine groups on Report. Its plain labels are used,
  except "Merged without you" for zero-touch.
- N10d: the block is part of the group Learning.
- N10e: the route list gains `#report/g/<group>`, `#report/m/<figure>`, `#report/m/<figure>/<reason>`; `#stats` and
  `#stats/<measure>` redirect.
- N7b: plain words in the detailed statistics are no longer needed there; the words are those of section 10.

## 15. What it means for the build

Verdict per open task and slice, and the slices with files: `tasks-impact.json` (part of the review, not in the repository). Wrong figures first; R1 to R5 and R7
improve today's page on the day they merge, before any new page exists. S is about a day of a worker, M two to
three. No task texts before the owner's approval.

| # | Slice | Size | Model | Helps at once with |
|---|---|---|---|---|
| R1 | fix(stats): a figure without a target is never "on target"; merged is never "regressed"; health names "no prices configured" and "workers busy has no data" | S | sonnet | F1, F10 on today's page |
| R2 | fix(stats): the touch rule counts every actor that is not fanin and keeps the actor kind; facts version up | S | opus | V13; key figure 1 |
| R3 | feat(stats): `recorded_from` per measure, clipped windows say so; `compare=prev|none|<day>` with the previous value per measure; a window that ends now is compared at the same time of day | M | sonnet | F6; the compare control |
| R4 | feat(stats): measures `ready_to_merged` (median, slowest 15 %), `red_push_ratio`, `repair_share`, `main_red_seconds`, `cancelled_after_work` | M | sonnet | F5; key figure 3 |
| R5 | feat(stats): `cost_per_merge` as all spend over merges, in USD or tokens with the unit in the answer | S | sonnet | V8; key figure 4 |
| R6 | feat(stats): the verdict with the four figures, their status, change and base | M | opus | F2 |
| R7 | feat(ui): the range bar: sticky, earlier and later, Yesterday, compare, the phone presets; first on today's Stats page | M | sonnet | the owner's second sentence; needs R3 only for compare |
| R8 | feat(ui): the figure tile (status, change, small chart from the series read, since mark) and the Report head with verdict and key figures | M | sonnet | F3; questions 1, 2 |
| R9 | feat(ui): groups Autonomy, Speed, Quality with the hidden breakdowns | M | sonnet | questions 3, 5, 6 |
| R10 | feat(ui): groups Cost and tokens, Capacity (the cost section moves in unchanged) | M | sonnet | question 7 |
| R11 | feat(ui): groups Learning, By project, By model, Health; the closed-group headlines on the phone; the section rail | M | sonnet | questions 8, 10 |
| R12 | feat(stats): reasons per figure and the tasks of a reason with title and one sentence | M | sonnet | F4 |
| R13 | feat(ui): the figure page (replaces the drill-down) | M | sonnet | questions 3, 4 |
| R14 | feat(store): daily rollup of the key figures' numerators, denominators and duration classes, kept without limit | M | opus | F16; with the database hygiene work |
| R15 | refactor(ui): `#stats` redirects into Report; the old cards leave stats.js | S | sonnet | one place |

Grain and retention of the key figures are as in round one: per calendar day and project, numerator and denominator
as counts, durations as counts in fixed classes; per task 400 days, per day without limit.

## 16. Owner decisions

1. One page: the Stats page goes into Report completely; its address redirects. Recommendation: yes.
2. Default range 7 days instead of 24 hours; Today stays one tap away. Recommendation: 7 days.
3. Old and corrected figure side by side (red check runs beside pushes with a red check, zero-touch beside merged
   without anyone stepping in, start-to-merge beside ready-to-merged, tokens per merge beside cost per merge); the
   verdict uses the four corrected ones. Recommendation: yes, and look again after four weeks whether an old one can go.
4. The five small removals O1 to O5 of section 12. Recommendation: accept.

## 17. Development: the charts (round three)

### What the small charts of round two could not do

A tile chart is eight bars without an axis. It says "the last bar is higher", not "this has been falling for six
weeks and turned when the release came". A feeling for a development needs four things the tiles do not have: enough
past, a scale that can be read, noise taken out, and the cause next to the turn.

### The section

Development opens with the card "Planned and done" across both columns (section 22); the charts below, their order
and the project row stay as approved. The closed group shows its finding as the first headline.

Place: after the verdict and the four key figures, before "What would make it faster". Open by default at every
width; it closes like every other group and the state is in the URL (`open=`). The rail at the desk has a
"Development" mark. Layout: one column up to 1099 px, two columns from 1100 px; the project charts are two by two on
the phone and four in a row from 700 px. On the phone the event list is folded (one line, "Events on the time axis
(10)") because the events are already marked on every chart.

Every chart is built the same way, so the eye learns it once:

| Part | Drawn as | Why |
|---|---|---|
| One step (day, week or month) | a grey dot (a bar for counts) | the raw value stays visible; nothing is hidden by the smoothing |
| Trend | a thick line in the accent colour: the figure computed over the 7 days (4 weeks, 3 months) up to that step | a direction at a glance. It is the figure over the trailing window (the median of all tasks of those 7 days), not an average of seven daily medians; weekends and single slow tasks no longer make teeth |
| Target | a dashed line, its value in the line under the title; for "workers busy" two lines with a tinted band between | above or below is seen without reading |
| Chosen range | a tinted band with its name above ("7 days") | the range bar still decides what the figures on the page mean; the chart shows where that range sits in the longer story |
| Period compared with | a dashed frame where it lies, and its trend as a thin dotted line laid over the chosen range | "same weeks one period earlier" can be compared point by point without a second chart |
| Events | a dotted vertical line with a shape under the axis: triangle release, diamond setting, circle rule from learning, square own marker; a number when a step holds several | the owner sees what happened at a turn; shapes, not colours |
| A step that is not over | hollow dot with a dashed outline, pale bar, dotted trend | today at 14:00 is not a bad day |
| Fewer than 5 samples in a step | hollow dot; "(few)" in the reading | one task is not a median |
| Too little for a trend | no trend line there; the title says "too little data for a trend" | no line is better than an invented one |
| Not recorded yet | a hatched area labelled "not recorded before 2 Nov" | never a zero, never a line starting at the floor |
| Scale | labels inside the plot at the left; bars start at zero; lines of medians, shares and costs do **not** start at zero and the line under the title says so | starting a 4 h to 6 h line at zero flattens exactly the movement the owner wants to feel; bars must start at zero because their length is the value |

Colour carries nothing alone: trend is thick and solid, compare thin and dotted, target long-dashed, single steps
are dots; the stacked parts alternate plain, hatched and dotted fills; event kinds are shapes. Checked in light and
dark.

### The seven charts, by the question each answers

| # | Question | Chart | Form, and why this form |
|---|---|---|---|
| 1 | Does fanin get more done? | Merged pull requests per day (week, month) | **Bars** with the 7-day average as a line. A count per step is an amount, so its length from zero is honest. The lower, hatched part of each bar is repairs of earlier work: more merges that are repairs are not more done |
| 2 | Is it getting faster? | From ready to merged (median) | **Dots and trend line**, target "at most 4 h". A median per day is a point estimate, not an amount; a line shows direction, the dots show how much single days scatter |
| 3 | Does it need the owner less? | Merged without anyone stepping in (share) | **Dots and trend line**, target "at least 50 %". Hatched before the day the touch rule was recorded |
| 4 | Is the work right the first time? | Review passed first time (share) | **Dots and trend line**, target "at least 60 %" |
| 5 | Is it getting cheaper? | Cost per merged pull request | **Dots and trend line**, target "at most 4.00 USD" (tokens when no prices are set, as on the tile) |
| 6 | Where does the time go, and how does the share shift? | The time from ready to merged, split into: another pull request of the project was open, waited for a free worker, checks and review ran, worker was working, waited for the owner or merges were stopped | **Stacked bars to 100 % over time.** The question is about shares, so every bar has the same height and only the split moves; absolute hours are chart 2. Planned waiting is left out, exactly as in the figure. Five parts at most, the largest at the bottom so its edge is a readable line |
| 7 | How do the projects develop? | One small chart per project for one figure; the figure is switched with four buttons (the four key figures) | **Small multiples on one shared scale.** Four lines in one chart cross and need colour; four small charts side by side on the same scale are compared by height alone. Each header shows the project's latest trend value and filters the page to that project with one tap |

Seven charts, not twenty. Left out on purpose: red pushes and workers busy (they are in their groups, see below),
tokens (cost says it), questions and nudges (the untouched share says it). Each of those has the same chart on its
figure page.

### Titles that say the finding

The title is computed, not written: the first and the last complete trend value of the span, the direction, and the
time between them: "From ready to merged: down from 5 h 36 min to 4 h 30 min in 8 weeks". A change under 5 % reads
"about level at 21 for 8 weeks". A pill says "better" or "worse" (word and colour) when the figure has a direction;
counts without a judgement get none. The stacked chart names the part that moved most: "another pull request of the
project was open fell from 64 % to 49 % in 8 weeks". The project row names the project furthest behind and the one
that improved most. With too little data the title says so. One tap on the title opens the figure page with the
same chart, the reasons and the tasks.

### Events

Releases, changed settings, rules from learning and the owner's own markers sit on the time axis of every chart at
the same place. They are the markers the Learning group already uses for "did a change help", so there is one list,
not two. Touching a step with an event shows the event in words under every chart ("▲ Release: fanin 0.30.0:
reviews read the project rules"); the list under the charts shows all events of the span, and a tap on one moves the
reading line of every chart to it. Nothing is hover-only: the mark has a tooltip at the desk, but the same text is in
the reading and in the list.

### Reading values: touch, pointer, keyboard, table

- A finger on any chart (tap or slide sideways; a vertical swipe scrolls the page and reads nothing) sets one
  reading line in all charts, and the fixed fields under each chart show that step: date, value, samples, trend,
  the compared period's value and the events (round four: fields with fixed places, section 21). Before the first
  touch the fields show the last complete step of the chosen range.
- The pointer does the same on hover; a focused chart moves the line with the arrow keys, Home and End.
- Every chart has "Values as a table, newest first" directly under it: step, value with its base, trend, event. The
  chart itself is announced with its finding and a pointer to the table.
- Nothing on the page moves while the reading changes; the rule and its test are in section 21.

### Figure pages and groups

- **Figure page:** the bar chart of round two is replaced by the same large chart for all 34 figures (bars for
  counts, dots and trend for medians, shares and costs), with the same span rule, band, target, compare line,
  events, reading and table. The summary line above it still gives the value of the chosen range.
- **Groups:** each group was checked for a bar list that hides a development.
  - Autonomy: "Why someone stepped in" was only a ranking. Added: the reasons as stacked shares over time, because
    the useful news is a reason that shrinks after a rule was added.
  - Quality: added "Pushes with a red check" over time with its target; the ranking by project stays next to it.
  - Capacity: added "Workers busy" over time with the target band of 35 to 80 %.
  - Speed, Cost, By project: their development is charts 2, 5, 6 and 7 of the section; no duplicate.
  - Learning, By model, Health: tables of single changes and states; a time chart would pretend a series where
    there are a handful of events. Left as they are.

## 18. Time span and steps (round three)

A development needs more past than the chosen range. The chart span is derived from the range; the range bar is
unchanged and still decides every figure on the page.

| Chosen range | Chart shows | Step | Trend over |
|---|---|---|---|
| up to 14 days (Today, Yesterday, 24 hours, 7 days, a free week) | the last 8 weeks | day | 7 days |
| 15 to 45 days (30 days, This month, Last month) | the last 13 weeks | week | 4 weeks |
| 46 to 100 days (90 days) | the last 26 weeks | week | 4 weeks |
| longer, and All | the last 12 months | week | 4 weeks |
| a span of more than 12 months | everything | month | 3 months |

Rules:

1. The span always ends now. A range in the past keeps its place in it: if the range starts earlier than the span,
   the span is extended back to the start of the range ("since 19 Oct (the start of the chosen range)") and the
   step follows the length of the span.
2. The step depends on the length of the span only: day up to 8 weeks, week up to 12 months, month above. These are
   the limits the series API already uses (days up to 62 days, weeks up to 366, months above), so a chart never
   asks for a step the server refuses. Never hours: an hour is noise for a development; Today is read on the tiles.
3. Weeks start on Monday, months on the first, days at midnight in the owner's time zone, as the range bar does.
4. The span never reaches before the first day of data; then the text says "since 14 Sep (the first day of data)"
   and no empty steps are drawn.
5. The step that is not over is drawn as such (hollow, pale, dotted) and never ends the solid trend line; a month
   cut by the first day of data is marked the same way and says so in the reading.
6. The trend window follows the step (7 days, 4 weeks, 3 months) and is drawn only when at least 60 % of that
   window has data and the window holds the minimum number of samples of the figure.
7. The line under the section title always says what is shown: "Shown: the last 8 weeks, by day."

The mockup holds 14 weeks of invented data, so the 26-week and 12-month spans show "since 14 Sep". The month step can
be seen with the mock control `?step=month` (picture `shots/dev-month-412.png`).

Why 8 weeks for a week: seven dots are a week, not a development; eight weeks are long enough to see a direction and
a turn, and short enough that single days stay readable at 320 px (56 steps of 5.7 px).

## 19. The data behind the charts (round three)

Checked in the code of this checkout and against the database hygiene concept of 2026-12-22. One read more,
`GET /api/v1/stats/plan`, beside `/stats/development` (section 22).

| Source | Grain | Kept | Serves |
|---|---|---|---|
| Task facts (times, runs, reviews and first verdict, touches by kind and cause, red gates, working, gating and queued seconds by reason, cost) | per task | 400 days | every figure by day or week for 12 months: charts 1 to 7 |
| Hourly rollup (finished, zero-touch, nudges, questions, red gates, tokens, cost, slot seconds) | per hour | 90 days, then folded into days kept for good | counts beyond 400 days; the charts never ask for hours |
| Token ledger by day | per day, project, model | for good | cost and tokens at any span |
| Markers (release, config, manual) | per event | for good | the events on the axis |
| Raw events | per event | 14 days with the task, then the archive; 30 days without a task | nothing in these charts may depend on them |
| First day of data | one value | served as `data_from` | rule 4 of section 18 |

What follows for the promise "up to 12 months by week, months above":

- **12 months by week is possible** with the facts (400 days) for every chart of the section. The 12 month archive
  and the 30 day event retention do not limit it, because no chart reads raw events, with the exceptions below.
- **Beyond 12 months only what is rolled up survives.** Round two's slice R14 (the same slice as dbhyg-07) keeps the
  numerators and denominators of the four key figures per day for good, durations as counts in nine classes. So
  month steps beyond 400 days exist for charts 1, 3, 4, 5 exactly and for chart 2 to the width of a class; chart 6
  (time split) and the non-key figures end at 400 days and are hatched "no longer kept" before that. This is stated
  on the chart, like "not recorded".
- **Figures recorded later** start at their first day, not at the first day of data: the touch rule (after slice
  R2), ready-to-merged and red pushes (R4), the wait by reason in seconds (database hygiene, queue wait seconds).
  Slice R3 (`recorded_from` per measure) gives the chart the day to hatch up to. No backfill is proposed.
- **Read from raw events today, so wrong beyond 14 days:** the causes of red checks, the reasons of touches, review
  counts and question waits. The reasons chart in Autonomy needs the task marks of the database hygiene work
  (queued); until then it is honest only for 14 days and must show the rest as not recorded.

What the API cannot do yet, each a new slice (section 20):

1. **A span of its own.** The series endpoint takes the page's range. A free from/to works today, so the chart can
   ask for its own window, but the answer has no mark for the step that is not over and none for the chosen range.
2. **The trend.** A 7-day median cannot be built in the browser from seven daily medians. The server must return,
   per step, the figure over the trailing window with its samples.
3. **The compared period in the same answer**, aligned step by step.
4. **Shares over time.** The breakdown endpoint answers one step at a time; the stacked charts would need one
   request per step. The series endpoint needs a `by` dimension.
5. **Rules from learning as markers.** Markers know release, config and manual. A merged learn task that adds a rule
   must write a marker of a new kind "rule".
6. **Cost of the page.** Seven charts with trend and compare are about twenty series reads over the facts. One
   endpoint that loads the span once and answers all charts of the section keeps it to one read.

## 20. Round three: build and self-check

### Added slices

They come after the round-two slices and change none of them, except that R13 (figure page) now uses the chart of
R17 in place of its own bar chart, which makes R13 smaller. Each stays under 400 lines and 8 files.

| Slice | What | Size | After |
|---|---|---|---|
| R16 | feat(stats): the series answer carries the trailing trend per step with its samples, marks the step that is not over, and the compared period aligned step by step | M | R3, R4 |
| R17 | feat(ui): the chart, part one: one function from a series to an SVG with scale, steps, trend, target, chosen range, compare line, not over, few samples, not recorded. **Acceptance (round four):** the drawing has a fixed height per width that does not depend on the data | M | R8 |
| R18 | feat(ui): the chart, part two: one reading line across all charts by touch, pointer and keys; the fixed fields of values; the table of values; event marks. **Acceptance (round four):** the stability test of section 21 passes: 0 px change of page height, scroll position and top of every block over every step of every chart with touch at 360, 412, 744, 1133 × 744 and 1280; a sideways drag does not scroll, a vertical swipe scrolls and reads nothing | M | R17 |
| R19 | feat(stats): the series endpoint splits a measure by a dimension per step (time from ready to merged by cause, touches by reason) | M | R4, R12 |
| R20 | feat(stats): a marker of kind "rule" when a learn task that adds a rule is merged | S | none |
| R21 | feat(stats): one answer for the Development section: span and step from the range, the seven charts, the events, the findings as numbers | M | R16, R19, R20 |
| R22 | feat(ui): the Development section in Report: six charts, the project row, titles from the findings, the event list. **Acceptance (round four):** the stability test of section 21 passes on the section, including a tap on every event and every switch of the project figure; a change of the range keeps the block under the range bar within 1 px | M | R18, R21 |
| R23 | feat(ui): the chart on every figure page and in Autonomy, Quality and Capacity. **Acceptance (round four):** the stability test of section 21 passes on all 34 figure pages and the three groups | S | R18, R13, R19 |

Order: R20 can go at once; R16 and R17 in parallel; the section is visible with R22. Before R19 and R21 exist, R22
can already ship charts 1 to 5 and 7 on the series endpoint as it is plus R16.

### Risks

- The page on the phone is longer again: about 7,250 px with Development open against 2,850 px in round two. It is
  what was asked for (charts visible without opening anything); the group closes with one tap and stays closed
  through the URL. If the owner finds it too long on the phone, the first fallback is two charts open (faster,
  fewer interventions) and "Show all 7".
- Lines that do not start at zero can exaggerate. Mitigation: the scale labels are always drawn, the line under the
  title says so, bars always start at zero, and the scale has a minimum height of 12 % above and below the data.
- The finding in the title is a rule, not a judgement: "down" for a figure that scatters much can be chance. The
  rule needs the minimum samples in both end windows and calls less than 5 % "about level".

### Self-check of round three

Script (Playwright in the pinned container, one browser at a time): 3,721 page loads and 1,388 clicks at 320, 412,
820 and 1280 px, light and dark, the same matrix as in section 13 with Development open, three more routes for the
project charts, and after every step in addition: every chart is as wide as its box, has an axis and a spoken
label, holds no broken number, no label leaves the drawing, and its reading line is not empty. No sideways scroll,
no console error, no request outside the file, no control under 44 px below 1100 px. All green.

27 chart checks at each of the four widths, all green: Development is the first group after the key figures and
open; six charts, four project charts and the event list are there; every title states a finding and five lead to
a figure page; 56 day steps for 7 days; band, target, trend, compare line and at least five event marks are drawn;
the day that is not over is drawn as such; a touch on one chart sets the same day in all ten readings and a reading
line in every chart; arrow keys move it; a tap on an event shows it under every chart; the table lists all 56 days
and says "not recorded before"; the project charts switch the figure, keep it in the URL and share one scale; one
tap from a title to the figure page with the chart; Today, Yesterday, 30 days, 90 days and All give the span and
step of section 18; an older week is kept inside the span; month steps draw four months with the last as not over;
thin data gives "too little data for a trend" and no line; days before recording are hatched, not zero; Autonomy,
Quality and Capacity have their chart. The 78 range bar checks of round two still pass.

Looked at by eye in the pictures (`shots/dev-*.png`, `shots/figure-chart-*.png`, `shots/group-*-chart-*.png`) at all
four widths, light and dark. Found and fixed on the way: the first drawings started every scale at zero and showed
flat lines; the compared period had square marks on every point and drowned the trend; the target label lay on the
data (it moved into the line under the title); an older range cut the chart off at its end instead of running to
today; the first date label was cut at the left edge; the label of a range at the left edge lay on the scale; the
stacked chart included planned waiting, which made 60 % of every bar the same colour.

Not checked: real data (the mockup data is invented), a screen reader by ear, and the time the real endpoints need.

### Owner decisions

None new. The four decisions of section 16 stand. Decided here by recommendation: 8 weeks as the shortest span,
lines without a zero base, events folded on the phone, the reasons chart in Autonomy.

## 21. Nothing moves while reading (round four)

### The defect, measured

Reproduced with touch at 744 × 1133 (iPad mini, portrait) on the round-three mockup: a tap on every step of every
chart, and after each tap the page height, the scroll position and the top of every section, block, chart, title
and paragraph compared with the state before the first touch.

| Where (744 × 1133, round three) | Charts that moved the page | Steps that moved it | Page height changed by up to | Scroll position by up to |
|---|---|---|---|---|
| Development, 7 days and 30 days (6 charts and 4 project charts each) | 17 of 17 | 153 of 658 | 407 px | 150 px |
| Autonomy, Quality, Capacity | 3 of 3 | 71 of 168 | 76 px | 38 px |
| The 34 figure pages | 0 of 34 at this width; 30 of 34 at 360 px | 0 of 1,904; 39 at 360 px | 19 px at 360 px | 0 |
| A tap on an event | 1 of 11 | | 19 px | |
| Switching the project figure | 4 of 4 | | 20 px; 5,043 px when a table of values was open, because the redraw closed it | |
| A sideways drag across one chart | | | 38 px | 0 |

Because all charts read the same step, one finger moved every chart below at once: up to 127 blocks changed their
place in one step. At 360 px every step of every chart of the section moved the page (700 of 700).

Causes, all confirmed in the code of round three:

1. The reading was one running sentence with only a minimum height. Its length changed with the step (a longer
   value, "(few)", "day not over"), so it wrapped to one, two or three lines.
2. Events were added as extra lines under the sentence and removed again; a week with four events added four lines
   under each of ten charts (407 px).
3. The line "Reading … in every chart" above the charts changed its length with the date.
4. The title of the project row changed with the chosen figure and wrapped differently.
5. Found by the test, not reported: a redraw (range change, project figure) closed a table of values or the event
   list the reader had opened; and a vertical swipe that began on a chart changed the reading on its way.
6. A change of the range kept the scroll position in pixels, not the block the reader was looking at: with
   different content above, that block moved by 43 px (119 px at 360 px).

### The rule

**While someone reads, drags or switches, nothing changes its place. Only values change, inside fields that already
exist.** In detail:

1. **Every value has a fixed field.** Under each chart: the date; then three fields side by side, each with its own
   small label: Value (with its base underneath: "based on 26", "only 2 (few)", "not recorded yet"), the trend, the
   compared period; then the event slot. A field that has nothing shows a dash, it does not disappear.
2. **Every field is one line of fixed height** and never wraps; numbers use tabular figures, so digits do not
   shift sideways either. The reading therefore has one height per chart and width, reserved before the first touch.
3. **The event slot is always there and always two lines.** No event: "No event in this day". One or two events:
   one line each. More (only possible in a week or a month): the first, then "and 4 more: see the event list and
   the table". Nothing is lost: the full text of every event is in the table of values of that chart and in the
   event list.
4. **Shares have a row per part.** In the stacked charts the legend is the reading: each part keeps its row with
   colour, pattern and name, and its share stands at the right end in a fixed column. The names may wrap, but they
   do not change with the step.
5. **The small project charts** have three fixed lines: date, value with number of tasks, trend.
6. **Hints do not change.** The line above the charts is a fixed instruction; the announcement for screen readers
   ("Reading Tue 15 Dec in every chart") is spoken, not drawn.
7. **Titles have reserved lines** (three below 700 px, two above). The title of the project row reserves the space
   of the longest of its four possible titles, so switching the figure changes the words and the charts, not the
   place of anything. The new card "Planned and done" reserves its lines as well (22.6).
8. **What the reader opened stays open** across a redraw: a table of values, the event list. Folds open and close as
   an accordion (owner rule of 2026-12-23, fanin-1538).
9. **Touch.** A tap reads. A drag that starts sideways reads all the way and the page does not scroll, even when the
   finger drifts up or down. A swipe that starts up or down scrolls the page and reads nothing. The direction is
   decided once, after 6 px.
10. **A change of the range** may change content, so heights above and below can change. What keeps its place: the
    range bar (same height at every range), and the block directly under the range bar, which is put back to
    the same place on the screen (within 1 px). Inside a chart card the title lines, the drawing and the fields keep
    their heights, so the chart the reader is looking at does not shift within its card either.
11. **Shortened text** is only ever cut with an ellipsis inside its field (a long event label on a narrow phone);
    the full text is in the table and in the event list.

Considered and rejected: a floating label at the finger (hides the data under the thumb and cannot hold events),
reserving space by measuring every step at load (560 layouts on a phone, and still wrong after a font change), and
hiding the events from the reading (cuts information).

### Proof

The test is `checks/stability-check.js` beside this file (Playwright, touch context); its raw results
(`stability-out3.json`, `stability-out4.json`) were part of the review and are not in the repository. Per size it taps every step of every chart on the
Development section at 7 and at 30 days, in Autonomy, Quality and Capacity and on all 34 figure pages (2,772 steps
in 57 charts, 13,860 taps over the five sizes), taps every event, opens a table and switches the project figure four
times, drags sideways across a chart with a downward drift, swipes vertically from a chart, and changes the range
nine times. After every single action: page height, scroll position and the top of every block.

| Size | Round three: moved | height up to | scroll up to | block under the bar after a range change | Round four: moved | height | scroll | block under the bar after a range change |
|---|---|---|---|---|---|---|---|---|
| 360 × 800 | 53 of 57 charts, 907 of 2772 steps | 450 px | 468 px | 119 px | 0 of 57 charts, 0 of 2772 steps | 0 px | 0 px | ≤ 1 px |
| 412 × 915 | 23 of 57 charts, 868 of 2772 steps | 337 px | 354 px | 95 px | 0 of 57 charts, 0 of 2772 steps | 0 px | 0 px | ≤ 1 px |
| 744 × 1133 | 20 of 54 charts, 224 of 2730 steps | 407 px | 150 px | 43 px | 0 of 57 charts, 0 of 2772 steps | 0 px | 0 px | ≤ 1 px |
| 1133 × 744 | 23 of 57 charts, 338 of 2772 steps | 395 px | 207 px | 93 px | 0 of 57 charts, 0 of 2772 steps | 0 px | 0 px | ≤ 1 px |
| 1280 × 900 | 20 of 54 charts, 280 of 2730 steps | 377 px | 113 px | 73 px | 0 of 57 charts, 0 of 2772 steps | 0 px | 0 px | ≤ 1 px |

Round three in addition: 2 to 6 of the event taps and figure switches moved the page at every size, the sideways
drag changed the page height by 19 to 57 px, and the vertical swipe changed the reading at every size. Round four:
0 of 15 actions move anything at every size; the sideways drag scrolls 0 px, changes 0 px and reads 24 different
steps on its way; the vertical swipe scrolls 296 to 303 px and leaves the reading as it was. The range bar keeps its
height at every range in both rounds.

At 744 × 1133 and 1280 × 900 the round-three run reached 54 of the 57 charts: three project charts of the 30-day view
could not be read after the page had moved under the test (listed as missing in the result file). They are not
counted, so the round-three numbers at those two sizes are a lower bound.

Rerun on the fixed mockup, all green: the full script (3,757 page loads, 1,390 clicks at 320, 412, 820 and 1280 px,
light and dark: no sideways scroll, no console error, no outside request, no control under 44 px, every chart inside
its box), the 27 chart checks at four widths and the 78 range bar checks. New: a contrast check of every visible text
against its background at 412, 744 and 1280 px, light and dark, on six pages with the panels open (41,912 texts, all
at least 4.5 to 1, large text 3 to 1); the check was tried against a deliberately pale colour and reported it.

Not checked: a real iPad. The test drives Chromium with touch events at the iPad's size; Safari decides scrolling
slightly differently, which is why the sideways lock is done twice (the browser's own rule for the chart and an
explicit stop of the scroll once the direction is sideways). Noticed and left alone because the range bar was not
to change: at 360 px with a long compared period the range label is cut ("30 da…").

## 22. Planned and done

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
