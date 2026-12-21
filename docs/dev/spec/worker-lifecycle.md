# Worker lifecycle spec

Status: implemented in `internal/sched` (`nudgeRed`, `coldWait`, `coldHandover`) and `internal/model`
(`idleWaits`). Scenarios: AW-64, SF-45. Related: [handover](handover.md), [gate](sched-gate.md),
[stats](stats.md#prompt-cache-lost-while-waiting-sf-45-to-sf-47).

## A run from start to merge

1. fanind starts a run: a fresh Claude session in its own pane with the worker prompt (and a handover for a follow-up
   run).
2. The worker implements, verifies, pushes, opens the PR and reports `done_pr`. The run turns `reported`, the task
   `gating`. The session is now idle; its pane stays open.
3. The gate waits on CI and the fresh review. An idle pane costs no tokens.
4. A green gate merges the PR: the session is never called again.
5. A red gate wakes the worker with a nudge (fix, conflict, verify, review, clash, hygiene). The worker fixes,
   pushes and the gate runs again from step 3.

## Cold gate wake (AW-64)

The prompt cache of a session lives for the cache TTL of its worker kind (`cache_ttl`, 5m by default). A nudge into a
session that idled longer than that rewrites the whole context at the cache write price (1.25x input with the 5m
cache) before the worker reads a word of it, and every later call of that fix round reads the large context again.
CI and the review usually take longer than 5 minutes, so most red-gate nudges used to land on a cold cache.

The scheduler decides at the wake, not at the push: a gate red is handed over to a fresh run instead of nudging the
session when all of these hold:

- `budgets.cold_handover_tokens` is above 0 (default 60000);
- the run's last context (`seen_input`, the context tokens of its last response) is at least that many tokens;
- the task has been `gating` for longer than the cache TTL of its worker kind (strictly, as in SF-45);
- the kind is not the opencode kind (its sessions do not use Claude's prompt cache);
- the task has a run left under `max_runs_per_task`.

Otherwise the session is nudged as before. The handover:

- counts the nudge on the old run as the warm nudge would (`worker_nudged`, the fix round or review nudge, the token
  phase), so `conflictSpent`, review nudge limits and the red-cause breaker read the same counts;
- ends the old run `rolled_over` with reason `cache_cold` and the detail
  `gate red after <wait> idle, past the <ttl> prompt cache`, and closes its pane;
- starts the next run on the same branch and PR with the [handover document](handover.md), whose open items carry
  the nudge text after `ColdFirstInstruction`, and with the failed CI log digest when the nudge had one;
- starts the next run with the old run's `fix_rounds` and `review_nudges`, so `fix_rounds_per_run`, the diagnosis
  run after two fix rounds and the pause points are reached at the same red as with the warm session.

The gate itself is unchanged: CI green plus a fresh review of the head merges, and nothing here reads the gate.

Why not the alternatives:

- Ending every run at push would also throw away the warm session of a red that comes back within the TTL, and an
  idle pane costs nothing.
- `cache_ttl: 1h` for every kind would write every cache entry at 2x input instead of 1.25x for the whole run, not
  only at the wake; it stays a per-kind choice for kinds that wait on the owner (SF-46).
- Keep-alive pings read the whole context every few minutes and add turns to the worker's conversation.

Below `cold_handover_tokens` a cold rewrite (at most about 75k billable tokens at the default) costs about what a
fresh run's start does (system prompt, tools, CLAUDE.md, handover and re-reading the diff), so the warm session
keeps what it knows.

## Measure

The cache-loss stats (SF-45) count a gating stretch only when it wakes the same session: the task goes back to
`running` on a run that was not rolled over. A stretch that ends in a merge, a handover (`cache_cold` or any other
rollover) or a move to the owner calls no idle session and counts nothing. So after this change the lost `ci` waits
of the report are the cold wakes that remain: small contexts, a task at its run limit, or opencode runs.

Before (owner's stats, 7 days to 2026-12-21, counted with the old rule that took every gating stretch): 616 waits
outlived the prompt cache, 475 of them on CI. The old rule also counted gating stretches that ended in a merge, so
the 475 is an upper bound of the cold wakes.

After: read 7 days after the deploy with `fanin stats report --range 7d`: the section "Prompt cache lost while
waiting" (lost `ci` waits and their estimate) and `tokens_per_merge` of the summary, against the same report over the
7 days before the deploy (both computed with the rule above, since the stats derive the waits at query time). The
worker that built this could not read the owner-only stats routes, so the numbers are the owner's to fill in here.
