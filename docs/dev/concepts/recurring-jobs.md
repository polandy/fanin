# Recurring jobs

Status: concept, nothing built. Updated after the owner reviews of PR #789 (2026-12-20): jobs are visible in the
web UI as "Scheduled jobs", with a list and a calendar, and the owner can create and edit them there. It builds on what already exists:

- `cron` entries in `triggers.yaml`: timer rows, `precheck`, `grace` ([intake](../spec/intake.md#cron), IN-4, IN-19 to IN-21).
- The input-module design: observe, then decide in a pure function, then act through intake, the forge and notify
  ([ADR-0011](../adr/0011-input-modules.md), [modules](../spec/modules.md)).
- The normal gate and `merge.policy` ([gate](../spec/gate.md), [ADR-0014](../adr/0014-fanin-merges-green-prs-itself.md)).

A recurring job is a calendar entry with a cheap deterministic check and a task template. The daemon runs the check
on each due date. Only items the check finds become tasks, and the scheduler admits them like any other task. A job
never starts a run and never merges by itself.

## 1. Job definition

A job comes from one of two sources. Both use the same JSON Schema fragment, the same reference checks and the same
runner:

- **`triggers.yaml` under `jobs:`**, next to `webhooks` and `release`. The file owns these jobs. The web UI, the
  CLI and the API show them read-only; pause, resume and run now still work, because those change runtime state,
  not the definition.
- **The store, written through the API.** The owner creates and edits these jobs in the web UI or with `fanin job`.
  A `jobs` table holds the current definition, and `job_revisions` keeps every revision with its author, time and
  changed fields.

A name is unique across both sources. A store job whose name later appears in `triggers.yaml` makes the reload
fail, naming both, so neither silently wins. `fanin job export <name>` prints a store job as YAML, so it can move into
the file. Ceilings in `fanin.yaml` (`jobs.ceilings`: tasks per run, open tasks, tokens per day, tokens per task)
bound every job; the API can never set a value above them, and they change only in the file.

```yaml
jobs:
  bot-prs:
    schedule: "0 3 * * *"       # 5-field cron; or every: 24h (the cron key's interval form)
    timezone: UTC               # IANA name; default fanind's local time
    projects: all               # all | [alpha, beta]
    exclude: [nixos-config]     # only with projects: all
    check: {kind: bot_prs}      # deterministic, runs in fanind (section 2)
    tasks:                      # per item class the check reports (section 3)
      code_red: {template: deps-fix, model: <cheap model>, priority: normal}
      major:    {template: deps-major, model: <strong model>, priority: normal}
    limits: {max_tasks_per_run: 3, max_open: 1, max_tokens_per_day: 450000}
    budget: {max_runs_per_task: 1, fix_rounds_per_run: 1, max_tokens_per_run: 150000}
```

- **Schedule:** a 5-field cron (`M H DoM Mon DoW`, lists, ranges and steps; no seconds, no `@` macros), or
  `every` for an interval. Exactly one of the two. One parser, shared with `verify_run` schedules, which keep their
  narrower forms as validation rules.
- **Timezone:** an IANA zone, checked at load time; default fanind's local time, as for `verify_run`. A local time
  that does not exist (spring forward) fires at the next valid minute. A local time that occurs twice (fall back)
  fires once, at its first occurrence.
- **Scope:** `projects: all` takes every configured project, and a project added later joins on the next reload;
  `exclude` drops some. A named project must exist, as `checkTarget` already checks.
- **Migration:** `cron.<name>` loads into the same struct as a job with `every`, `projects: [project]`, a
  `shell` check from `precheck` and one `task` template. A deprecation warning names the job form. There is one code
  path, and existing timer rows keep their due dates.

## 2. Trigger check: cheap, deterministic, no tokens

On each due date the daemon runs the job's check once per project in scope, before anything is queued. The check
has the module's shape: `Observe` reads the full current state through the existing adapters, and the pure
`Decide` turns each item into one of three outcomes: nothing, a cheap action, or a task of a class.

- **Kinds:** `bot_prs` (the first one), `shell` (today's `precheck`: exit 0 means one item), and later
  `red_base_runs` and `advisories` (the module candidates in [modules](../spec/modules.md#other-module-candidates)).
  A kind is Go code in fanind, not a script per job.
- **Empty is free:** no items means no task, no run and no tokens. The run is recorded as `empty`, and a
  `job_checked` event carries the item count.
- **Cheap actions before agents:** `Decide` may act without a worker: arm forge auto-merge, post one rebase comment,
  collect into a bucket. Each action is idempotent per item version.
- **Fail closed:** an unreadable forge or store is `check_failed`, never `empty`. Nothing is queued and the date
  is retried after `intake.CronRetry`. After three failed dates in a row the job pauses for that project and
  notifies once.
- **Cost:** forge reads go through the call limiter
  ([ADR-0026](../adr/0026-forge-call-limiter-and-secondary-limits.md)). The projects of a job are checked one after
  another, not in parallel.

## 3. What a job starts

A task through `intake.Queue`, built from the template of the item's class:

- `template`: an embedded prompt under `internal/prompt/templates/jobs/`, filled with the item's facts (PR, branch,
  package, versions, failing job, log digest), or `text` for a plain job. The check has already found the work, so
  the worker does not search for it again.
- `model` (must belong to the project's worker kind), `allowed_paths` (same rules as `learn.allowed_paths`: no
  workflow directory, `scripts/check-*`, `quality.guard_paths` or `secrets/`), `priority` (`normal` or `low`;
  `high` is refused so that jobs never jump the owner's own work), and `labels`. Every task also gets the label
  `job:<name>`, which `model_rules.labels` can match.
- A PR item sets `Branch` and `PR`, so the worker adopts the bot branch (SP-17) and opens no second PR.
- Shape: `pr` by default, or `analysis` for report jobs (for example "summarise the week's red nightlies").

## 4. Dedupe and missed runs

- **Per item:** the task ID is `<project>-job-<name>-<item key>-<version>`, for example
  `alpha-job-bot-prs-pr464-3f9c2a1`. An item that has an open task (queued, running, needs owner, ready) gets
  nothing more; a `job_skipped` event records reason `open`. A new head of the same PR is a new version, but it
  waits until the old task is closed.
- **Per run, for item-less jobs** (`shell`, plain `text`): ID `<project>-job-<name>-<due date in the job's
  zone>`. While the previous run's task is open, the new date queues nothing and records `skipped_open`.
- **Crash safety:** the timer is disarmed and re-armed in the same transaction as the queue. A refire finds the
  task ID and queues nothing, as IN-4 does today.
- **Missed runs:** dates missed while fanind was down coalesce into one catch-up run at start (`catch_up: once`,
  the default and today's behaviour). `grace` limits that, as in IN-21: an older date records `job_missed` and
  only the next date is armed. A run never fires once for each missed date.

## 5. Limits and budgets

The scheduler's limits come first and stay in force (`max_parallel`, active and parked PR limits, fix lane,
pauses, quota). The job's limits apply on top, per project:

| Limit | Default | At the limit |
|---|---|---|
| `max_tasks_per_run` | 3 | the rest wait for the next date; one `job_skipped` with reason `limit` |
| `max_open` | 1 | no new task while one is open (bump fixes fight over lock files) |
| `max_tokens_per_day` | none, 450k for `bot_prs` | no new task today; noted in the digest |
| `budget.*` | the project's budgets | a budget profile for these tasks only, e.g. 1 run, 150k tokens |

An exhausted budget ends in `needs_owner` with the finding, and the same item version is never tried twice
(ADR-0011, decision 4). Raising a limit is a config change and therefore the owner's.

## 6. Gates

Job tasks are ordinary tasks. They get no gate of their own and no bypass.

- **Bot PRs merge on the normal green gate.** On GitHub that is forge auto-merge on the head SHA with the repo's
  required checks (ADR-0011, decision 1). On Gitea, and in projects with a post-merge hook, fanind merges through
  its own gate under the project lock (decision 3).
- **Still the owner's:** release PRs, deploys and post-merge hooks of deploy repos, anything that loosens a guard
  (`quality.guard_paths`, `gate.owner_paths_file`, rulesets), the dependency policy (`dependabot.yml`,
  `renovate.json`), and majors: `merge.policy` treats a `deps-major` task as `go`. A job config cannot change
  `merge.policy` or skip a guard.
- A job has no field for `merge.policy`, a guard or the gate. The schema rejects such a key, from the file and from
  the API alike.
- The API runs the config checks on every write. It refuses `allowed_paths` that reach a workflow directory,
  `scripts/check-*`, `quality.guard_paths`, `gate.owner_paths_file` entries or `secrets/`, priority `high`, a
  model outside the project's worker kind, and limits above the ceilings. A refusal is a 400 that names the field,
  the value and the fix.
- Creating, editing and deleting a job need the confirm token. Enabling a job, widening its scope and raising its
  limits are therefore always the owner's.

## 7. Web UI, API and CLI

Mockup: [`mockups/recurring-jobs/index.html`](../mockups/recurring-jobs/index.html), built into the approved
Zielbild. It shows phone and desktop in both themes; choose a "Job" entry under "Springen zu".

The store records each run in `job_runs` (`job, project, due_at, started_at, outcome, items, tasks, error`), and
pauses in their own rows. The outcomes are `queued`, `acted` (cheap actions, no worker), `empty`,
`skipped_open`, `missed`, `caught_up`, `check_failed` and `paused`.

### Web UI

- **Name:** the area is called **Scheduled jobs** everywhere in the UI: the navigation label, page titles,
  up links, links and the System row. "Jobs" alone does not say that they run on a plan.
  None of today's places is too narrow for the full name, so the UI needs no short form; the phone tabs are
  unchanged. Within the page, "job" stays the noun for one entry (New job, Edit, "a job's check is failing").
- **Place:** Scheduled jobs is a row of System (the gear) on every device and its pages have the up link
  "‹ System" ([target of 2026-12-22](../spec/ui.md#system)); it is no nav entry and no tab. Work, Next ends with a
  card "Scheduled" that names the next job and links there.
- **Deep links** stay short and use the same noun as the API and the CLI:
  - `#system/jobs` (list), `#system/jobs/calendar/week/<yyyymmdd>` and `#system/jobs/calendar/month/<yyyymmdd>`
  - `#system/jobs/<name>`, `#system/jobs/<name>/<yyyymmddThhmm>` (a selected run), `#system/jobs/<name>/edit` and
    `#system/jobs/new`
- **List and calendar** are two views of the same page, switched by List / Calendar in the page header.
- **List:** one row per job, with its title and its state (active, paused until a date, check failing). The row shows
  the schedule with its zone and the projects. It also shows the next run (relative, with the absolute time on
  hover), the last run's outcome pill and one sentence about it. A failing check is a warn card at the top. The list
  uses rows, not a table, so phone and desktop show the same content without sideways scrolling.
- **Detail:** a page header with Run now (an armed button), Pause… (an inline block for the duration and the
  projects) and Edit.
  - Schedule and scope, with the next runs and the source (revision, or `triggers.yaml`).
  - Today's limits as bars against their maximum.
  - What the job starts, per item class, including the classes that start no task.
  - The run history: one row per project and due date, linked to the tasks.
- **Form (create and edit):** one form for both.
  - **Schedule:** cron or interval. Each keystroke is checked against `POST /api/v1/jobs/validate`, and the
    form shows the next three runs or the error in words ("4 fields; a schedule needs 5 …", "weekday 9 is out of
    range 0–7"). The zone is a select.
  - **Projects:** all, or only those picked.
  - **Check:** the kind. A shell check shows the precheck field.
  - **Per class:** the template or text, the model, and a priority of normal or low. The high option is shown but
    disabled, with the reason.
  - **Allowed paths:** a refused path shows inline with the rule it breaks.
  - **Limits:** each shows its ceiling. A new job's first run is a dry run by default.
  - **Saving:** a review block lists the changes in words and flags "raises a limit". Confirm and save then uses
    the confirm token, like go and cancel. Delete is on the edit page under the confirm token; the mockup does not
    draw it.
- **Calendar:** see the next section.
- **Links from existing pages:** a warn chip "Scheduled job failing" in the Pipeline insight strip, a Scheduled jobs row
  on Now and on Queue, a button and a menu entry on the project page, and a "Scheduled jobs" card in Settings. A task
  started by a job carries a `from job <name>` chip that links back.
- **Notifications:** empty runs stay silent. A daily digest via notify lists what the jobs did (merged, fixed,
  waiting for go, exhausted), and it is not sent when nothing happened.

### Calendar view

The calendar answers two questions: when does what run, and what happened. It has Week and Month ranges, previous,
next and Today, and a job filter. Times are in one zone, which the header names. A job whose own zone differs shows
its local time on hover.

- **Desktop week:** seven day columns. Each holds that day's runs in time order, as an agenda, not a 24-hour grid:
  a job runs a few times a day at most, and an hour axis would be mostly empty. Today has a "now" line. A pause is a
  hatched bar across the days it covers, and fanind's downtime is a hatched line inside the day.
- **Phone week:** an agenda, one section per day.
- **Desktop month:** a grid with up to four runs per day, then "+n more", which opens that week.
- **Phone month:** a grid with one dot per run; tapping a day lists its runs below the grid.
- **Encoding:**
  - A planned run has a dashed border in the job's state colour: active green, check failing red, paused orange
    and hatched.
  - A past run is filled in its result colour, the same as the list's pills: acted, queued, empty, skipped: still
    open, check failed, paused.
  - A missed date is dashed, with its time struck through. Its catch-up run carries ↻ at the time it actually ran.
  - Amber stays reserved for "waits for you"; the calendar shows no owner items.
- **Click:** a past run opens `#system/jobs/<name>/<stamp>`, the job page with that run as a card at the top (its
  outcome and the per-project rows). A planned run opens the job page with its next runs. The job page links back
  with "Show in the calendar".
- **Data source:** planned runs come from the same next-run function that arms the timers. It applies the schedule,
  the zone with its DST rules, pause spans and the catch-up policy, so the calendar cannot promise a run the daemon
  will not make. Past runs come from `job_runs`. Missed dates are `missed` rows that the catch-up writes, with
  `caught_up_at`. Downtime comes from fanind's start event and the last pass before it.

```text
GET /api/v1/jobs/calendar?from=2026-12-14T00:00:00Z&to=2026-12-21T00:00:00Z[&job=bot-prs][&project=quill]
200 {
  "zone": "UTC",
  "runs": [
    {"job": "bot-prs", "due_at": "2026-12-19T03:00:00Z", "kind": "past", "outcome": "acted",
     "projects": [{"project": "quill", "outcome": "queued", "tasks": ["quill-deps-31"]}, ...],
     "summary": "2 auto-merges armed · 1 rebase comment · 1 task queued"},
    {"job": "bot-prs", "due_at": "2026-12-17T03:00:00Z", "kind": "past", "outcome": "missed",
     "caught_up_at": "2026-12-17T08:12:00Z"},
    {"job": "bot-prs", "due_at": "2026-12-20T03:00:00Z", "kind": "planned", "state": "active"},
    {"job": "docs-links", "due_at": "2026-12-20T04:00:00Z", "kind": "planned", "state": "paused"}
  ],
  "pauses": [{"job": "docs-links", "from": "2026-12-15T09:10:00Z", "until": "2027-01-02T00:00:00Z", "projects": ["ledger"]}],
  "downtime": [{"from": "2026-12-17T02:40:00Z", "until": "2026-12-17T08:10:00Z"}]
}
```

- A run's `outcome` is the worst of its projects, in this order: `check_failed`, `queued`, `acted`,
  `skipped_open`, `empty`. `projects` holds the detail.
- The range is at most 62 days, and a longer one is 400.
- Planned runs never reach past `to`, and a job's history before its first revision is empty.
- An unreadable store is a 500, never an empty calendar.
- `GET /api/v1/jobs/{name}/runs/{due_at}` returns one run for the selected-run card.

### API (spec-first in `openapi.yaml`, ADR-0012)

| Call | Token | Effect |
|---|---|---|
| `GET /api/v1/jobs`, `GET /api/v1/jobs/{name}`, `GET /api/v1/jobs/{name}/runs[/{due_at}]`, `GET /api/v1/jobs/calendar` | owner, or the proxy login | read |
| `POST /api/v1/jobs/validate` | owner | checks a definition and returns errors and the next runs; stores nothing |
| `POST /api/v1/jobs`, `PUT /api/v1/jobs/{name}`, `DELETE /api/v1/jobs/{name}` | owner, then confirm | 202 with a confirmation; the write happens on approval (ADR-0023) |
| `POST /api/v1/jobs/{name}/pause` (`for`, `project`) | owner | immediate; it only reduces work |
| `POST /api/v1/jobs/{name}/resume`, `POST /api/v1/jobs/{name}/run` (`project`) | owner | immediate; a run takes the same check, dedupe and limits as a due date |

- `PUT` carries the `revision` it edits; a stale revision is 409, so two browsers cannot overwrite each other.
- A write to a job from `triggers.yaml` is 409, naming the file.
- The queue token can do none of these.
- Every write and every pause writes a `job_changed` event with the actor.

### CLI

- `fanin job list` prints name, schedule and zone, scope, next run, last outcome and pause state.
- `fanin job show <name> [--project P]` prints the last runs, their items and their tasks.
- `fanin job calendar [--week|--month] [--from DATE] [--job NAME]` prints the same data as the calendar, one line per
  run: day, time, job and planned or outcome.
- `fanin job add -f job.yaml` and `fanin job edit <name> -f job.yaml` send the same body as the form.
  `fanin job rm <name>` deletes a job. All three go through the confirm step (`--confirm`, as for `go`).
- `fanin job pause|resume <name> [--project P] [--for 7d]` and `fanin job run <name> [--project P]`.
- `fanin job export <name>` prints a job as YAML for `triggers.yaml`.
- `fanin overview` adds one line for each job with a `check_failed` or a paused project.

## 8. First job: the daily bot-PR sweep

`bot-prs` at 03:00 over all projects, as in the example above. For each open bot PR (author or branch prefix
`dependabot/` or `renovate/`, the lists from [modules](../spec/modules.md#detection)), `Decide` returns, cheapest
first:

1. Green, or checks still running, and patch or minor: arm auto-merge (GitHub) or hand it to the gate (Gitea, hook
   projects). No worker.
2. Red base: nothing; the CI hold heals main first.
3. Behind or dirty: exactly one `@dependabot rebase` comment (Renovate: the checkbox) per head. fanind never pushes
   to a bot branch.
4. Cancelled or timed-out jobs, or a missing required check: a collect bucket that becomes one analysis task per
   bucket and week.
5. A job that fails here but is green on the base (the bump breaks code): a `code_red` task, `deps-fix` template,
   cheap model, 150k tokens.
6. A major, a group that contains one, or an unparsable bump: a `major` task. It merges only on the owner's go, and
   a project has at most one at a time.

On most nights the expected cost is zero tokens: green PRs need only forge calls. The detection and classification
code is the deps module's slices 2 and 3. Delivery order: job core with `shell` and the migration of `cron`, then
`bot_prs` with steps 1 to 3 in dry run, then steps 1 to 3 live, then steps 4 to 6.

## 9. Open questions

1. **Do modules still need their own loop?** ADR-0011 plans a `modules:` block with `every: 10m`. Recommendation:
   no. A module becomes a check kind, and its cadence is the job's `schedule` or `every`, so there is one
   timer, one dedupe and one UI. Amend ADR-0011 in the first implementation PR.
2. **Daily or near-continuous for bot PRs?** Recommendation: daily at 03:00. Bot PRs wait 8 to 130 hours today, and
   forge auto-merge merges as soon as the checks pass. A `pull_request` webhook may set the timer to now later.
3. **Where should an edited definition live?** The owner decided on the 2026-12-20 review that jobs can be created and edited
   in fanin. Recommendation: in the store, with revisions. `triggers.yaml` jobs stay file-owned and read-only in
   the UI, and `fanin job export` bridges the two.
4. **One token budget across all jobs?** Recommendation: not yet. Per job `max_tokens_per_day` plus the metric
   `fanin_job_tokens_total`; a global cap once a second spending job exists.
5. **What about a `needs_owner` item that stays open?** Recommendation: it blocks only its own item. The digest
   lists it until it is answered. No new question.

## Decisions (self)

- Jobs come from two sources: `jobs:` in `triggers.yaml` (file-owned, read-only in the UI) and the store
  (created and edited through the API, the web UI and the CLI, with revisions). Names are unique across both, and a
  clash fails the reload. `cron` becomes a deprecated alias of the file form.
- Creating, editing and deleting a job need the owner token plus the confirm token. Pause, resume and run now need
  the owner token only. The queue token can do none of these. Ceilings in `fanin.yaml` bound every job, and the API
  never exceeds them.
- The UI name is "Scheduled jobs", in full everywhere, because no place forces a short form. Deep links, the API and the
  CLI keep the short noun `job`/`jobs`, because a link is an identifier, not a label.
- Calendar: List and Calendar are views of one page, with Week and Month ranges. Days hold an agenda rather than an
  hour grid. A planned run is dashed in the job's state colour; a past run is filled in its result colour. Missed
  dates are struck through and the catch-up carries ↻. Data comes from the timers' own next-run function plus
  `job_runs`, through one `GET /api/v1/jobs/calendar` with a 62-day maximum range.
- UI: Scheduled jobs sits between Queue and Stats on the desktop and in the ⋯ menu on the phone. The list uses rows, not a
  table. Saving goes through a review block that names the changes. A new job's first run is a dry run. Validation
  comes from one server endpoint, so the UI and the config share one parser.
- The schedule is a 5-field cron or `every`, in an IANA zone that defaults to fanind's local time. DST: a skipped
  time fires at the next valid minute, a repeated time fires once.
- Checks are Go check kinds in fanind that follow the module shape (Observe, pure Decide). `shell` stays as the
  escape hatch. An unreadable source is `check_failed`, never `empty`.
- Dedupe is per item (key plus version) for item jobs and per run for item-less jobs. A `needs_owner` item does not
  block the rest of the sweep.
- Missed dates coalesce into one catch-up run, and `grace` keeps its meaning.
- Job tasks are `normal` or `low`, never `high`. Their `allowed_paths` follow the `learn.allowed_paths`
  exclusions.
- Green bot PRs merge without a worker, through the forge's or fanind's normal gate. Majors, releases, deploys and
  guard loosening wait for the owner's go.
- No ADR yet. The tradeoff (modules folded into jobs) is recorded as an amendment to ADR-0011 when it is built.
