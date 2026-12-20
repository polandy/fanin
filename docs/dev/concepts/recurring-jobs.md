# Recurring jobs

Status: concept, nothing built. It builds on what already exists:

- `cron` entries in `triggers.yaml`: timer rows, `precheck`, `grace` ([intake](../spec/intake.md#cron), IN-4, IN-19 to IN-21).
- The input-module design: observe, then decide in a pure function, then act through intake, the forge and notify
  ([ADR-0011](../adr/0011-input-modules.md), [modules](../spec/modules.md)).
- The normal gate and `merge.policy` ([gate](../spec/gate.md), [ADR-0014](../adr/0014-fanin-merges-green-prs-itself.md)).

A recurring job is a calendar entry with a cheap deterministic check and a task template. The daemon runs the check
on each due date. Only items the check finds become tasks, and the scheduler admits them like any other task. A job
never starts a run and never merges by itself.

## 1. Job definition

Jobs live in `triggers.yaml` under `jobs:`, next to `webhooks` and `release`. They are config, not API: they get
the schema, `KnownFields(true)`, the reference checks and config review like every other source. The API changes
only runtime state: pause, resume, run now.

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
- Enabling a job, widening its scope and raising its limits are changes to `triggers.yaml`, and so the owner's.

## 7. Visibility

The store gets a `job_runs` table (`job, project, due_at, started_at, outcome, items, tasks, error`) and
pause rows. Outcomes: `queued n`, `empty`, `acted n`, `skipped_open`, `missed`, `check_failed`, `paused`.

- **CLI:** `fanin job list` prints name, schedule and zone, scope, next run, last outcome and paused.
  `fanin job show <name> [--project P]` prints the last runs, their items and their tasks.
  `fanin job pause|resume <name> [--project P] [--for 7d]` and `fanin job run <name> [--project P]` (now, with the
  same check, dedupe and limits).
- **API:** `GET /api/v1/jobs`, `GET /api/v1/jobs/{name}`, and `POST /api/v1/jobs/{name}/pause|resume|run` with the
  owner token. A pause needs no confirm token; `run` is subject to the same limits as a due date.
- **Web UI:** a Jobs route with one row per job and project: next run as a relative time with the absolute time on
  hover, the last outcome as a chip, and pause and run-now buttons. A task started by a job shows a `from job
  bot-prs` chip that links back.
- `fanin overview` adds one line per job with a `check_failed` or a paused project. Empty runs stay silent: they
  appear in `job show` and send no notification. A daily digest via notify lists what the jobs did (merged, fixed,
  waiting for go, exhausted) and is not sent when nothing happened.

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
3. **Jobs created through the API?** Recommendation: no. Config only, so every recurring spend is reviewed.
   Revisit if the owner wants ad-hoc reminders.
4. **One token budget across all jobs?** Recommendation: not yet. Per job `max_tokens_per_day` plus the metric
   `fanin_job_tokens_total`; a global cap once a second spending job exists.
5. **What about a `needs_owner` item that stays open?** Recommendation: it blocks only its own item. The digest
   lists it until it is answered. No new question.

## Decisions (self)

- Jobs live under `jobs:` in `triggers.yaml`. `cron` becomes a deprecated alias with one code path; the API covers
  only pause, resume and run now.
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
