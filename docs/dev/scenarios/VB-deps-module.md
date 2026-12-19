## 49. deps module

Design: [`spec/modules.md`](../spec/modules.md), [ADR-0011](../adr/0011-input-modules.md). A scenario is active with the slice that tests it; until then it is in `scripts/scenario-open.txt`.

**VB-1**
- Semver class from the Dependabot body. patch, minor, major, a group (a major inside makes it major) and unparsable (`unknown`, treated as major) are derived from title and body, tested on real Dependabot bodies.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-2**
- cancelled and timed_out are infra. A required job that is `cancelled` or `timed_out` is classified infra: no agent, the item joins bucket `infra:<job>`.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-3**
- A job red on the base too is stale. A failing job that is also red on the base head is stale, not the bump: no agent, the item waits.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-4**
- A missing required check is missing. A required check that never started (a flake.lock PR without CI) is classified missing: no agent, one repo-fix task per workflow and week.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-5**
- dry run acts on nothing. With `dry_run: true` the module writes only items and events; it comments, merges and enqueues nothing.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-6**
- Auto-merge is set, and set again after a head change. A green or running patch/minor GitHub bot PR gets `EnableAutoMerge` with its head SHA; when the head changes (the bot rebased) the next round sets it again; the item is armed until MERGED.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-7**
- A repo without auto-merge: doctor, no action. A repo without `allow_auto_merge` or without a required check in its ruleset gets a `fanin doctor` finding and no action; the module never falls back to `green: self` silently.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-8**
- A red base: no task. With a red base head the module enqueues no task for a red bot PR; the event names the reason and the item waits.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-9**
- One rebase comment per head. A bot PR behind the base or DIRTY gets exactly one `@dependabot rebase` comment per head; fanind never pushes to a bot branch.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-10**
- One collect task per infra bucket. Three PRs with the same cancelled job yield one collect task for the bucket and week; a later item attaches to an existing task with the same bucket.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-11**
- One fix agent per project. At most one fix agent per project runs at once; a second red PR waits, and `max_tasks_per_day` bounds the day.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-12**
- Exhausted: needs_owner, never the same head twice. A fix agent that exhausts its budget (150k tokens, one run per head) ends the task `needs_owner` with the finding; the item is exhausted and the same head is never tried again.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-13**
- A group with a major is major. A group PR that contains one major bump is major: no auto-merge, no small fix agent, a `deps-major` task under `majors: task`.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-14**
- A major merge waits for the owner's go. A `deps-major` PR merges only on the owner's go, also with `merge.policy: auto`; the module sets no auto-merge.
- Source: —. Test: —. Mark: CHANGES (input modules).

**VB-15**
- A second major waits. At most one `deps-major` task per project is open; a second major waits.
- Source: —. Test: —. Mark: CHANGES (input modules).
