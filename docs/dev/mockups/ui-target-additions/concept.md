# Additions to the web UI target

Status: approved by the owner on 2026-12-27; nothing is built. Mockup: [`index.html`](index.html) (one self-contained
file, no external request; the data is invented). It extends the [target of 2026-12-22](../ui-target/concept.md).
**Where the two differ, the additions win.** Rules of record:
[ui.md](../../spec/ui.md#additions-to-the-target-approved-2026-12-27-not-built) and the
[design concept](../../design-concept.md#navigation-binding) (D48 to D51); where the mockup and these texts differ, the
texts win.

## What changes against `ui-target`

| Place | Change |
|---|---|
| Everywhere | Every name is a link; "#n ↗" opens the pull request; filters and orders are in the address; a search button jumps to anything; "‹ list, 2 of 13 ›" beside the up link after a tap in a list |
| Inbox | "Connected" instead of "Open the task"; a concept item that releases its parked tasks; one item per merge, with its protected files; "Send it back…"; "Try another fix…" |
| Work | A fourth view, Parked; a card per project with four numbers; "Last merged" instead of "Merged today"; the line "Hosts"; the fold "What is stopped"; an order that holds while it is read |
| Project page | Workers, where the open tasks stand, merges of 14 days, its hosts, its milestone, its parked tasks |
| New pages | A run, the stop of a project's merges ("main is red"), a milestone |
| System | Hosts with state, load, limits and 12 hours of history; the card for the parked tasks in Settings; the row "What is new" |

## What does not bind

Three parts of the drawing are placeholders; another approved text binds:

1. The unlock sheet and the confirm sheets: `docs/dev/mockups/passkey/`.
2. The block "Numbers" and the page "All numbers" of Report: [report](../report/concept.md).
3. The list "What is new": its own approved mockup.

The mockup works out host states and limits itself, because it has no daemon. In the product the keeper judges and the
page prints.

## Query switches

They stand before the `#`, for example `index.html?day=bad&red=you&theme=dark#inbox/h1`. The bar at the top sets most of them.

| Switch | Values (the first is the default) | Shows |
|---|---|---|
| `day` | `bad`, `normal`, `clear` | a day with trouble, a usual day, nothing waiting |
| `state` | `live`, `loading`, `stale`, `error`, `askoff` | the page states; `askoff` is the assistant switched off |
| `lock` | `open`, `locked` | approvals unlocked on this device or not |
| `signin` | `in`, `out` | signed in or not, seen in the unlock sheet with `lock=locked` |
| `red` | `fanin`, `you` | on a bad day: who acts on the red main |
| `hosts` | `5`, `2`, `12` | the number of hosts |
| `theme` | `system`, `light`, `dark` | the theme |
| `chrome` | `1`, `0` | the bar with the mockup's controls; `0` hides it |
