# CI capacity in Report: design draft

Date 2026-12-23, round 2. Status: approved by the owner on 2026-12-22 with one condition, worked in here: the limit is
not one number with a first day but **dated periods of a CI plan** ("which subscription was active when, and so how
many runners were available"), as the plan fee has them. Changed for it: CC-1 to CC-3, CC-10, CC-13, CC-14, CC-17,
CC-18, new CC-19 to CC-21, sections 5, 7 and 8, decisions 4, 5 and 13 to 18. Everything else is as approved; the page
was not redesigned. Nothing is built. Mockup: mockup.html (this directory). Checked against origin/main at 960083b4. Invented names and numbers in every picture (projects quill, harbor, lantern).

The owner's question: "Are more runners active now? How do I see that?" and, added the same day: the statistics must
show the number of runners (the limit and how it changed), their utilisation (share of the limit in use over time, peak,
time at the limit) and the backpressure (how many jobs pile up, how long they wait, whether the pile grows or drains,
which project causes it), and whether the pile in front of the CI runners or the one in front of fanin's own workers is
the bottleneck.

## 1. Verdict

fanin cannot answer the question today. It stores when a check started and ended on its own pull request heads
(ci_runs), not when the job was created, so no waiting time; it does not see jobs of the main branch or of pull
requests it did not make; it does not know the limit. All three are cheap to get from GitHub, and the limit follows from the
CI plan periods the owner enters. The design adds one block to the approved Capacity group of Report. Nothing approved is
removed or moved.

## 2. What was measured (real data, 2026-12-22, one busy repository)

| Question | Finding |
|---|---|
| Does GitHub give the queue time? | Yes, per job: the jobs of a workflow run carry created_at, started_at and completed_at. Check runs carry started_at and completed_at only (keys checked), so ci_runs cannot be extended from the gate's reads. |
| How long do jobs wait? | 57 started jobs of 13 runs: median 11 s, the slowest 15 % over 255 s, the longest 1,608 s (27 min). A pile exists and is invisible today. |
| How much is running? | At the time of the reading 1 run in progress and 12 listed as queued or pending; 100 runs in 4 h 05 min (about 25 an hour), 5 jobs per run on average (1 to 11). |
| Who starts the jobs? | Of 100 runs: 88 on pull request heads, 12 on the main branch. fanin's ci_runs sees neither the main runs nor pull requests it did not make. |
| Ghost entries | 3 runs listed as queued had ids far below the others, so they are old entries that never ended. A run listed as waiting for more than 36 hours is ignored and counted under Health (GitHub cancels a job that did not start within 24 hours). |
| Skipped jobs | 6 of 65 jobs were skipped and never used a runner (created = started = completed, no runner name). They are not counted. |
| What does a read cost? | The run list of a repository is 1 request (100 runs a page), the jobs of one run 1 request (100 jobs a page). The quota stood at 1,798 to 2,318 used of 5,000 in the hour of the measurement, without this feature. |
| Are unchanged reads free? | A conditional read (If-None-Match) answered 304; three in a row used no request. GitHub documents this. The budget below does not rely on it. |

## 3. Requirements

| ID | Requirement |
|---|---|
| CC-1 | The CI plan is kept per forge account as dated periods: plan name, first day, optional last day, jobs at once, monthly price with currency and rate. The list lives in fanin's store only (one row of owner_settings, key ci_plan) and is read and changed through the UI, the CLI and MCP by the same routes, each change with Undo. No key in any config file. Past periods can be entered, changed and removed at any time. |
| CC-2 | One validation (model.CIPlans.Validate), built on the plan fee's rules: the day rules (last day not before the first, one period per first day, no overlap, an open period ends the day before the next one of its forge) and the price rules (amount, currency, rate) are the plan fee's function (PlanFee.ValidateWith with 0 allowed) and texts; added are the forge (a name of forges.yaml), the plan name (1 to 40 characters) and jobs (a whole number from 1 to 1000). An overlap is refused naming both periods and both ways out. Every refusal names the key, the value and the fix. |
| CC-3 | Without a period nothing is assumed: counts and waits are shown, every share of the limit and "time at the limit" read "not known: no CI plan entered". fanin holds no table of plans and fills in no number by itself. |
| CC-4 | The forge client lists the workflow runs of a repository and the jobs of a run with created, started and finished times (forge.CIJobs). An unreadable answer is an error, never an empty list. |
| CC-5 | The collector reads every repository of a configured project: all branches, all pull requests. A job is attributed to its project and to one source: fanin pull request (its head is in ci_heads), other pull request, main branch, other. |
| CC-6 | Only jobs that need a runner of the forge count: a skipped job and a job on a self-hosted runner do not. |
| CC-7 | Request budget: at most 400 requests an hour for the collector (cicap.HourlyBudget); below 1,000 remaining core requests (cicap.Reserve) it stops reading and records why. The gate is never delayed by it. |
| CC-8 | History is exact and heals: a finished run's jobs are read once and their times never change; after a pause the collector reads the runs it missed (up to 14 days back) before it reads "now". |
| CC-9 | "Now" is shown only from a reading at most 5 minutes old (model.CIFreshFor). Older: the figures are replaced by a dash and the sentence "not read since HH:MM" with the reason; the last reading is quoted in words, marked as old. Never a guess as a figure. |
| CC-10 | Per hour, forge, project and source the store keeps: runner seconds, waiting job seconds, jobs arrived, jobs started, the waits as counts in fixed classes, and per fanin pull request head the wait of its slowest job. Per hour and forge: most running at once, most waiting at once, how many seconds exactly k jobs ran at once (for every k), jobs left waiting at the end, seconds covered by readings. No limit and no figure against a limit is stored (CC-19). |
| CC-11 | Retention: single jobs 14 days (model.CIJobRetention); hours 90 days (model.HourlyRetention, as slot_hourly); days without limit. Peaks fold as maxima, sums as sums, classes and run levels as sums. |
| CC-12 | One read answers the block: GET /api/v1/stats/ci-capacity (now, figures of the range, series, plan changes in the span, verdict, coverage). It follows the page's range, project filter and time zone. |
| CC-13 | The verdict is computed by the daemon, no model: runner wait R (sum over fanin pull request heads of the wait of the head's slowest job), worker wait W (the existing queued time of kind slots_busy), T (time from ready to merged of the merged tasks). Under 5 % of T for both: "not the bottleneck". Else the larger one is named. No CI job in the range, or the reading does not cover the range: "not known". No CI plan on any day of the range: the two times without a judgement about "full". |
| CC-14 | Every change of the plan in the range is a visible mark on the time axis of the three charts (diamond, dotted line, the words "Free 20 → Pro 40"), in the reading of that step and in the table of values. The limit line steps with the periods. |
| CC-15 | Backpressure is a chart of its own: per step the most jobs waiting at once by project, the average, a mark where a pile of more than 2 jobs built up; the reading gives arrived, started and left at the end. "Now" says in words whether jobs arrive faster than they start (last 10 minutes). |
| CC-16 | The pile in front of fanin's workers is not drawn a second time: the comparison uses the existing figure "Ready tasks waited for a free worker" and links to "What would make it faster"; the four approved Capacity tiles and three blocks stay as they are. |
| CC-17 | A forge kind without a collector (Gitea, Forgejo) is listed under coverage as "not measured for this kind of forge yet"; its CI plan periods can be stored. |
| CC-18 | Health names: CI capacity read up to, repositories counted, ghost runs ignored, requests used in the last hour, and the gaps ci_not_read, ci_no_plan (days of the range without a period), ci_recorded_from. |
| CC-19 | Every figure against a limit (share in use, "x of y", time at the limit, the limit line) is computed when it is read, against the period that held on that day in the reader's zone. No stored row holds a limit or such a figure, so entering, changing or removing a past period corrects the past figures with the next read, and a dry run says before saving what changes. |
| CC-20 | A day outside every period has no limit: its share and its time at the limit are "not known", the limit line breaks there, and tiles and titles say on how many days. Never a guess, never the neighbour's limit. |
| CC-21 | The monthly price of a CI plan has its only home in the period (amount as typed, currency, rate; the USD figure derived by the plan fee's one conversion). A plan that costs 0 is valid. The cost view reads the price from the CI plan route and stores none. |
| CC-U1 | Nothing moves while a chart is read, while "now" changes, or when a help bubble opens; a range change keeps the range bar and the block under it in place (the rule of the approved Report, section 21). |
| CC-U2 | No sideways scroll from 360 px; every control at least 44 px; tablet portrait 744 x 1133 checked. |
| CC-U3 | States drawn: loading, offline, read error, no CI job in the range, no CI plan entered, days without a plan, GitHub not read (budget or outage), recorded since a day. |
| CC-U4 | Every chart has its values as a table, is read by touch (tap, sideways drag), pointer and arrow keys, and colour never carries a meaning alone (project fills are plain, hatched, dotted). |
| CC-U5 | Words a newcomer reads without the code: runner, CI job, the limit, at the limit, the pile, worker, each with a help bubble. The word "backpressure" is not used on the page. |

## 4. The page

Place: the approved Capacity group of Report (question changed from "Are there enough workers?" to "Is there enough
room to run the work?"). Order inside the group:

1. **Is capacity the bottleneck?** One sentence with its figures, a pill (bottleneck: CI runners / bottleneck: fanin's
   workers / not the bottleneck / not known / limit not known), two bars on one scale (waiting for a CI runner, waiting
   for a free worker) and the link "What would make it faster".
2. **CI runners now.** "31 of 40 runners in use (78 %)", "9 jobs wait for a runner, the oldest for 6 min", a meter to
   the limit split by project, one sentence about the flow ("Jobs arrive faster than they start: 14 arrived and 6
   started in the last 10 minutes. The pile is growing."), per project: running, waiting, who started the jobs. Foot:
   the plan in words ("CI plan: Pro, 40 jobs at once since 19 Dec 2026 (4 USD a month). Before: Free, 20.") and
   "Change…", which opens the CI plan sheet: the list of periods and gaps, and the plan fee's editor.
3. **CI runners in this range**, five tiles: runners in use on average, most runners at once, time at the limit, usual
   wait for a runner (with the slowest 15 %), most jobs waiting at once.
4. **Three charts** with one shared reading line:
   - Runners in use: bars = average jobs running, by project; diamond = most at once; dashed step line = the limit of the plan
     that held in each step, broken where it is not known; a thick cap on a step = at the limit. The scale is jobs, not per cent, so a raised limit is seen as more room; the
     share is in the reading and in the title ("21 % of 40 since the change to Pro on 19 Dec, 60 % of 20 before").
   - Jobs waiting for a runner: bars = most waiting at once, by project; line = average; triangle = a pile built up.
   - Wait for a runner: dots and line = usual wait (median); dotted = the slowest 15 %.
   Steps: an hour for 24 hours, a day for 7 and 30 days (the step rule of the approved Report). A step that is not over
   is pale and hollow; "not recorded before" and "not read yet" are hatched, never zero.
5. **CI runners by project**: runner hours used and share, jobs, pull requests waited for a runner, who started the jobs.
6. **fanin's workers**: the four approved tiles and the approved blocks, unchanged.
7. **What these numbers cover**: counted, not counted, where the times come from, what it costs, forges not measured,
   retention.

"What would make it faster" gets one new kind of cause, "Pull requests waited for a free CI runner", without a
command: fanin cannot change the limit. Its button "Show Capacity" only navigates (P5 holds).

Kept from today's page and the approved Report: every figure and block of Capacity (busy, held, peak, busywait; busy by
host; workers held by kind of work; why ready tasks waited; workers busy over time). Removed: nothing.

## 5. Data model

    owner_settings(scope 'global', key 'ci_plan', value JSON)     -- the table of the plan fee draft (FEE3)
        {"revision": 7,
         "periods": [{"forge":"github","plan":"Free","from":"2026-11-01","jobs":20,"monthly":0,"currency":"USD"},
                     {"forge":"github","plan":"Pro","from":"2026-12-19","jobs":40,"monthly":4,"currency":"USD"}],
         "before": [...] | null}                                   -- the list before the last change: one step of undo
    ci_jobs(job_id INTEGER PRIMARY KEY, forge TEXT, repo TEXT, project TEXT, run_id INTEGER, head TEXT, source INTEGER,
            created_at INTEGER, started_at INTEGER, finished_at INTEGER, seen_at INTEGER) STRICT
            -- started_at 0: not started; finished_at 0: not finished
    ci_collect(forge TEXT, repo TEXT, last_ok_at INTEGER, last_error TEXT, last_error_at INTEGER, read_to INTEGER,
               PRIMARY KEY (forge, repo)) STRICT
    ci_capacity_hourly(hour INTEGER, forge TEXT, project TEXT, source INTEGER, running_seconds INTEGER,
               waiting_seconds INTEGER, arrived INTEGER, started INTEGER, wait_classes TEXT, heads INTEGER,
               head_wait_seconds INTEGER, PRIMARY KEY (hour, forge, project, source)) STRICT
    ci_account_hourly(hour INTEGER, forge TEXT, peak_running INTEGER, peak_waiting INTEGER, run_levels TEXT,
               left_waiting INTEGER, covered_seconds INTEGER, PRIMARY KEY (hour, forge)) STRICT
    ci_capacity_daily, ci_account_daily: the same columns with day in place of hour

**The period** (model.CIPlan): forge, plan, from, to (optional), jobs, monthly, currency, per_usd. A period in the row
is what was typed; "to" is left out for an open period, "per_usd" for USD; no USD figure is stored.

| Rule | How |
|---|---|
| An open period ends the day before the next period of its forge starts | the plan fee's rule (its decision 1), by the same function |
| Overlap is refused, naming both periods and both ways out | "period 2026-12-01 to 2026-12-31 (Free, 20 jobs) overlaps period 2026-12-19 to open (Pro, 40 jobs); end the first on 2026-12-18 or start the second on 2027-01-01"; the editor offers the way out that changes only the period being edited |
| A gap is allowed and means "not known" | days outside every period have no limit (CC-20); the list shows a gap as a row with "Fill" |
| A period in the past is allowed | figures are computed at read time (CC-19); the dry run says what changes |
| A price of 0 is allowed | the one difference to the plan fee, where 0 is refused: "Free" is a plan that was held, a gap is a time nothing is known about |
| Days | calendar days in the reader's zone (the tz of the stats routes), as the plan fee counts; an hour belongs to the day its first instant falls on |
| Periods of different forges | never touch each other; at most 50 per forge |

**Why no stored row bakes in a limit.** Round 1 stored limit_jobs and at_limit_seconds per hour. A period entered
later would then need every old hour rewritten, and after 14 days the jobs to recompute from are gone. Instead the hour
stores **run_levels**: a JSON array in which entry k is the number of seconds exactly k jobs of the forge ran at once.
From it every limit can be applied afterwards, exactly: the time at a limit L is the sum of the entries from L up; the
average in use is the sum of k times entry k over the seconds; the peak is the highest k. Days fold by adding the
arrays. So the limit is only ever read from the periods, by one pure function (model.CIStepAgainst and
model.CIRangeAgainst), and the same hours give other figures the moment a period changes. The share of a range is
runner seconds over limit seconds (jobs times covered seconds, summed over the days that have a plan), which holds
across a plan change.

- source: 1 fanin pull request, 2 other pull request, 3 main branch, 4 other (constants model.CISource*).
- wait_classes: a JSON array of nine counts, waits up to 10 s, 30 s, 1 min, 2 min, 5 min, 10 min, 20 min, 40 min, more
  (model.CIWaitClasses). The usual wait and the slowest 15 % are read from the classes by linear interpolation inside
  the class, in every range, so one code path gives the same number for an hour and a year.
- peak values are maxima over the hour across all projects of the forge, which is why they have a table of their own.
- Derivation is a pure function, model.CICapacityHours(jobs, covered, from, to), like model.SlotHours: the same jobs
  always give the same rows. An hour is recomputed while it has a job that is not finished or was seen after the last
  computation.
- Daily rows (older than 90 days) are UTC days; a plan change inside them is applied at the UTC date. Hours follow the
  reader's zone.

**Shared with the plan fee, not built twice.** The day rules and the price rules (PlanFee.ValidateWith with FeeRules,
where "zero allowed" is a value; EndOf, On, Gaps), the price itself (Subscription, FeeInput, USD(), the currencies, the
rate texts), the month's price with its parts (PlanFee.Month), the
settings table, the store row with revision and undo, the wire number that keeps typed text, the list rows
(periodRows) and the editor (periodEditor) are the plan fee's. This draft adds the forge, the plan name and the jobs.
The cut: the plan fee tasks build these parts so that a second list can call them, and the CI plan tasks CAP1 to
CAP5, CAP16, CAP19 and CAP20 wait for them. The plan fee draft took this up in its fourth round (FEE1: FeeRules,
FEE15: periodRows, FEE16: periodEditor, its concept section 12); fee-changes.md lists the few sentences still missing. The data collection (CAP6 to CAP10) needs none of it and starts at once.

## 6. Collection

- Package internal/cicap (new), loop "cicapacity" in fanind. One pass per forge account:
  1. For each repository of a project on that account: the run list since read_to minus 36 hours
     (repos/{repo}/actions/runs?per_page=100&created=>=...): 1 request.
  2. For each run that is not completed, and each run completed since the last pass: its jobs
     (repos/{repo}/actions/runs/{id}/jobs?per_page=100&filter=all): 1 request. A run whose updated_at did not change
     since the last pass is not read again.
  3. Upsert ci_jobs; set read_to; recompute the touched hours.
- Interval: 2 minutes while a watched repository has an unfinished run or a task of the account is gating
  (cicap.Interval), else 10 minutes (cicap.IdleInterval). GitHub caches these answers for 60 seconds, so a faster
  read gains nothing.
- Cost, from the measured repository (25 finished runs an hour, 3 to 5 runs unfinished at a time): 30 list requests,
  25 job reads of finished runs and 60 to 150 job reads of unfinished runs: **115 to 205 requests an hour for a busy
  repository, 6 an hour for an idle one**. With one busy and seven idle repositories: about 160 to 250 an hour, 3 to
  5 % of the 5,000. The hard cap is 400 an hour (8 %); the reserve of 1,000 remaining requests belongs to the gate.
- When the budget or the reserve stops a pass: ci_collect.last_error says so, "now" turns to "not read since", the
  charts hatch the open hours as "not read yet". When reading resumes, the missed runs are read first (CC-8): their
  job times are facts of the forge, so the history has no hole, only the live view had one.
- Errors: a rate limit, an outage or an unreadable answer ends the pass for that repository with the error stored and
  logged (task_id none, project, forge); the next pass tries again. Three failed passes in a row raise the Health gap
  ci_not_read. Nothing is retried inside a pass.
- First start: recorded_from is the first day with complete readings; the collector fills 7 days back within the
  budget. Before that day the charts are hatched.
- Not collected (said on the page): repositories of the account that no fanin project uses. They share the limit, so
  "in use" is a lower bound. See decision 3.
- Gitea and Forgejo: no collector in this plan. The CI plan, the store and the API are per forge name, so a second
  implementation of forge.CIJobs is the only missing part.

## 7. API, CLI, MCP

| Route (all need the owner) | Does |
|---|---|
| GET /api/v1/settings/ci-plan?tz= | every forge with its periods, gaps, the plan of today and this month's price |
| PUT /api/v1/settings/ci-plan/periods/{forge}/{from} | adds the period that starts on {from}, or replaces it. Body {plan, jobs, to?, monthly_usd \| monthly + currency + per_usd, new_from?} |
| DELETE /api/v1/settings/ci-plan/periods/{forge}/{from} | removes that period |
| POST /api/v1/settings/ci-plan/undo | swaps the list with the one before the last change |
| GET /api/v1/stats/ci-capacity?range=&project=&tz= | now, figures, series, plan_changes, verdict, coverage (CC-12) |

Every write takes ?dry_run=true (validates and answers, stores nothing) and an optional revision (a stale one is 409),
as the plan fee routes do. A write and a dry run answer the **effect**:

    "effect": {"forge": "github", "jobs": 20, "monthly_usd": 0,
               "month": {"month": "2026-12", "usd": 1.68, "currencies": ["USD"], "amount": 1.68,
                         "parts": [{"days": 18, "monthly": 0, "currency": "USD", "monthly_usd": 0},
                                   {"days": 13, "monthly": 4, "currency": "USD", "monthly_usd": 4}]},
               "past": {"from": "2026-12-16", "to": "2026-12-18", "jobs_after": 20, "at_limit_seconds_after": 25920},
               "ended": [], "new_gaps": []}

"past" is present when a day up to today gets another limit; jobs_before and at_limit_seconds_before are absent when
those days had no plan (not known, never 0). The editor shows it as "Changes past figures: 16 – 18 Dec 2026 are counted
against 20 jobs at once (before: not known). Time at the limit in these 3 days: 7 h 12 min."

- CLI: fanin ci-plan [show] | set --forge F --from DAY --plan NAME --jobs N (--usd N | --monthly N --currency CODE
  --per-usd R) [--to DAY] [--move-to DAY] [--dry-run] | remove --forge F DAY [--dry-run] | undo. A worker cannot run it.
- MCP: fanin_ci_plan (read tier and owner tier, read only); fanin_ci_plan_set, fanin_ci_plan_remove (needs confirm or
  dry_run), fanin_ci_plan_undo (owner tier).
- Refusals are the plan fee's texts for days and price, plus four of this feature (CAP1): the forge, a missing or too
  long plan name, and "jobs 0 is not a number of jobs; write how many CI jobs the plan runs at once, a whole number
  from 1 to 1000". A price below 0 is refused; 0 is taken.
- **The cost view** reads the CI plan price from GET /api/v1/settings/ci-plan (forges[].month, periods[].monthly_usd)
  or, in the daemon, from model.CIPlans.Fees(forge), which gives the prices as a plan fee list for the same day walk
  that sums the plan fee. It stores no price and has no editor for it; its link "Change" opens the CI plan sheet.

## 8. States

| State | What is shown |
|---|---|
| Loading | skeletons of the final sizes; the range bar works |
| Offline | the last numbers with "as of 13:58", the banner, "Change…" off with "Off while offline" |
| Read error | one card "Capacity is not readable" with the status, no old number, "Try again" |
| No CI job in the range | the note with cause and next step; "now" and the workers part are drawn; verdict "not known" |
| No CI plan entered | counts and waits; shares and time at the limit "not known"; pill "limit not known"; foot "CI plan: not entered."; button "Enter the plan…" |
| Days without a plan | the limit line breaks over those days with the words "limit not known"; their reading says "No CI plan is entered for this step"; the two tiles say on how many days; the foot names the days; the list shows the gap with "Fill" |
| GitHub not read | the note with the reason and the quota; "now" as dashes with the last reading quoted in words; open hours hatched "not read yet" |
| Recorded since | a note; earlier steps hatched "not recorded before 20 Dec" |
| Sheet, list | two periods; with a gap; empty; saved with Undo; offline |
| Sheet, editor | empty; valid (a later period: the open one ends earlier); in the past (fills the gap: "Changes past figures"); in CHF; refused: overlap with its repair button, same first day, jobs; change and remove; saving; offline |

## 9. Decisions (by recommendation; the owner can overturn each)

1. **Collect jobs, not samples.** Job times from the forge give exact running and waiting counts for any moment,
   afterwards. Rejected: sampling "how many run now" every minute (2 requests a minute per repository, no waiting
   time, a hole for every missed sample).
2. **Poll, no webhook.** A workflow_job webhook would cost no request, but fanind would need to be reachable from
   the forge. Open for later; the store and the views would not change.
3. **Only the repositories fanin works on are counted**, and the page says so. Rejected for now: listing every
   repository of the account (more requests, and it reads repositories fanin was never given).
4. **The limit comes from the CI plan periods the owner enters, per forge account.** GitHub has no call that returns
   the concurrency limit of an account, and none that returns the history of its plans.
5. **One home for the CI plan: the store.** UI, CLI and MCP use the same routes; no config key, no switch, no source
   named. It is one row of the plan fee's owner_settings table with the same revision and undo. Round 1's table
   ci_limits and its migration are gone.
6. **The scale of "Runners in use" is jobs, not per cent.** In per cent a doubled limit looks like half the work.
7. **A common unit for the two piles: hours that work waited.** Runner wait counts, per pull request head, its
   slowest job only, because that is what delayed the head; job hours would overstate it by the number of jobs.
8. **5 % of ready to merged is the line for "bottleneck"** (model.CapacityShareMin), the noise limit the approved
   Report uses for "worse".
9. **No action for the runner cause.** fanin cannot buy runners. The card names the two things the owner can do
   (a larger plan, fewer jobs per push); fanin-1407 (stop the CI of a head the review sent back) already frees runners.
10. **Usual wait and slowest 15 % from classes**, always, so a long range needs no single jobs.
11. **Self-hosted runners do not count against the limit** and are left out; a project that uses only those shows
    "no CI job in this range" with that cause named once such a job is seen.
12. **The Capacity group's question changes** to "Is there enough room to run the work?"; its key stays capacity.
13. **Periods, not a first day only.** A period has a first and an optional last day, so "Free until 15 Dec, nothing
    known for three days, Pro from the 19th" can be said. Rules and words are the plan fee's.
14. **Nothing stored depends on the limit** (section 5). This is what makes a past correction safe and exact, also for
    hours whose jobs are long pruned. Rejected: rewriting stored hours on every change (not possible after 14 days),
    and keeping the limit of the day of collection (the wrong limit would be baked in for good).
15. **No suggested plans or numbers in the editor.** Checked in GitHub's documentation on 2026-12-23: standard hosted
    runners run 20 jobs at once on Free, 40 on Pro, 60 on Team, 500 on Enterprise; Team is 4 USD and Enterprise 21 USD
    per user a month, Free 0; the page read lists no price for Pro. fanin calls no outside service, so such a table in
    the code would go stale silently, GitHub support can raise an account's limit, and Team and Enterprise are priced
    per user. So I cannot say how suggestions would stay current, and the editor offers none: the help text says where
    the figure is ("Actions limits", "Job concurrency limits", row "Standard"; the plan on the billing page). Round 1's
    buttons "20 · GitHub Free" and "40 · GitHub Pro" are removed. New periods start in the currency of the last one.
16. **The price is required and may be 0.** "Free" is a plan that was held; a time nothing is known about is a gap.
    The price is not shown as a cost figure in Capacity; the cost view reads it (CC-21).
17. **The cut with the plan fee:** shared parts are built by the plan fee tasks, the CI plan tasks wait for them, and
    the data collection waits for nothing (section 5, fee-changes.md).
18. **Where it is edited:** the sheet in Capacity stays, as approved. It lists the periods and opens the plan fee's
    editor in the same dialog. A row "CI plan" on the Settings page can open the same sheet later.

## 10. Proof (check/)

check.js (Playwright 1.65.1, axe-core 4.14.1, in the pinned container without network), light and dark, at 360x800,
412x915, 744x1133, 768x1024, 1133x744 and 1280x900: 14 page states, 5 states of the list of periods and 10 of the
editor. Per size it reads every step of every chart by tap or pointer and by keyboard, lets "now" change three times,
opens and closes every help bubble (also those of the editor, which must stay inside the sheet), changes the range
three times and walks every focus stop; after each action it compares the place and size of every marked block, the
page height and the scroll position. The list keeps one size and the place of every part in its states, and so does
the editor. One flow per size starts without a plan: add a past period (the dry run says "Changes past figures", the
first tile gets its share), a price of 0, CHF without a rate refused, jobs 0 refused, a second period (the open one
"now ends on 18 Dec 2026", the table of values names "Free 20 → Pro 40"), same first day refused, overlap refused
naming both periods, the repair button, Cancel, remove with its consequence, Undo, Escape, focus back to the button.

    PASS mockup.html (light): position samples 5580, quality and axe runs 228, help bubbles 498, focus stops 138 | moves 0, sideways 0, small targets 0, axe 0, focus 0, help 0, flow 0, requests 0, errors 0
    PASS mockup.html (dark):  the same counts, 0 findings
    FAIL mockup-broken.html:  moves 19416, sideways 8, small targets 2064, focus 138, help 12 (the copy without reserved sizes, as it must)

930 samples and 0 moves at each of the six sizes. Found by the check in this round and fixed: "Not needed for USD" had
a contrast of 4.2 to 1. From round 1: the two "now" figures wrapped at 360 px; a chart's date field shared its id with
a fill pattern; the verdict sentence changed its height with the range; a card changed its height at 1133 px.
shots/: 290 pictures (29 scenes, 360, 412, 744, 768 and 1280 px, light and dark). Sixteen of the changed views were
looked at one by one, across the sizes; not each of the 290.

## 11. Open

- Gitea and Forgejo collector (CC-17): the API of their Actions was not measured.
- Repositories outside fanin (decision 3) and the webhook (decision 2).
- The plan change as an event on the Development charts: possible once fanin-1323 (event markers by kind) is merged.
- The Report UI itself is not on main yet: the UI slices wait for fanin-1392 and fanin-1390, the sheet also for the
  plan fee's page and editor (FEE15, FEE16, FEE21).
- The plan fee draft was still being written while this round was made (its fourth round, last read at 01:00 on
  2026-12-23, when FEE1, FEE15 and FEE16 already carried their "kept generic" sentences). fee-changes.md names the
  remaining sentences by content, not by line; they have to be checked against its final texts.
- The cost view draft had no concept yet when this round ended; its contract with the CI plan price is section 7.
- GitHub's larger runners have another limit (1,000) and self-hosted runners none; both stay out (decision 11).
- Thresholds to revisit after four weeks of data: 5 % (decision 8), the pile mark at more than 2 jobs, the 2 minute
  interval.

## Added at the approval (2026-12-23)

- The CI plan fee is allocated to projects by their runner seconds in the period (Costs, CO-7); a forge kind without a collector has its fee on the line "Not assigned".
