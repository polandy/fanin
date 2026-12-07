## 48. Input modules

Design: [`spec/modules.md`](../spec/modules.md), [ADR-0011](../adr/0011-input-modules.md). A scenario is active with the slice that tests it; until then it is in `scripts/scenario-open.txt`.

**IM-1**
- Timer survives a restart and fires once. The timer row `module:<name>` of a project is re-armed after a restart; the round that was due fires once, not twice and not never.
- Source: —. Test: —. Mark: CHANGES (input modules).

**IM-2**
- Observe error: retry, then pause. An unreadable source arms a retry after one minute and counts an adapter error; the third error in a row pauses the module for that project and reports once. An unreadable source is never an empty list.
- Source: —. Test: —. Mark: CHANGES (input modules).

**IM-3**
- An action runs exactly once despite a crash. A crash between executing an action and writing `module_items` repeats the round; the deterministic task ID or the forge's idempotence makes the action happen once.
- Source: —. Test: —. Mark: CHANGES (input modules).

**IM-4**
- An unknown config key is an error. An unknown key under `modules.<name>`, or a module without `enabled: true`, is rejected or inert: unknown keys fail the schema, a module not enabled in the project does nothing.
- Source: —. Test: —. Mark: CHANGES (input modules).

**IM-5**
- Pause stops actions, items stay. `fanin module pause <name> [--project P]` stops every action of the module; its items stay in `module_items`, and resume continues from them.
- Source: —. Test: —. Mark: CHANGES (input modules).

**IM-6**
- Digest once a day, empty is not sent. The daily digest per project (merged, fixed, collected, exhausted, blocked) is sent once per day through notify; a day without entries sends nothing.
- Source: —. Test: —. Mark: CHANGES (input modules).

**IM-7**
- base-ci: no re-hold for the same head. The `base-ci` module creates one fix task and one hold per red base head; the same head never gets a second one.
- Source: —. Test: —. Mark: CHANGES (input modules).

**IM-8**
- nightly: two red runs, one task. Two red runs of the same workflow on one day yield one analysis task with the log digest, never one task per run.
- Source: —. Test: —. Mark: CHANGES (input modules).
