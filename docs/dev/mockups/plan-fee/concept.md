# Plan fee: the owner edits it in fanin

Status: approved 2026-12-22, with Swiss francs (decisions 10 to 18). Third round, same day: the plan fee has one
home, fanin's store, and no second source to switch to (section 3, decisions 19 to 23); everything else is as approved. Mockup: [mockup.html](mockup.html) (states in the control bar at the top; `?chrome=0` hides
it). Proof: [proof/](proof/). Task texts: [slices.json](slices.json), [texts/](texts/). Amounts, names and dates here
and in the mockup are invented.

## 1. What is asked and what exists

The owner pays a monthly plan fee, and the fee changes over time. Today it is `subscription: [{from, monthly_usd}]` in
fanin.yaml (live reload), read by `model.PaidUSD` for `GET /api/v1/stats/cost` (SF-56 to SF-58). It can only be
changed by editing the file on the control host. Wanted: change it in the web UI and through MCP, with several date
ranges. Fourth round: the page also says what the same tokens would have cost at API prices, and what was really
paid on top when the plan was used up (sections 7 to 9).

Nothing new is invented beside what is planned: the list is one row of the `owner_settings` table (autopilot spec,
"Owner settings"), the page is a child of `#system/settings`, the tools sit in the existing MCP tiers, an
irreversible step uses the one sheet. The word in the UI is **plan fee**; one entry is a **period**. The setting key
is `plan_fee`; the config key `subscription` is taken over once and then retired (section 3).

## 2. The model

A plan fee is a list of periods, in time order:

| Field | Type | Rule |
|---|---|---|
| `from` | day `YYYY-MM-DD` | first day the fee counts; the key of the period, so one period per first day |
| `to` | day, optional | last day, inclusive; absent means open |
| `monthly` | number | the fee a month in the period's currency: above 0, at most 100000, at most 2 decimals |
| `currency` | `USD` or `CHF`, optional | absent means USD; the list of currencies is the one constant `model.FeeCurrencies` |
| `per_usd` | number | the exchange rate, for CHF only: how many CHF one USD cost, so "1 USD = 0.80 CHF" is `per_usd: 0.80`; above 0, at most 1000, at most 6 decimals |
| `monthly_usd` | number | written: the short form of `monthly` with `currency: USD`, valid as before and alone. In an answer: the fee in USD, derived |
| `label` | text, optional | at most 60 characters; shown in the list only |

The field names in one line: `monthly_usd` keeps its name and meaning (the monthly fee in USD), the general form is the
same word with the unit moved out of the name into `currency`, and `per_usd` reads as the sentence it stores, "0.80 CHF
per USD". A period is written either as `monthly_usd: 90` or as `monthly: 72, currency: CHF, per_usd: 0.80`; the API body,
the CLI flags and the MCP arguments all take these four names.

Decisions, each with its reason:

