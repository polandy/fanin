# Costs: what fanin costs and where it belongs

Date 2026-12-23. Status: draft for the owner's approval; nothing is built. Mockup: mockup.html (this directory), one
self-contained file. Checked against origin/main at 71e97012. Every name and figure in the mockup and the pictures is
invented (projects quill, harbor, lantern, ember; providers Cloudbank, Faultline, Lumen).

Owner's wish (2026-12-23): "the statistics also need a part where you see how much cost arises and where it belongs.
Token usage, per project, subscription cost, GitHub plan and so on. From high-level cost one must be able to deep dive
for analyses."

## 1. What the page answers, top down

| # | Question | Where on the page |
|---|---|---|
| 1 | What did it cost in this period, against the period before, and where is the month heading? | the answer card: one sentence, three cells (paid, against before, the month's range) |
| 2 | What is it made of? | "What it is made of": one bar, one row per plan and subscription, API cost on top hatched; the value at API prices beside it, dashed, never added |
| 3 | Where does it belong? | "Where it belongs": project, task, run; also by kind of work, model, provider, kind of token, first time or rework |
| 4 | Is it money well spent? | four tiles (paid per merged pull request, share that went into rework, unused plan allowance, worth against paid), "What the rework was", "Is the plan the right size?" |
| 5 | What can I do? | "What you can do": at most four findings, each with its figure and one link |

## 2. Where it lives, and why

**Its own page under Report: `#report/costs`.** Report's group "Cost and tokens" (approved, fanin-1392) stays the
summary: its five tiles, the chart "Paid for the plan against API prices" and one link "Costs: where the money belongs".
Reasons: (a) Report answers "does fanin work well" in nine groups of equal weight; a cost analysis with its own levels
would outgrow one group. (b) The deep dive needs an address per level, which a group inside a page cannot give.
(c) Settings stay where they are: the plan fee on its page, the CI plan in Capacity; Costs links to both and edits
neither. It is not a fifth entry of the navigation: the four places Inbox, Work, Report, Ask stay.

### Overlaps: what this view replaces, links to, builds on

| Existing or planned | Relation | Detail |
|---|---|---|
| Report, group "Cost and tokens" (fanin-1392) | builds on, links | The five tiles stay. Of its ten blocks, six get their home on Costs and leave the group (table in section 9); four stay. Nothing is deleted without a new home. |
| Report key figure "Cost per merged pull request" (fanin-1318) | builds on | It is the value at API prices (or tokens). Costs shows "Paid per merged pull request" (real money) and names the key figure beside it with the same number Report shows. Two figures, two names, one value each. |
| GET /api/v1/stats/cost, model.ComputeCost (main; FEE23, FEE29 of the plan fee draft) | builds on, changes one rule | It stays the one source of fee, API cost on top, paid and value. This draft changes what "paid" contains (section 4, decision 2) in that one function, so no second calculation exists. |
| Plan fee page `#system/settings/plan-fee` (plan fee draft, queued) | links | The Claude plan row and the finding "work ran at API cost" open it. Costs has no editor for the plan fee and no copy of the setting "when the plan is used up". |
| CI plan periods, sheet in Report, Capacity (CI capacity draft, round 2) | links, reads | The price of the CI plan is read from `model.CIPlans.Fees(forge)`; Costs stores none and edits none. "Change" opens that sheet. |
| Period type of the plan fee (model.PlanFee, FeeRules, periodRows, periodEditor) | builds on | "Other subscriptions" are a third list of the same periods (section 6). |
| Figure page (fanin-1394), range bar (fanin-1384), chart (fanin-1387, fanin-1390) | builds on | Same range bar with its address parameters, same chart drawing, reading line and fixed reading fields. No new chart type. |
| "Prices used" card of statscost.js | links | Costs opens the same list as a sheet; prices stay in fanin.yaml. |
| Budget | not added | The only limit on real money is the plan fee draft's setting "when the plan is used up" with its monthly cap. A second budget would be a second home for the same decision (decision 9). |

**No figure twice with two values:** every amount on Costs comes from ComputeCost and its helpers; the same window gives
the same paid, fee, API cost on top and value on Report, the plan fee page, the CLI and Costs. **No setting with two
homes:** plan fee (its page), CI plan (Capacity), other subscriptions (the sheet "Fixed costs" on Costs, new), prices
(fanin.yaml).

## 3. Requirements

| ID | Requirement |
|---|---|
| CO-1 | Three kinds of amount are kept apart in every answer, table, chart and export: fixed fees (solid), API cost on top (hatched), and the value at API prices (dashed, "no money spent"). The first two add up to "paid"; the value is never added to anything. |
| CO-2 | Paid = every fixed fee known for the days of the period + API cost on top. Fixed fees are the plan fee, the CI plan of every forge account and every other subscription. One function computes it (model.ComputeCost); every surface shows its result. |
| CO-3 | "Paid for the plan" = plan fee + API cost on top. It is what is compared with the value at API prices to judge the plan (plan fee page, "Is the plan the right size?", the chart of Report). It has its own name and field and is never called "paid". |
| CO-4 | A fixed fee counts per calendar day of the reader's time zone: the monthly amount over the days of that month, times the part of the day inside the period (the existing rule of model.PaidUSD). |
| CO-5 | A day outside every period of the plan fee or of a CI plan has no fee: that part is "not known" for those days, named with the number of days, never 0. A day outside the periods of an other subscription means the subscription did not exist: no fee, not "unknown". |
| CO-6 | Amounts are in USD. A fee typed in CHF is converted at the rate typed for its period (the plan fee's one conversion). fanin looks no rate up. |
| CO-7 | Allocation to projects: the plan fee by the share of the value at API prices of the rows the fee covers (the rule of FEE23), over the shown period; a CI plan by the CI runner seconds of each project on that forge in the period; a subscription with a project goes to that project in full; one without a project is not split and stands on its own line "Shared". |
| CO-8 | A part that cannot be split stands on a line "Not assigned" with its reason (no covered row in the period; CI use not read). Nothing is spread by a made-up key. |
| CO-9 | Below a project (task, run) and in the other splits only the plan fee and API cost on top are allocated; CI plan and subscriptions stand on one line "Counted per project only". Every list says "allocated" where a share is allocated. |
| CO-10 | Every list adds up to its total in whole cents. Rows are rounded to cents on their own; the difference to the rounded total is its own line "Rounding difference", never hidden in a row. An entity shows the same amount in every list of the same period and scope. |
| CO-11 | An allocated amount belongs to its period: the weeks of a month add up to the month in total, not per project. The page says so. |
| CO-12 | Unused plan allowance is not allocated and not a cost line: the fee is spread over the work that was done. It is shown apart as an estimate from the weekly usage window, with the word "estimate". |
| CO-13 | Showback, not billing: nobody is charged; the page says it. |
| CO-14 | Scope and split: a scope is any combination of project, task, run, kind of work, model, provider, kind of token, rework class and cost part; a split is one of project, task, run, kind of work, model, provider, kind of token, rework class. One route answers both. |
| CO-15 | Kind of work comes from the phase of a ledger row: build (implementation, nudge), fix round (fix), review (review), analysis (plan, pick), other. One mapping (model.WorkOf). |
| CO-16 | Provider comes from the price entry of the model (new optional key `provider` of a price in fanin.yaml); a model without one is "provider not named". |
| CO-17 | Rework classes are exclusive, first match wins: tokens of a cancelled or failed task; tokens of a failed run; fix rounds; repeated reviews (a review after a fix round of the same task); else "went straight in". |
| CO-18 | Unit costs: paid per merged pull request = paid of the scope over the merged tasks of the scope in the period (all spend, also of work not merged), with the change against the period before; shown beside "at API prices" of fanin-1318. Not shown below a task. |
| CO-19 | The forecast is for the calendar month of the period's last day, always for all projects: fixed fees of the whole month (certain) + API cost on top so far + remaining days times a low and a high daily rate (median and mean of the last 28 days). Shown as a range; the certain part is named. |
| CO-20 | Findings are rules with numbers, no model: work ran at API cost; rework above 10 % of the value; a merged task at 5 times the median; small pull requests on the largest model; under 50 % of the weekly allowance used in every one of the last 4 full weeks; tokens without a price. At most four, in this order, each with one figure and one link. |
| CO-21 | Unknown is shown as unknown: tokens without a price are in no amount and named with their count and models; rows before billing was recorded are named with the day; the period before, when not recorded, gives no change. |
| CO-22 | Other subscriptions: name, provider, optional project, dated periods with price, currency and rate. One home (store row), read and changed through UI, CLI and MCP by the same routes, each change with Undo and a dry run that says what changes. |
| CO-23 | Forges: the CI plan is per forge account; every forge with a period is its own row. A forge kind without a collector has its fee on "Not assigned". |
| CO-24 | Retention: the ledger is kept without limit, so every amount by project, model, kind of work, kind of token and billing can be computed for any period. Task titles, outcomes and the rework class need the task and run facts (400 days): older periods answer the splits by task, run and rework as "not kept". |
| CO-25 | The run level shows the tokens of each kind, the price per million used with the day it is in force from, the value, how the run was billed and its share of the plan fee in the period, and links to the task. |
| CO-U1 | The answer is one sentence in plain words above every number; every term has a help bubble. |
| CO-U2 | One gesture goes down: a tap on a row. The breadcrumb goes up. Split, lens and period stay; the browser's back works; every view has its own address. |
| CO-U3 | Charts: the approved chart (bars from zero, the span rule, the tinted band, the step that is not over). A tap or hover reads a step in both charts at once; "Show only this week" makes it the period. Rows and bars of lists open a level. |
| CO-U4 | Nothing moves when a label, the reading line, the split, the lens, the period or the level changes: fixed heights and reserved fields (proof: check/). |
| CO-U5 | 360, 412, 744, 768 and 1280 px, light and dark, no sideways scroll, targets at least 44 px, keyboard and screen reader (table of values for each chart, live region for the reading), reduced motion. |
| CO-U6 | States drawn: loading, offline (last numbers, changes off), partly read, no plan fee set, read error, empty period. |
| CO-U7 | The list can be downloaded as CSV as it is shown (built in the browser, no route). |

## 4. Every figure, with its formula

Period P = (from, to] in the reader's zone; rows = ledger rows booked in P within the scope.

| Figure (word on the page) | Formula | Source |
|---|---|---|
| Plan fee | sum over the days d of P of fee(d) / days of d's month x part of d in P; fee(d) from the plan fee period that holds d | model.PaidUSD over model.PlanFee (FEE1, FEE23: Cost.FeeUSD) |
| CI plan (per forge) | the same day walk over model.CIPlans.Fees(forge) | CAP1 |
| Subscription | the same day walk over its periods | this draft |
| Fixed fees | plan fee + CI plans + subscriptions, known parts only | Cost.FeeUSD + Cost.OtherFixedUSD |
| API cost on top | sum of row.USD of rows billed credits or metered | Cost.OnTopUSD (FEE23) |
| Paid | fixed fees + API cost on top | Cost.PaidUSD (changed by this draft, CO-2) |
| Paid for the plan | plan fee + API cost on top | Cost.PlanPaidUSD (new name for what FEE23 calls paid) |
| Would have cost at API prices ("value") | sum of row.USD of all priced rows | Cost.APIUSD |
| Worth against paid | value / paid | Cost.Factor |
| Paid, allocated (a project) | own API cost on top + plan fee x value of its covered rows / value of all covered rows + per forge: CI fee x its runner seconds / all runner seconds + subscriptions naming it | model.Allocate (new), used by ComputeCost.ByProject |
| Paid, allocated (task, run, other splits) | own API cost on top + plan fee share by the same value rule | the same function |
| Against the period before | paid(P) - paid(P'), P' = the period of equal length before P, or the one chosen in the range bar | compare of fanin-1316 |
| The month is heading to | low = F + T + r x median, high = F + T + r x mean; F fixed fees of the whole month, T on top so far, r days left, daily on top of the last 28 days | model.CostForecast (new) |
| Paid per merged pull request | paid of the scope / merged tasks of the scope in P | Cost.PaidPerMerge |
| Went into rework | value of rows of the four rework classes / value | model.ReworkOf (new) |
| Unused plan allowance | 1 - mean over the full weeks ending in P of the weekly window's last reading before its reset; x plan fee of P as "about" | plan window peaks (new table) |
| Paying per token instead | value of the rows the fee covers, against the plan fee of P | ComputeCost |
| Rounding difference | cents(total) - sum of cents(row) | computed by the daemon per list |

## 5. FinOps questions, settled

1. **Allocation key for the model plan:** the value at API prices of the covered rows. It is the only measure of use that
   is known per row, and it weighs a large model more than a small one, as the provider's own limits do. Rejected: by
   tokens (a cached token would weigh like an output token), by time (waiting is not use), even split (punishes small
   projects).
2. **"Paid" includes every fixed fee.** Paid per merged pull request without the CI plan would flatter the figure. The
   plan's own sum keeps a separate name (CO-3), because only it may be compared with token value.
3. **CI plan by runner seconds per project.** The plan buys parallel runners; a project uses them by running jobs.
   Without the reading (collector not built, forge kind without one) the fee is "Not assigned", not spread evenly.
4. **Other subscriptions: direct or shared.** The owner says which project it is for. "Shared" is a line of its own:
   splitting an error tracker by token value would be invented precision.
5. **Unused capacity is spread, and shown apart.** The fee is paid whether used or not, so the work done carries all of
   it; a line "unused" among the projects would make the projects look cheaper than they are. The unused share is a
   signal about the plan's size and lives under "Is the plan the right size?".
6. **Rounding:** a visible line, at most a few cents. Rejected: largest-remainder rounding inside the rows, because the
   same project would then show different cents in two lists.
7. **Weeks do not add up per project to the month.** The share of the fee follows the use inside each period. This is
   true to the rule and is said on the page; the totals always add up.
8. **Forecast:** fixed part certain, variable part a range from two plain rates. No model, no seasonality: with a few
   weeks of data anything finer would be noise.
9. **No budget setting.** The plan fee draft already has the one decision about real money beyond the fee (wait, or go
   on up to a monthly cap). A budget warning on fixed fees would warn about amounts the owner typed in. **New proposal
   that can be left out:** none here; if a warning is wanted later it belongs to that setting.
10. **Anomalies:** the finding rules of CO-20, visible as numbers with the task or days behind them.
11. **Currencies:** USD is the unit; CHF at the period's typed rate; the "Fixed costs" sheet shows amount, currency and
    rate as typed.
12. **Runs without a price, data before recording, other forges, days without a period:** CO-5, CO-21, CO-23; all four are
    listed under "What these numbers cover" with counts, and the answer card says how many parts are not known.

## 6. Other subscriptions

A subscription has an identity (id given by the daemon, name, provider, optional project) and a list of periods of the
plan fee's type (first day, optional last day, monthly amount, currency, rate). Rules: the plan fee's day and price
rules through `PlanFee.ValidateWith` with `AllowZero: false` (a subscription that costs nothing has no place in a cost
view); name 1 to 60 characters, unique without regard to case; provider up to 60 characters; project empty or a project
of the config; at most 30 subscriptions.

    owner_settings(scope 'global', key 'subscriptions', value JSON)
        {"revision": 3, "next_id": 3,
         "items": [{"id":"s1","name":"Staging server","provider":"Cloudbank","project":"harbor",
                    "periods":[{"from":"2026-10-01","monthly":12,"currency":"CHF","per_usd":0.9}]},
                   {"id":"s2","name":"Error tracker","provider":"Faultline",
                    "periods":[{"from":"2026-10-01","to":"2026-11-30","monthly":9,"currency":"USD"}]}],
         "before": [...] | null}

Where it is edited: the sheet "Fixed costs" on Costs lists every fixed fee with its home. Plan fee and CI plan rows are
links to their own editors; subscription rows open "Change the subscription". The mockup draws a subscription with one
period; one with several periods shows the plan fee's list rows (periodRows) under the identity fields and edits a period
with the plan fee's editor (periodEditor), as the CI plan sheet does. A changed project applies to all periods of the
subscription.

## 7. Data: what exists, what is new

Checked read-only on a real store (figures stay out of this file):

- Every ledger row has a task; a handful have no run (headless calls). Phases present: implementation, fix, nudge, review,
  plan, pick.
- About one row in a hundred has no price: model names that are aliases without an entry, and every row of one phase.
  They must be named, never priced as 0 (CO-21), and the alias list is the fix.
- The stored `usd_eq` of task and run facts is empty for a large share of rows (a task with one unpriced row has none).
  **Costs therefore sums the ledger, never the facts' usd_eq.**
- The ledger has no provider and (until FEE24) no billing column; the daily ledger rollup (token_usage_daily) has
  project, model and phase but neither task nor billing.
- The reads the page needs (rows of 30 and 90 days, grouped) take tens of milliseconds on the real store. No new
  aggregate is needed for speed.

New or changed:

| What | Where | Why |
|---|---|---|
| store row `subscriptions` | owner_settings (table of FEE3) | CO-22 |
| `provider` on a price entry | fanin.yaml `prices[]`, model.ListPrice | CO-16 |
| TokenRow.Phase | stats read of the ledger | CO-15 |
| Data.CIRunner (runner seconds per day, forge, project) | read from ci_capacity_hourly/daily (CAP9) | CO-7 |
| table plan_window_peak(name, resets_at, used_pct, read_at) | new migration | CO-12: the last reading of a usage window before its reset; the windows themselves are not kept anywhere today |
| Cost.OtherFixedUSD, Cost.PlanPaidUSD, Cost.Parts | model.ComputeCost | CO-2, CO-3 |

**Long term (CO-24).** No new long-term aggregate: the ledger has no retention. Should it ever get one, the daily rollup
must first gain the billing word; that sentence goes into docs/dev/spec/store.md. Rework class and task titles end with
the facts at 400 days, and the page says "not kept" for those splits in older periods.

## 8. API

| Route | Does |
|---|---|
| GET /api/v1/stats/cost-split?range=&from=&to=&tz=&compare=&by=&project=&task=&run=&work=&model=&provider=&kind=&rework=&part=&limit= | the scope's totals, the parts ("made of"), the rows of the split with special lines and the rounding difference, the compared period, coverage notes; with later slices the series, the forecast, the "well spent" figures, the findings and the run detail |
| GET /api/v1/settings/subscriptions?tz= | the list with this month's fee per subscription |
| POST /api/v1/settings/subscriptions | adds a subscription with its first period |
| PUT /api/v1/settings/subscriptions/{id} | name, provider, project |
| DELETE /api/v1/settings/subscriptions/{id} | removes it with its periods |
| PUT, DELETE /api/v1/settings/subscriptions/{id}/periods/{from} | adds, replaces, removes a period |
| POST /api/v1/settings/subscriptions/undo | swaps the list with the one before the last change |
| GET /api/v1/stats/cost | unchanged in shape; gains other_fixed_usd and plan_paid_usd; paid_usd follows CO-2 |

Writes take `dry_run=true` and `revision=`, as the plan fee routes. CLI: `fanin subscription [list] | add | set | price |
remove | undo`. MCP: `fanin_subscriptions` (read and owner tier), `fanin_subscription_set`, `fanin_subscription_remove`,
`fanin_subscription_undo` (owner tier).

Address of the page: `#report/costs[/<k>:<v>]...?range=30d&cmp=prev&by=task&show=paid`, segment keys p project, t task,
r run, w kind of work, m model, v provider, k kind of token, x rework class, c cost part. A tap on a row adds a segment
and is a history entry; split, lens and period replace the entry.

## 9. Report's cost group: what stays, what moves

| Block of the group today (fanin-1392) | After Costs |
|---|---|
| tiles cost per merged pull request, tokens per merged pull request, tokens, spent on cancelled, cache loss | stay |
| paid against list price (chart, FEE43 names it) | stays, titled "Paid for the plan against API prices" |
| tokens by kind against their cost | stays (a token question) |
| tokens per merged pull request (median, top 10 %) | stays |
| "A smaller model would likely do" | stays; Costs' finding links to it |
| cost per day by model with the paid line | moves: Costs, chart 2 split by model |
| by model | moves: Costs, "Where it belongs" by model |
| by project | moves: Costs, "Where it belongs" by project |
| most expensive tasks | moves: Costs, split by task |
| prices used | moves: Costs, sheet "Prices used" (the same list) |
| new line at the top of the group | "Costs: where the money belongs" opens `#report/costs` with the same period |

## 10. States

| State | What is shown |
|---|---|
| Loading | the frame with grey blocks of the final heights |
| Offline | the last numbers, a bar "No connection. These are the numbers of HH:MM; changes are off.", every editing control disabled |
| Partly read | the rows that were read, total "not known", a note which part is missing |
| No plan fee set | fixed fees and paid "not known"; API cost on top and the value shown; a link to the plan fee page |
| Read error | no number ("an old one could be wrong"), the daemon's text, "Try again" |
| Empty period | "No cost is recorded in this period", since when costs are recorded, a way back to 30 days |
| Sheets | fixed costs (list); add (empty, refused in words, valid with "What changes"); change; removed with Undo; prices |

## 11. Decisions (taken by recommendation; the review page lists them for the owner)

1. Costs is a page under Report, not a group and not a nav entry (section 2).
2. Paid contains every fixed fee; "Paid for the plan" is its own figure (CO-2, CO-3).
3. Plan fee by token value, CI plan by runner seconds, subscriptions direct or shared (CO-7).
4. Unused capacity is spread and shown apart as an estimate (CO-12).
5. Rounding is a visible line (CO-10).
6. Below a project only the plan fee and API cost are allocated (CO-9).
7. Rework classes are exclusive, cancelled work first (CO-17).
8. The forecast is a range from two plain rates, fixed part named as certain (CO-19).
9. No budget setting (section 5, point 9).
10. Other subscriptions live in the store row `subscriptions`, edited from the sheet "Fixed costs" (section 6).
11. Provider is a key of the price entry (CO-16).
12. A tap on a chart reads; a tap on a row opens (CO-U3).
13. CSV is built in the browser from the list shown (CO-U7).
14. No new long-term table; the ledger stays the source (CO-24).

## 12. Proof

check/check.js runs in the Playwright container without network at 360x800, 412x915, 744x1133, 768x1024 and 1280x900,
light and dark: sums of every list against its total and of every total against the answer, every row opened down to
the run and compared with the page it opens, positions before and after every interaction, sideways scroll, target
sizes, axe-core, focus, the flows (drill, back, CSV, add, change, remove, undo, refused inputs). A copy with one figure
off and one reserved height removed fails. Results: check/summary.txt. Pictures: shots/ (26 scenes, 5 sizes, 2 schemes).

## 13. Tasks

slices.json with texts/ (COST1 to COST33), consolidation.md (the open tasks), neighbour-changes.md (what the two
neighbour drafts need).
