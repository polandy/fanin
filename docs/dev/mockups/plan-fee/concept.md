# Plan fee: the owner edits it in fanin

Status: approved 2026-12-22, with Swiss francs (decisions 10 to 18). Third round, same day: the plan fee has one
home, fanin's store, and no second source to switch to (section 3, decisions 19 to 23); everything else is as approved. Mockup: [mockup.html](mockup.html) (states in the control bar at the top; `?chrome=0` hides
it). Proof: [proof/](proof/). Task texts: [slices.json](slices.json), [texts/](texts/). Amounts, names and dates here
and in the mockup are invented.

## 1. What is asked and what exists

The owner pays a monthly plan fee, and the fee changes over time. Today it is `subscription: [{from, monthly_usd}]` in
fanin.yaml (live reload), read by `model.PaidUSD` for `GET /api/v1/stats/cost` (SF-56 to SF-58). It can only be
changed by editing the file on the control host. Wanted: change it in the web UI and through MCP, with several date
ranges.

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
"Paid against list price" on Report (and in "Prices used"); and "Set the plan fee" in the state without a fee. Until
Settings exists, the built Stats cost card carries the link.

**What is on it**, top to bottom (side by side from 1100 px). The page says nothing about where the list is kept:
there is one place, so there is nothing to say.

1. **Right now**: three cells, Fee now, This month (the prorated amount of the calendar month), Next change; under
   them a timeline of seven months around today, a picture of the list and never the only place of a fact.
2. **Periods**: the list in time order, oldest first, as on the timeline. A row has the days, the
   amount, a state pill ("now" in green, "starts in 12 d", "ended"), the name and why it ends, and one button,
   "Change". A CHF period has its USD figure and rate as a second, smaller line under the amount ("90 USD at 0.80"),
   which makes that row one line taller; a USD row is as approved. A gap is a row with "Fill". "Add a period" is the page's one primary button.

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
of these groups, and on a line for no connection that takes a place in the page. Results: `proof/result-light.json`, `result-dark.json`, `result-broken.json`, `summary.txt`.

## 7. Not in this proposal

- **Prices per model stay in fanin.yaml.** They are public list prices with a `checked` day and four figures per model
  and day, better kept by a task that reads the provider's price page than typed on a phone; an editor on the same
  row pattern can follow as a later step.
- **Automatic exchange rates.** fanin looks no rate up and calls no outside service; the owner types the rate of each
  CHF period (decision 11).
- Currencies other than USD and CHF (the list is one constant, and the rate texts name the currency), an invoice
  import, and a fee per project (the fee is split by API share, as today).

## 8. Requirements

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

## 9. Build order

Twenty-two small tasks in [slices.json](slices.json), each with its text in [texts/](texts/). No id was renumbered.

| Step | Tasks | What exists afterwards |
|---|---|---|
| Model | FEE19, FEE1, FEE20, FEE4 | a fee with currency and rate, one validation, the effect of a change |
| The home | FEE3, FEE5 | the `owner_settings` table and the plan fee row with undo; the rule in spec and design concept |
| The move | FEE22, FEE6, FEE2, FEE9 | the file's entries are taken over once, the cost answer reads the store, the key never refuses a start, validate, doctor and reload say that it can be deleted |
| Surfaces | FEE7, FEE8, FEE10, FEE11, FEE12 | routes, the cost answer's fields, `fanin plan-fee`, the MCP tools |
| Page | FEE13, FEE14, FEE15, FEE16, FEE21, FEE17, FEE18 | mockup in the repo, fixture, page, editor, CHF in the editor, the link from Stats, the Settings row |

What changed in the third round: FEE22 is new, because the take-over is a move of stored data and gets its own task
and the strongest model. FEE5 lost the precedence between two lists and goes to sonnet. FEE6 now does the switch in
one PR (read the store and take over at the start), so no figure changes on the day of the update. FEE2 no longer
teaches the file new fields; it makes the old key harmless. FEE9 no longer explains an override; it says the one
sentence. Reset left FEE7, FEE10, FEE12, FEE14 and FEE16.

Queue FEE22, FEE6, FEE2 and FEE9 together. Between FEE6 and FEE10 the fee is in the store and no command changes it
yet; FEE7 and FEE10 follow directly. FEE3 creates the `owner_settings` table as the autopilot spec names it
(`internal/store/owner_setting.go`, migration with the next free number on origin/main), so there is one settings
table whichever feature lands first. FEE13 takes the mockup files from the pushed branch `handover/plan-fee`. Only
the Settings row (FEE18) waits for work outside this list: the Settings view and the System place of the UI target.
