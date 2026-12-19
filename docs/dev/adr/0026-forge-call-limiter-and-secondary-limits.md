# ADR-0026: Forge call limiter and secondary rate limits

Status: accepted

## Context

On 2026-12-19 every gating task went `needs_owner` three times in one day with `forge: rate limited until <time>` on
PR reads (`gh pr view` for the verify statuses, the PR file list for `verify_run.required_for`), while another
client of the same account still saw about 2600 of 5000 core points left. Either fanind burns the primary hourly
quota in bursts, or GitHub answers a burst with its secondary (concurrency and points-per-minute) limit. In both
cases the cause is the same: each gate step of each task calls `gh` on its own, several gating tasks do so at once,
and a step on an unchanged head reads the same PR view and file list again.

fanin-1069 (GH-94, GH-95) makes the gate wait for a primary reset instead of asking the owner. It does not stop the
bursts, and a secondary limit, which lifts after a minute or two, then holds the whole account like a primary one.

## Decision

All of it lives in the GitHub client, below the scheduler and the gate, so the scheduler keeps a single rate-limit
path (the account `forge.Backoff`, `deferRateLimit` and the gate's wait).

- **One process-wide limiter.** `forge.Limiter` caps the `gh` calls of all GitHub clients of fanind: at most
  `forge_calls.max_concurrent` (default 4) at once, starts at least `forge_calls.min_spacing` (default 250 ms)
  apart, waiting on the injected clock. 250 ms spacing allows at most 14 400 starts per hour, so the spacing alone
  does not hold the primary quota; the read cache and the per-operation call counts do that. The limiter is
  process-wide, not per account, because one daemon's bursts are the problem, and one shared limiter is the simplest
  bound.
- **A secondary limit is transient.** It is recognised by `secondary rate limit`, or by an `HTTP 429` or
  `retry-after` without the primary wording and without `x-ratelimit-remaining: 0`. The client retries the call
  itself after `retry-after`, else after `forge.SecondaryBaseWait` (1 min, GitHub's advice) doubled per try plus up to
  a fifth of it as jitter, capped at `forge.SecondaryMaxWait` (2 min). Meanwhile the account's secondary pause makes
  every other call of the client wait too, so nothing fires into the limit. After `forge_calls.secondary_retries`
  (default 3) retries, or for an advised wait above `forge.SecondaryMaxWait`, the limit surfaces as a
  `*forge.RateLimitedError` and sets the account backoff. From there it takes the same path as a primary limit (GH-35,
  GH-94, GH-95). It never opens an owner question.
- **Per-head read cache.** The file list, added files, commits and diff of a PR are kept for the PR's last seen
  head (from `gh pr view` or `gh pr list`). A moved head reads them again. A PR view is reused for
  `forge_calls.pr_view_ttl` (default 10 s). That covers the several gate steps of one pass, and it is shorter than
  the gate's 30 s watch interval. Any write of the client (status, merge, comment, title, branch update, rerun)
  drops every kept view.
- **Measure.** The budget report (every `forge.BudgetCheckInterval`) logs `forge: API calls` with the core and
  graphql points left, their reset, and the `gh` calls per operation since the last report. REST paths are shown as
  templates (`gh api repos/{repo}/pulls/{n}/files`), so the dominant calls show up in the log.

## Consequences

- A call blocked by a secondary pause or the limiter holds its goroutine for up to `forge.SecondaryMaxWait` per try.
  A gate step can take minutes instead of failing at once, and it reaches the owner only through the existing
  bounded paths.
- A PR view can be up to `pr_view_ttl` old. A worker's push shows up on the next read after that, never later than
  one gate interval.
- Tests and the CLI build clients without the limiter and the cache. fanind sets both with the real runner only,
  like the budget watch.
- Gitea clients are not limited: the incident and the limits are GitHub's.