1. **An open period ends the day before the next period starts**, else it runs "until further notice". This is what
   the file meant, so the entries taken over from it mean what they did, and "from 3 January it is 90 USD" is one new period: the
   running one needs no edit. The answer and the page always show the effective last day and say why ("ends when the
   next one starts").
2. **Overlap is refused, naming both periods.** Only a period with a written last day can overlap the next one. The
   refusal names both and both ways out. The page offers the way out that changes only the period being edited
   ("End on 2 Jan 2027" or "Start on 1 Feb 2027") as one button; it never changes another period behind the owner's back.
3. **A gap is allowed and means "no fee known".** Days outside every period have no fee; a window without any covered
   day has no paid figure (absent, never 0, as today). The list shows a gap as a row of its own ("16 Aug 2026 – 31 Aug
   2026 · No fee · No paid figure for these days") with the button "Fill"; the editor warns before a change creates one.
4. **Two periods with one first day are refused.** The message names the period that already starts there.
5. **A period in the past is allowed.** The paid figure is computed at read time, so every past figure follows at
   once. The dry run answers the size of the change ("1 Nov 2026 until today counts as 205.16 USD (was 307.74 USD)")
   and the editor shows it as a warning before Save.
6. **A change in the middle of a month is prorated per day**, by the rule the code has: a day costs its month's fee
   divided by the days of that month. The dry run answers the month of the first day with its parts ("Jan 2027 counts
   as 95.81 USD: 2 days at 180 USD, 29 days at 90 USD a month").
7. **Removing a period** takes effect at once and has Undo. If it changes past figures, the editor says so beside the
   button before it is pressed. The period before it, when open, runs on.
8. **An amount of 0 is refused**, as in the file today. "Nothing was paid" and "not known" must not look the same in
   a value-for-money factor; days that cost nothing get no period.
9. **Which days count.** A period's days are calendar days without a zone. `model.PaidUSD` walks the calendar days of
   the reader's zone (the `tz` parameter of the stats routes, UTC without one) and looks each day's date up in the
   list; a DST day counts whole. So "3 January" starts at midnight where the reader is. The page says the zone in the
   help bubble of "Periods". This is the built behaviour and stays.

10. **A period keeps what was typed: amount, currency, rate.** The USD figure is derived by one function,
    `model.Subscription.USD()` (amount divided by the rate; the amount itself for USD). It is never stored, and no page,
    command or tool computes it: they show the `monthly_usd` the daemon answers. What the owner typed stays comparable
    with the invoice, and there is one place where a conversion can be wrong.
11. **The rate is typed by the owner and belongs to its period.** List prices are USD, so a CHF fee needs a rate to be
    set beside them. fanin fetches none and calls no outside service: a rate that moved by itself would move past
    figures without anyone having changed anything. The rate is fixed for the period; when it changes, the owner adds a
    period or changes this one, and the dry run shows the size of the change like any other change of the past.
12. **A CHF period without a rate is refused, and so is a rate on a USD period.** An assumed rate would be a wrong paid
    figure that looks right; a rate on a USD fee means the currency was forgotten. Both have a fixed text.
13. **Only the editor prefills a rate, and it says so.** When the owner adds a CHF period, the rate field starts with
    the rate of the latest CHF period (by first day), read from `last_per_usd` of the answer, and the hint under it
    reads "Rate as in your last CHF period; check it." Typing in the field removes the note. The CLI and the MCP tools never assume a rate: there, no rate is the refusal of decision 12, because nobody would see a prefill.
14. **A new period starts in the currency of the latest period**, USD when there is none. Nothing changes for a USD
    owner, and a CHF owner does not choose the currency again each time.
15. **Amounts are shown in the currency entered; paid figures are USD.** A CHF period shows "72 CHF a month" with
    "90 USD at 0.80" as the smaller second value, in the list, in "Fee now" and on the timeline. A month whose covered
    days are all in CHF is told in CHF with its USD figure; a month that mixes currencies is summed in USD and says so
    ("130.65 USD · sum of USD and CHF"). Everything that is a paid figure of Report (past changes in "What changes",
    the cost answer) stays USD, Report's one unit.
16. **The rate has wide limits and the editor shows what it means.** Any rate above 0 up to 1000 with at most 6
    decimals is taken, so the same rule fits a later currency. A rate typed the wrong way round (1.25 for 0.80) is a
    valid number, so the editor shows the outcome as soon as the dry run answers: "72 CHF is 90.00 USD a month."
17. **Numbers may be sent as text.** The body takes `monthly_usd`, `monthly` and `per_usd` as a JSON number or as
    the text that was typed, so the daemon words "is not a number" and the page needs no rule of its own.
18. **In answers and refusals a USD amount is always `monthly_usd`**, a CHF amount `monthly`, whichever spelling was
    written. So every refusal text of the approved draft stays word for word for USD.
19. **One home.** The plan fee lives in fanin's store and nowhere else. The page, the CLI, the MCP tools and the cost
    figures read and write that one list. There is no source to choose, to name or to go back to.
20. **The file's entries are taken over once, by fanind, at the first start of the version that has the store list.**
    The owner does nothing and loses nothing. After that `subscription` in fanin.yaml is retired: fanind does not use
    it, and `fanin config validate`, `fanin doctor` and `fanin config reload` say in one sentence that the entry has
    no effect and can be deleted. It never blocks a start.
21. **The file key gets no new fields.** A last day, a name and a fee in CHF exist in fanin only. The former
    requirement PF-4 (`to` and `label` in the file) served two sources and is dropped; its number stays unused.
22. **Undo stays, reset goes.** Undo is about the last change. "Use fanin.yaml again", its dialog, the reset route,
    `fanin plan-fee reset` and the tool `fanin_plan_fee_reset` are gone, with the states "from fanin.yaml" and "file
    changed later", the fields `source`, `file`, `file_changed` and `saved_at`, and the "Overridden" part of a reload.
23. **No connection and a refused command are said in one line over the page**, where the result line with Undo
    already is. The line that named the source was their place; nothing takes its place in the page, so "Right now"
    and "Periods" follow each other directly and no state changes the height of the page.

Limits: at most 50 periods.

### Refusal texts

One function validates (section 4). The texts, word for word; the API, the CLI, the MCP tools and the page show them
as they are (days in ISO form, as the daemon writes them):

| Case | Field | Text |
|---|---|---|
| no calendar day | `from`, `to` | `from "2027-13-01" is not a calendar day; write it as YYYY-MM-DD` |
| last before first | `to` | `to 2027-02-01 is before from 2027-03-15; end the period on or after its first day, or leave the last day empty` |
| no amount | `monthly_usd` | `no monthly fee is written; write monthly_usd: 90 for a fee in USD, or monthly: 72 with currency: CHF and per_usd: 0.80` |
| both spellings | `monthly_usd` | `monthly_usd stands alone as a fee in USD; write either monthly_usd, or monthly with currency and per_usd` |
| unknown currency | `currency` | `currency "EUR" is not known; write USD or CHF` |
| not a number | `monthly_usd` | `monthly_usd "abc" is not a number; write the monthly fee in USD, for example 90 or 89.50` |
| 0 or less | `monthly_usd` | `monthly_usd 0 is not a fee; write the monthly fee in USD above 0. Days that cost nothing get no period` |
| more than 2 decimals | `monthly_usd` | `monthly_usd 89.999 has more than 2 decimals; write whole cents` |
| too large | `monthly_usd` | `monthly_usd 250000 is above 100000; write the monthly fee in USD` |
| CHF without a rate | `per_usd` | `per_usd is missing for a fee in CHF; write how many CHF one USD cost, for example per_usd: 0.80 for "1 USD = 0.80 CHF"` |
| rate on a USD period | `per_usd` | `per_usd 0.8 does not belong to a fee in USD; leave it out, or write the currency the rate is for` |
| rate no number | `per_usd` | `per_usd "abc" is not a number; write how many CHF one USD cost, for example 0.80` |
| rate 0 or less | `per_usd` | `per_usd 0 is not a rate; write how many CHF one USD cost, above 0, for example 0.80` |
| rate with more than 6 decimals | `per_usd` | `per_usd 0.8042137 has more than 6 decimals; write at most 6` |
| rate too large | `per_usd` | `per_usd 2500 is above 1000; write how many CHF one USD cost, for example 0.80` |
| label too long | `label` | `label has 72 characters; keep it to 60` |
| same first day | `from` | `from 2027-01-03 is already the first day of the period 2027-01-03 to open (72 CHF); change that period or pick another first day` |
| overlap | `to` of the earlier or `from` of the later, whichever is being written | `period 2026-12-01 to 2027-01-31 (120 USD) overlaps period 2027-01-03 to open (90 USD); end the first on 2027-01-02 or start the second on 2027-02-01` |
| too many | list | `51 periods are more than 50; remove one you no longer need` |
| unknown period | path | `no period starts on 2027-01-04; the periods start on 2026-09-01, 2027-01-03` (404) |
| changed meanwhile | `revision` | `the plan fee changed since you read it (revision 4, now 5); read it again and repeat the change` (409) |
| nothing to undo | - | `nothing to undo: the plan fee has not been changed yet` (409) |
| setting unreadable | - | `the plan fee setting is unreadable: <cause>; restore the store from a backup (docs/user/operation.md, 'Backup and restore')` (500) |

The four amount texts are the same for a CHF period with `monthly` for `monthly_usd` and CHF for USD (`monthly 0 is not a
fee; write the monthly fee in CHF above 0. Days that cost nothing get no period`). A period inside a text carries its
amount as entered (`72 CHF`). A validation refusal is a 400 with `code: bad_request` and the field in `field`; nothing
is stored.

## 3. Where it lives

### The rule: a setting has exactly one home

This rule is general and goes into the spec (`docs/dev/spec/config.md`, "One home per setting") and the design
concept (`docs/dev/design-concept.md`, section 9) with the first task that needs it:

> A setting has exactly one home: either a key of the config file or a row of fanin's store, never both. No value
> wins over another, no answer and no page names a source, and no command switches the source. When a setting moves
> into fanin, the file key is taken over once, by a start step with a stored mark, and is a moved key from then on:
> fanind does not read it, the config checks say that it has no effect and can be deleted, and it never blocks a
> start. What is undone is the last change, never the move.

"Moved key" is the spec's word for a retired key of this kind: its section "Retired keys" already lists renamed
keys, and those are refused. A moved key is never refused.

[one-source.md](one-source.md) applies the rule to the autopilot's owner settings and to the two project limits.

### The plan fee

- **One store row.** `owner_settings`, scope `global`, key `plan_fee`, value JSON `{revision, periods, before}`. A
  period in the row is what was typed, `{from, to, monthly, currency, per_usd, label}`, and holds no USD figure.
  `before` is the list before the last change (one step of undo, kept across a restart). No row means no fee.
- **Taken over once.** At every start, before the scheduler and the API, fanind runs `owner.TakeOverPlanFee` in one
  store transaction:

  | The mark | The store list | The file's `subscription` | What happens |
  |---|---|---|---|
  | there | any | any | nothing: taken over once, never again |
  | none | none | valid entries | the list is stored (revision 1, no `before`), the mark is written, the event `plan_fee_taken_over` says "2 periods taken over from fanin.yaml; the subscription entry can be deleted" |
  | none | none | no entry | the mark is written; nothing else |
  | none | a list | any | the mark is written; the list in fanin stays as it is |
  | none | none | an entry `Validate` refuses, or one that cannot be read | no list and no mark are written; the event `plan_fee_takeover_refused` and an error line in the log carry the sentence below; the start goes on; the next start looks again |

  The mark is the row `owner_settings`, scope `global`, key `plan_fee_taken_over`, value `{at, periods}`. The file is
  taken over whole or not at all: no valid half of an invalid list is stored. The step never changes the file.
- **Retired (a moved key).** From that version on fanind does not use `subscription`. The loader accepts the key in any shape, so
  no entry can refuse a start or a reload. While the key is in the file, `fanin config validate` and `fanin doctor`
  print one warning, and the answer of a reload carries it: `the subscription entry in fanin.yaml has no effect and can be deleted: the plan fee is kept in fanin ('fanin plan-fee')`. A change of the entry is no changed key of a reload.
  Not taken over: `the subscription entry in fanin.yaml was not taken over: <the refusal>; enter the fee with 'fanin plan-fee set' and delete the entry, or correct the entry and restart fanind`.
- **Undo.** Every write (set, remove) keeps the list before it; Undo swaps the two, so a second Undo is a redo. It is
  offered in the result line of the page for the last change and as a command. The take-over leaves nothing to undo.
- **Fail closed.** A row that cannot be read or parsed is an error: the read route and `GET /api/v1/stats/cost`
  answer 500 with the text above. Nothing is computed from the file.
- **Trace.** Every write logs the event `plan_fee_set` with its actor and one line (`2 periods -> 3 periods, from 2027-03-15 60 USD`, or for CHF `... from 2027-03-15 60 CHF at 1 USD = 0.80 CHF`).

## 4. One validation; routes, CLI, MCP

`model.PlanFee` (new file `internal/model/planfee.go`) holds the type, `Validate`, `With`, `Without`, `EndOf`, `Gaps` and
the fee of a day. For the currency it holds the list `FeeCurrencies`, `Subscription.USD()` (the one conversion),
`FeeInput.Fee()` (what any surface received becomes amount, currency and rate, or a refusal), `LastRate` and
`FormatRate`; `PaidIn` beside `PaidUSD` sums a window in its one currency. `internal/owner/planfee.go` holds the writes, undo and the effect of a dry run, `internal/owner/planfee_takeover.go` the take-over. The
take-over calls the same `Validate`, so a file entry is refused with the same words. Routes, CLI,
tools and page call the daemon and hold no rule.

| Route (all need the owner) | Does |
|---|---|
| `GET /api/v1/settings/plan-fee?tz=` | the list |
| `PUT /api/v1/settings/plan-fee/periods/{from}` | adds the period that starts on `{from}`, or replaces it. Body `{to?, monthly_usd \| monthly + currency + per_usd, label?, new_from?, revision?}`; `new_from` moves the first day |
| `DELETE /api/v1/settings/plan-fee/periods/{from}` | removes that period |
| `POST /api/v1/settings/plan-fee/undo` | swaps the list with the one before the last change |

Every write takes `?dry_run=true` (validates and answers, stores nothing) and an optional `revision` (a stale one is
409). Every route answers the same body:

```json
{"revision": 5, "tz": "UTC", "can_undo": true,
 "currencies": ["USD", "CHF"], "last_per_usd": {"CHF": 0.8},
 "periods": [{"from": "2026-09-01", "ends": "2027-01-02", "ends_by": "next", "monthly": 180, "currency": "USD", "monthly_usd": 180, "label": "Team plan", "state": "now"},
             {"from": "2027-01-03", "monthly": 72, "currency": "CHF", "per_usd": 0.8, "monthly_usd": 90, "label": "Solo plan", "state": "ahead"}],
 "gaps": [], "now": {"monthly": 180, "currency": "USD", "monthly_usd": 180, "label": "Team plan"},
 "month": {"month": "2026-12", "usd": 180, "currencies": ["USD"], "amount": 180, "days_without_fee": 0},
 "next": {"day": "2027-01-03", "monthly": 72, "currency": "CHF", "monthly_usd": 90},
 "effect": {"monthly_usd": 90,
            "month": {"month": "2027-01", "usd": 95.81, "currencies": ["USD", "CHF"],
                      "parts": [{"days": 2, "monthly": 180, "currency": "USD", "monthly_usd": 180}, {"days": 29, "monthly": 72, "currency": "CHF", "monthly_usd": 90}]},
            "past": {"from": "2026-11-01", "before_usd": 307.74, "after_usd": 205.16},
            "ended": [{"from": "2026-09-01", "ends": "2027-01-02"}], "new_gaps": []}}
```

`ends_by` is `to`, `next` or absent (open); `state` is `past`, `now` or `ahead`; `effect` is present on a write
and a dry run. Every period, `now`, `next` and each part carry the amount as typed (`monthly`, `currency`, and `per_usd`
for CHF) and the derived `monthly_usd`. `month.currencies` are the currencies of the covered days; `month.amount` is
the sum in that currency and is present only when there is exactly one, `month.usd` is always the sum in USD.
`currencies` is the list a client may offer, `last_per_usd` the rate of the latest period per currency (the editor's
prefill), `effect.monthly_usd` the USD figure of the period being set. The page draws these values and derives nothing
(design concept P2).

**The cost answer** (`GET /api/v1/stats/cost`) keeps USD for `paid_usd`, the list price and the factor. Each entry of
`subscription` gains `monthly`, `currency` and `per_usd` beside the derived `monthly_usd`. `paid_in: {currency, amount}`
is added only where every covered day of the window is in one currency other than USD: the same days' fee in that
currency, with the same share as `paid_usd`. A window of USD days, or of both, has no `paid_in`, so nothing changes
for a USD owner.

**CLI** `fanin plan-fee`: `show [--json]` (default), `set --from DAY (--usd N | --monthly N --currency CHF --per-usd R) [--to DAY] [--label TEXT] [--move-to DAY] [--dry-run]`,
`remove DAY [--dry-run]`, `undo`. Each prints the result line the page shows ("Saved: 90 USD a
month from 2027-01-03.", for CHF "Saved: 72 CHF a month from 2027-01-03 (90 USD at 1 USD = 0.80 CHF).") and the effect
lines; a refusal is the daemon's text and exit 1. `show` prints a CHF period as `72 CHF (90 USD at 1 USD = 0.80 CHF)`.
The flags are the four field names (`--usd` is `monthly_usd`) and are sent as typed; the command holds no rule.

**MCP.** Read tier (`internal/apimcp`): `fanin_plan_fee` (no arguments beside `tz`), read-only. Owner tier
(`internal/ownermcp`): the same `fanin_plan_fee`, and `fanin_plan_fee_set` (`from, monthly_usd | monthly + currency + per_usd, to?, label?, move_to?, dry_run?`;
idempotent), `fanin_plan_fee_remove` (`from, confirm, dry_run?`; destructive), `fanin_plan_fee_undo`. The destructive one refuses without `confirm: true` unless `dry_run` is set
(conventions 7 and 8). No write tool exists in the read or the queue tier, the queue token opens none of the routes,
and a worker's settings deny `Bash(fanin plan-fee *)` and the three write tools, as they deny `fanin answer`.

## 5. The page

**Where.** `#system/settings/plan-fee`, up link "‹ Settings". Three ways lead there: the Settings row "Plan fee" with
its state in one line ("180 USD a month · 90 USD from 3 Jan 2027", for CHF "144 CHF a month (180 USD) · 72 CHF from
3 Jan 2027") and "Change"; the link "Change the plan fee" under
"Paid against API prices" on Report (and in "Prices used"); and "Set the plan fee" in the state without a fee. Until
Settings exists, the built Stats cost card carries the link.

**What is on it**, top to bottom (side by side from 1100 px). The page says nothing about where the list is kept:
there is one place, so there is nothing to say.

1. **Right now**: three cells, Fee now, This month (the prorated amount of the calendar month), Next change; under
   them a timeline of seven months around today, a picture of the list and never the only place of a fact.
2. **Periods**: the list in time order, oldest first, as on the timeline. A row has the days, the
   amount, a state pill ("now" in green, "starts in 12 d", "ended"), the name and why it ends, and one button,
   "Change". A CHF period has its USD figure and rate as a second, smaller line under the amount ("90 USD at 0.80"),
   which makes that row one line taller; a USD row is as approved. A gap is a row with "Fill". "Add a period" is the page's one primary button.
   Under it every row has its figures: Paid, At API prices, Saved (section 7).
3. **Plan against API prices** (under "Right now"): this month so far in four rows, the verdict, the state of the
   plan, how complete the figure is, "Tokens and prices" and "Trend in Report" (sections 7 and 8).
4. **When the plan is used up** (under "Periods"): the setting in one sentence with "Change" (section 8; a proposal).

**The editor** is the one sheet (bottom on phone and tablet, centred from 1100 px), three pairs of fields: First day and
Last day with one hint slot that repeats the days in words ("From 3 Jan 2027, until further notice."); Fee per month
and Currency (one choice per currency, USD and CHF side by side, one tap); Exchange rate and Name with one hint slot;
then the block **What changes**, then Cancel and Save period. The rate is written as people know it, "1 USD = [0.80]
CHF", in one box. **The rate field is always there.** For USD it is off and reads "Not needed for USD"; choosing CHF
turns it on in the same box, so no field and no button moves. That is better than a field that appears: the owner
sees before the tap that a rate belongs to CHF, and the sheet has one height. The hint slot under it says for USD "The
monthly price as on your invoice.", for CHF "Report counts in USD: type the rate from your statement.", and with the
dry run's answer "72 CHF is 90.00 USD a month.", plus the prefill note of decision 13. "What changes" is the dry run of
the daemon, asked 300 ms after the last key: warnings first (past figures, a new gap), then the month, then which
period ends earlier. A refusal stands there in the daemon's words with its repair button, the named field is marked,
and Save is off. In "Change the period" the block "Remove this period" follows under a rule, with its consequence in
words before the button. Removing and saving act at once with Undo in the result line. Nothing on this page asks first.

**No connection, and a command the daemon refused** (a stale revision on Undo) are one line over the page, above the
tab bar on a phone and at the lower edge on a desktop, with its one button ("Try again", "Read again"). It is the
place of the result line and lies under an open sheet. Without a connection every acting control is off as well, and
the header says "Offline since 14:02".

**Words a newcomer reads.** Five help bubbles in the editor and two on the page explain: what a period is and that
the fee counts per calendar day in the reader's zone; first day ("as on the invoice; a day in the past is allowed");
last day ("leave it empty when you do not know an end"); fee per month; exchange rate ("How many Swiss francs one US
dollar cost when you paid ... Your card or bank statement shows it next to the charge. If it shows only the two
amounts, divide the francs by the dollars. The rate stays fixed for this period; fanin never looks one up."); name. A bubble explains only, lies over the
page, opens one at a time and closes with Esc or a tap outside.

**States** (all in the mockup): two periods, one period, with a gap, a CHF period, mixed currencies, no fee, loading
(skeletons in the shape of what comes), read error (one card, nothing old), offline (the line over the page,
every acting control off, typed text kept), saved with Undo, refused; in the sheet: empty, valid, in CHF, in the past,
overlap, same day, 0 USD, no rate, change and remove, saving, offline. "Where it is found" shows the
Settings row and the Report tiles for USD and for CHF: the paid tile stays USD and names the CHF sum in its small line
("USD paid · real spend · 102.19 CHF").

**Nothing jumps.** Reserved places: the three cells, the two hint slots, the
rate field (in its place for every currency), the block "What changes" and the button row have fixed sizes; a list row has a fixed least height; the sheet, the
bubbles, the result line and the line for no connection lie over the page, so the page is as high offline as online. The list is the last part of the page, so a new row moves nothing
else. 12 px lie between a field or a text and the buttons under it, 8 px between buttons; every target is 44 px, the
two buttons of the editor 52 px. The date fields are the browser's own, so their format follows the browser; the
hint slot under them repeats the days in fanin's format.

## 6. Proof

`proof/check.js` opens the mockup with Playwright at 360x800, 412x915, 744x1133, 768x1024 and 1280x800 in light and
dark. It compares the place and size of every marked part between the page states and between the sheet states,
plays a live flow (open, type, verdict, USD to CHF and back with the refusal for no rate and the USD figure of the CHF
fee, three more refusals, repair by the button, save, undo) and opens every help bubble by tap and by keyboard. The result names the samples and moves of each viewport, 744x1133 among them. With the line for no connection or a refusal on screen the page must be as high as without it, and the line must be inside the screen with its button. It also asserts no sideways scroll of the page or inside an element, 44 px targets, the 12 and
8 px distances, zero axe findings, no request and no script error. `proof/break.js` makes a broken copy without the
reserved places (the rate field of a USD period has none there), with a 4 px button gap, a 36 px field and a row wider than a phone; the check fails on it in each
of these groups, and on a line for no connection that takes a place in the page. Since the fourth round it also compares the page between the states of the plan (on the plan, waiting, at API cost, back on the plan, another provider, not known, tokens without a price, stale prices, a plan that costs more), checks the two new sheets in their states, asserts the three amounts by word, mark and figure, and plays: tokens of a period, choose "go on", a refused limit, save, Undo. Results: `proof/result-light.json`, `result-dark.json`, `result-broken.json`, `summary.txt`.

## 7. What the tokens would have cost

The owner's question on this page is "does the plan pay off?". The answer needs three amounts, and they must never
be mixed up:

| Word on every surface | What it is | Mark | Field |
|---|---|---|---|
| **Plan fee** | the fee of the days, counted per calendar day (section 2) | solid square, accent | `fee_usd` |
| **API cost on top** | real money beside the fee: work that ran at API cost (section 8) | hatched square, amber | `on_top_usd` |
| **Would have cost at API prices** | no money spent: the same tokens at the published API prices | dashed outline, muted | `api_usd` |

"Paid in total" is the first two added. The third is never added to anything. The words "list price", "value for
money" and "hypothetical" leave the UI: Report, Stats, the CLI and the Plan fee page all say "API prices" and "no
money spent", so the same figure has the same name wherever it shows.

**One calculation.** Main already computes all of it: `model.ComputeCost` (`internal/model/stats_cost.go`) with
`APIUSD`, `PaidUSD`, `Factor`, the split by model and kind of token, the unpriced tokens and the series. The Plan
fee read route calls that function for "this month so far" and once per period and puts the result into its
answer; the page draws it and computes nothing. A test asserts that the value of a period equals the answer of
`GET /api/v1/stats/cost` for the same days (PF-24), so Report and this page cannot differ.

**The card "Plan against API prices"** stands under "Right now" and answers for this month so far: the four rows
(Plan fee, API cost on top, Paid in total, Would have cost at API prices), one sentence as the verdict ("The plan
saved you 813.46 USD so far: the tokens were worth 7.4× what you paid." or "The plan cost you 31.44 USD more than
API prices so far: ..."), the state of the plan (section 8) and how complete the figure is. Every part has a fixed
height, so a longer sentence moves nothing.

**Every period** carries the same three figures in its row: Paid, At API prices, Saved (or "Cost more"). A period
in CHF shows them in CHF with the USD figure below, converted with the rate of that period; this month does the
same when all its days are in one currency. A period that has not started says "No figures yet"; a gap says what
its tokens would have cost and that no fee was set.

**How complete.** Tokens of a model without a price are named ("4 % of the tokens have no price
(claude-haiku-5-5)"), are never counted as 0, and turn the verdict into "at least". Prices checked more than 30
days ago are said (section 9).

**On demand: "Tokens and prices".** A sheet lists, per model, the four kinds of token (input, cache write, cache
read, output) as "tokens × price = USD", the day the price is in force from and the day it was checked, the models
without a price, and the sum, which is the figure of the card. A native select switches between this month and
each period. It reads `GET /api/v1/stats/cost` for those days (`by_model` with `kinds`, `prices`); no new route.

**Help.** The "?" beside the card's title explains "API prices" for a newcomer: the same models are sold as a
plan with a fixed fee and through the API at a price per token; fanin multiplies the tokens by those prices;
nobody paid that amount.

**The trend lives in Report.** "Does the plan pay off over time" is a chart, and charts, range presets and steps
(day, week, month) are Report's, approved there (Report concept, sections 17 and 18). The Plan fee page draws no
chart; its link "Trend in Report" opens Report's Cost chart "Paid against API prices" with the range of this
month. That chart follows Report's rules: bars from zero for what was paid per step (the fee solid, API cost on
top hatched on it), the API value as hollow dots on a dashed line because it is not money, the title computed as
a finding, one reading line, the table under it. The mockup's view "The trend in Report" shows it.

On the plan fee page "paid" always means plan fee plus API cost on top: paid for the plan. The cost view (Costs) counts the CI plan and other subscriptions into "paid" and keeps this sum under the name "paid for the plan" (PlanPaidUSD, plan_paid_usd); the plan fee page reads that field once other fixed fees exist.

## 8. Plan used up: API cost on top

### What a run really tells (read on 2026-12-22)

Sources: the Claude Code documentation at code.claude.com (costs, usage credits, status line, headless output,
hooks, authentication) and fanin's code on origin/main.

| Signal | Says | Verdict |
|---|---|---|
| The account's usage credits ("keep working past your plan's usage limit", with an optional monthly spend limit, set in the account) | that work past the limit is billed on top | this is what "switched to API cost" is; it is switched on in the account, not by fanin |
| Status line `rate_limits.five_hour` / `seven_day` with `used_percentage` and `resets_at` | how full the plan's windows are; present only for a plan login, after the first answer | **reliable for "on the plan"**; fanin's status line command gets it and drops it today |
| A window at 100 % while tokens keep arriving before `resets_at` | that the run works past the limit | **derived, not stated**: no field says "this request was billed on top". fanin marks it as derived |
| Status line `cost.total_cost_usd`, headless `total_cost_usd` | an estimate at list price, "may differ from your actual bill", on a plan "isn't your bill" | **not usable** as money paid |
| Transcript and SDK usage (`input_tokens`, `cache_creation` by 5 m and 1 h, `cache_read`, `output_tokens`, `service_tier`) | the tokens | reliable for tokens; **says nothing about billing** |
| `ANTHROPIC_API_KEY` in the environment of a headless call ("in non-interactive mode the key is always used when present") | that the call is billed on the key | **reliable**, and fanin controls that environment |
| The "limit reached" notice in the pane (`internal/runtime/quota`) and the usage command of a kind (`Reading`) | that the plan is used up and when it resets | reliable for "waiting"; built (GH-64 to GH-69, QD-1 to QD-9) |
| A `rate_limit_event` with `overageEnabled` in the stream output | possibly the direct answer | **not confirmed**: only seen in a summary, not in the documentation's text. Not used until a recorded stream shows it |
| Hook matchers `rate_limit`, `billing_error` | that a run stopped on a limit or on billing | usable as a second sign of "used up"; not needed for the first version |

What fanin stores today: tokens per run and phase (`token_usage`), the limit events (`model_quota_limited`,
`model_quota_planned`, `model_quota_fallback`, `model_quota_warning`), the holds until the reset. It has no word
for how a token was billed and no setting for going on at API cost: at the limit it waits.

**No signal gives the amount billed.** The on-top figure is therefore fanin's own count: the tokens booked as
on top, at the API prices of fanin.yaml. The page says so ("counted by fanin at API prices; your statement is
what counts").

### What fanin records from now on

Every row of the token ledger gets a billing word (`model.Billing`):

| Billing | When | Counts as |
|---|---|---|
| `plan` | a plan login whose windows are below 100 % | covered by the fee |
| `credits` | a plan login with a window at 100 % and tokens arriving before the reset (derived) | API cost on top |
| `metered` | a worker kind that pays per token (`billing: metered` in worker-kinds.yaml: an API key or another provider), or a headless call with an API key in its environment | API cost on top, at that model's price in fanin.yaml |
| `unknown` | every row before the version that records it, and a run whose status line carried no window | covered by the fee, and named |

Rows before that version stay `unknown` for ever: fanin does not guess backwards. The page says "Not known for
runs before <day>" with the first recorded day, and counts API cost on top from that day.

### The states of the page

| State | Pill | The line under it |
|---|---|---|
| Plan with room | On the plan | All work this month ran on the plan. It was never used up. |
| Used up, fanin waits | Waiting for the reset | Plan used up at 14:10. fanin waits for the reset at 18:00: no cost. Waited 6 h 40 min in 3 stops this month. |
| Used up, at API cost | At API cost (amber) | Plan used up since 20 Dec, 16:40. Work goes on at API cost: 41.20 USD so far, on top of the fee. The plan resets on 23 Dec, 09:00. |
| Mixed month, back on the plan | On the plan | Back on the plan since 21 Dec, 18:00. From 20 Dec, 16:40 until then work ran at API cost: 41.20 USD on top of the fee. |
| Another provider | On the plan | 12.60 USD went through another provider (opencode) at its own price: real money on top of the fee. |
| Not known | Partly not known (dashed) | Not known for runs before 20 Dec 2026: fanin did not record then whether a run was on the plan. |

Waiting costs no money but time: the hours between a `model_quota_limited` event and the resume are summed per
month and said in the line. The pill, the line and the amber figure in the row "API cost on top" change; no part
moves.

### Paid means fee plus on top

Every total that claims "paid" counts real cost. What changes in `ComputeCost`:

| Field | Today | Then |
|---|---|---|
| `FeeUSD` (new) | | the prorated fee, what `PaidUSD` is today |
| `OnTopUSD` (new) | | the API value of the rows billed `credits` or `metered` |
| `PaidUSD` | the fee | fee + on top; present when a fee day is covered or something was paid on top |
| `Factor` | API value / fee | API value / paid: a month at API cost is worth less against what was paid |
| `PaidPerMerge` | fee / merges | paid / merges |
| `ByProject`, `ByModel`, `Top` paid | share of the fee by API value | the group's own on-top cost plus its share of the fee by the API value of its plan rows |
| `Series` | paid line = fee per bucket | fee and on top per bucket, apart |
| `APIUSD`, tokens, unpriced | | unchanged: all tokens, whoever paid |

### The setting (a new proposal; it can be left out)

fanin has no setting for this today. The smallest one:

- **Default: wait for the reset.** Nothing changes for an owner who never opens the sheet.
- **Go on at API cost, up to a limit per calendar month** (USD, above 0; no limit is not offered).
- **One home:** the row `api_cost` of `owner_settings`, `{revision, mode: wait|go_on, monthly_cap_usd, before}`,
  with Undo, by the pattern of the plan fee. No config key.
- **What fanin can do with it:** it decides whether it starts and continues work while a window is at 100 %. In
  "wait" it holds, as today; a run that is seen at API cost although the setting says wait is held at once and
  reported (`api_cost_unwanted`). In "go on" it works until this month's on-top figure reaches the limit, then
  holds and says so (`api_cost_cap_reached`).
- **What it cannot do:** switch the account's usage credits on or off. The sheet says it: "Your Claude account
  must allow it too (usage credits). Set the same limit there: it is the hard stop."

The card "When the plan is used up" under the periods shows the setting in one sentence with "Change"; the sheet
has the two choices, the limit, "What changes" and Save with Undo. Tasks FEE35 to FEE38, FEE44 and FEE42 build it;
without them the page has no such card, fanin waits as today, and everything else stands.

## 9. Prices

**Checked on 2026-12-22** against the official pricing page (platform.claude.com, "Pricing"), USD per million
tokens:

| Model | Input | Cache write 5 m | Cache write 1 h | Cache read | Output | Example config on main |
|---|---|---|---|---|---|---|
| Claude Fable 5.2 | 8 | 10 | 16 | 0.20 | 40 | **no price** |
| Claude Opus 5.6, 5.5 | 4 | 5 | 8 | 0.20 | 20 | 4 / 5 / 0.2 / 20: the same |
| Claude Sonnet 5.6, 5.5 | 2 | 2.50 | 4 | 0.10 | 10 | 2 / 2.5 / 0.1 / 10: the same |
| Claude Haiku 5.5, prompts up to 100k tokens | 0.10 | 0.125 | 0.20 | 0.01 | 0.50 | **no price** |
| Claude Haiku 5.5, prompts over 100k tokens | 0.50 | 0.625 | 1 | 0.05 | 2.50 | cannot be written |

Differences:

1. **Haiku and Fable have no price and no alias**, although the worker kinds of the example list both and the
   picker runs on haiku. Their tokens are "without a price" today. FEE32 adds them.
2. **The 1-hour cache write rate cannot be written** (one `cache_write` per model). A kind with `cache_ttl: 1h`
   is priced at the 5-minute rate: its cache writes are counted 37.5 % too low. FEE33 and FEE34 add the rate and
   keep the 1-hour tokens apart.
3. **Only Haiku 5.5 has a long-prompt rate, per request.** The ledger keeps a run's phase, not a request, so it
   cannot be applied. Haiku is priced at the lower rate and the page says "at least" for it. Not in this
   proposal.
4. **No `checked` day per price**: the field exists (`Price.Checked`), the example carries the day only in a
   comment. FEE32 writes it per row.
5. Batch (−50 %), fast mode (Fable 16 / 80, Opus 8 / 40) and US-only inference (×1.1) are not used by fanin's
   workers and are not modelled.

No live config was changed.

**The home of the prices is fanin.yaml, and stays there.** By the rule of section 3 a setting has one home; the
question is which. Prices are not a preference of the owner: they are public data of the provider, the same for
every installation, dated, with four or five figures per model. They are better kept by a task that reads the
pricing page than typed on a phone, a wrong figure there needs a review, not an Undo, and a new installation
gets them with the example. So the file is the one home, there is no editor and no store row, and the page only
reads: "Prices: the published API prices in fanin.yaml, last checked 22 Dec 2026."

**An outdated price is visible.** A price is stale when its `checked` day is missing or older than 30 days
(`model.PriceStaleDays`). A model that has tokens and no price is always named. Both show on the card (the amber
line), in the sheet, in "Prices used" of Report, and as a line of `fanin doctor`.

## 10. Not in this proposal

- **An editor for prices** (section 9), automatic price updates, and automatic exchange rates: fanin calls no
  outside service; the owner types the rate of each CHF period (decision 11).
- **The amount on the provider's statement.** No signal carries it; on top is fanin's count at API prices.
- **The long-prompt rate of Haiku**, batch, fast mode and regional rates (section 9).
- Currencies other than USD and CHF, an invoice import, and a fee per project (the fee is split by API share).
- The price of the CI plan of a forge account (GitHub Free, Pro, ...): it has its own dated periods with the same rules, kept in the store row "ci_plan" (CI capacity). The cost view adds the two; neither list stores the other's amounts.

## 11. Requirements

Daemon requirements are the new area `PF` (`docs/dev/scenarios/PF-plan-fee.md`), each with a Go test that cites it;
render requirements are `UI-F<n>` under "Plan fee" in `docs/dev/scenarios/UI-web-ui-render.md`.

| ID | Requirement |
|---|---|
| PF-1 | A day inside a period has that period's fee; the last day counts; an open period ends the day before the next one starts |
| PF-2 | A day outside every period has no fee; a window without a covered day has no paid figure, never 0 |
| PF-3 | Every invalid list is refused with its fixed text and changes nothing |
| PF-4 | (not used: `to` and `label` in fanin.yaml served two sources; decision 21) |
| PF-5 | The plan fee is one store row; the page, the CLI, the MCP tools and the cost answer read that list; no row means no fee, whatever the file says |
| PF-6 | The file's entries are taken over once at a start: stored with the mark and the event; with the mark never again; a list already in fanin stays; invalid or unreadable entries write no list and no mark, are reported, and the start goes on |
| PF-7 | `subscription` in the file never refuses a start or a reload and changes no figure; validate, doctor and the reload answer say the one sentence while it is there |
| PF-8 | Undo swaps the list with the one before the last change; a stale revision is refused; without an earlier list there is nothing to undo |
| PF-9 | An unreadable setting is an error on the read route and on the cost answer; nothing is computed from the file |
| PF-10 | A dry run stores nothing and answers the effect: the month with its parts, the past change, periods that end earlier, new gaps |
| PF-11 | Every route needs the owner; the queue token and a worker are refused |
| PF-12 | `fanin plan-fee` sends what the routes take and prints the daemon's words |
| PF-13 | The MCP tools are classified, the destructive ones need `confirm` or `dry_run`, and answer as the CLI does |
| PF-14 | Every write logs `plan_fee_set` with actor and change |
| PF-15 | A fee is an amount in USD or CHF; `monthly_usd` alone means what it meant; the USD figure of a CHF fee is the amount divided by its rate, derived in one function and stored nowhere |
| PF-16 | A CHF period without a rate, a rate on a USD period, an unknown currency, both spellings and a bad rate are refused with their fixed texts and change nothing |
| PF-17 | Every answer carries amount, currency and rate as typed with the derived `monthly_usd`; a month in one currency carries its sum in it, a mixed month is summed in USD and names its currencies |
| PF-18 | The read answer names the currencies and the rate of the latest period per currency; no write assumes a rate |
| PF-19 | The cost answer keeps USD; `paid_in` is present only where every covered day is in one currency other than USD |
| PF-20 | `PaidUSD` is fee plus API cost on top in every total that says paid (the total, per merge, the factor, the shares of projects, models and tasks, the series); `fee_usd` and `on_top_usd` are given apart |
| PF-21 | Every token row carries its billing: `plan`, `credits`, `metered` or `unknown`; rows from before the version are `unknown` and are never reclassified |
| PF-22 | `credits` is derived from a plan window at 100 % with tokens arriving before the reset, and the answer marks it as derived; no estimate field of the worker is read as money |
| PF-23 | `unknown` rows count as covered by the fee; the answer names their tokens and the first day billing was recorded |
| PF-24 | The plan fee read answer carries the value (fee, on top, paid, API value, difference, factor, unpriced) for this month so far and for every period, computed by `ComputeCost`; it equals the stats cost answer for the same days |
| PF-25 | Tokens without a price are named with their models and never counted as 0; with any, the difference is "at least" |
| PF-26 | A price is stale when `checked` is missing or older than `model.PriceStaleDays` (30); the cost answer, the plan fee answer and `fanin doctor` say so |
| PF-27 | A worker kind with `billing: metered` books every row on top; a headless call with an API key in its environment is metered whatever the kind says, and doctor reports it |
| PF-28 | The setting `api_cost` is one store row: `wait` by default, `go_on` only with a monthly limit above 0, every write with Undo and a revision |
| PF-29 | In `wait` fanin holds at a full window and holds a run seen at API cost (`api_cost_unwanted`); in `go_on` it works until the month's on-top figure reaches the limit, then holds (`api_cost_cap_reached`); an unreadable setting is an error and counts as wait |
| PF-30 | The time waited for a reset is summed per month from the limit events and given in the answer |
| UI-F1 | The page draws periods, gaps, now, month and next from the read route, derives nothing and names no source |
| UI-F2 | Loading draws skeletons, a read error one card and nothing old; offline turns every acting control off and says so in the line over the page |
| UI-F3 | The editor asks the dry run and shows "What changes"; Save is off until the verdict is ok |
| UI-F4 | A refusal stands in "What changes" in the daemon's words, the named field is marked, the input is kept |
| UI-F5 | Save and remove act at once with Undo; a refused Undo is said in the line over the page with "Read again" |
| UI-F6 | No marked part changes place or size between states, and the page keeps its height when the line over the page shows; no sideways scroll at 360 px; 44 px targets; 12 px from a field to the buttons under it |
| UI-F7 | The Stats cost card links to the page; without a fee it says so and links |
| UI-F8 | The Settings row shows the state in one line |
| UI-F9 | The rate field keeps its place: switching between USD and CHF moves no field and no button; for USD it is off and says so |
| UI-F10 | A CHF amount is shown as entered with the USD figure as the smaller second value; a mixed month is in USD and says so |
| UI-F11 | Adding a CHF period prefills the rate of the latest CHF period and says so; the USD figure in the hint is the dry run's |
| UI-F12 | The card "Plan against API prices" draws the four rows from the read route in fixed places; the three amounts differ by word, mark and colour, and real money never has the dashed mark |
| UI-F13 | The verdict is one sentence: saved, cost more, "at least" with unpriced tokens, or nothing to compare without a fee |
| UI-F14 | The plan state shows as pill and line for: on the plan, waiting for the reset, at API cost, back on the plan, another provider, not known before a day; no part moves between them |
| UI-F15 | The completeness line names tokens without a price and stale prices in amber, else the day the prices were checked |
| UI-F16 | "Tokens and prices" lists per model the four kinds as tokens × price = USD for this month or a period; its sum is the card's figure; a model without a price is listed without an amount |
| UI-F17 | Every period row shows Paid, At API prices and Saved or Cost more, in the period's currency with the USD figure below; a period that has not started says so |
| UI-F18 | "When the plan is used up" shows the setting in one sentence; the sheet saves only a valid choice, with Undo; Save is off without a limit above 0 |
| UI-F19 | Report's chart "Paid against API prices" draws the fee as solid bars, API cost on top hatched on them and the API value as hollow dots on a dashed line; the three tiles equal the Plan fee page for the same days |
| UI-F20 | "Trend in Report" opens that chart with the range of this month; the Plan fee page draws no chart |

## 12. Build order

Forty-four small tasks in [slices.json](slices.json), each with its text in [texts/](texts/). No id was
renumbered: FEE1 to FEE22 are the plan fee itself, FEE23 to FEE44 are the value and the API cost.

| Step | Tasks | What exists afterwards |
|---|---|---|
| Model | FEE19, FEE1, FEE20, FEE4 | a fee with currency and rate, one validation, the effect of a change |
| The home | FEE3, FEE5 | the `owner_settings` table and the plan fee row with undo; the rule in spec and design concept |
| The move | FEE22, FEE6, FEE2, FEE9 | the file's entries are taken over once, the cost answer reads the store, the key never refuses a start |
| Surfaces | FEE7, FEE8, FEE10, FEE11, FEE12 | routes, the cost answer's fields, `fanin plan-fee`, the MCP tools |
| Page | FEE13, FEE14, FEE15, FEE16, FEE21, FEE17, FEE18 | mockup in the repo, fixture, page, editor, CHF in the editor, the link from Stats, the Settings row |
| Prices | FEE32, FEE31, FEE33, FEE34 | haiku and fable priced, stale prices visible, the 1-hour cache write rate |
| Billing | FEE23, FEE24, FEE25, FEE26, FEE27, FEE28 | fee, on top and paid apart in the cost; every token row knows how it was billed |
| Value | FEE29, FEE30 | the cost answer and the plan fee answer carry fee, on top, paid, API value, plan state |
| Setting (proposal) | FEE35, FEE36, FEE37, FEE44, FEE38 | the row `api_cost`, the scheduler obeys it, routes, `fanin api-cost`, MCP |
| Page, part two | FEE39, FEE40, FEE41, FEE42, FEE43 | fixture states, the card and the period figures, the sheet, the setting card, Report's words and chart |

FEE32 and FEE31 need nothing else and help at once: they can be queued today. The value card (FEE40) is useful
as soon as FEE30 is in, also before billing is recorded: it then says "not known" for API cost, which is true.
Leaving the setting out means leaving out FEE35 to FEE38, FEE44 and FEE42. FEE3 creates the `owner_settings` table as
the autopilot spec names it, so there is one settings table whichever feature lands first. FEE13 takes the mockup
files from the pushed branch `handover/plan-fee`. Only the Settings row (FEE18) waits for work outside this list.

**Kept generic for a second list of periods.** A plan of a forge (dated periods, a price, 0 for a free plan) will
reuse the period type, its validation, the list and the sheet. Where it costs nothing the texts keep them free of
provider words: FEE1 takes the limits and "zero allowed" as a value (`FeeRules`), FEE15 exports the rows
(`periodRows`), FEE16 the sheet (`periodEditor`) with its words as options. The plan fee itself keeps refusing 0.
