Check of mockup.html (check/check.js, Playwright in its container, no network)

PASS mockup.html (light): sum checks 9776, rows opened 444, position samples 1060, quality runs 130, axe runs 70, help bubbles 245, focus stops 296 | sums 0, moves 0, sideways 0, small targets 0, axe 0, focus 0, help 0, flow 0, requests 0, errors 0
PASS mockup.html (dark): sum checks 9776, rows opened 444, position samples 1060, quality runs 130, axe runs 70, help bubbles 245, focus stops 296 | sums 0, moves 0, sideways 0, small targets 0, axe 0, focus 0, help 0, flow 0, requests 0, errors 0
FAIL broken.html (light): sum checks 9786, rows opened 444, position samples 1065, quality runs 130, axe runs 70, help bubbles 250, focus stops 301 | sums 13, moves 2, sideways 0, small targets 0, axe 0, focus 0, help 0, flow 0, requests 0, errors 0   <- a copy with one figure off by 1.23 and one reserved height removed; it must fail, and does

What is checked, at 360x800, 412x915, 744x1133, 768x1024 and 1280x900:
- sums: on every page the rows of "What it is made of" and of the list add up to their total in whole cents, the total equals the answer, a rounding line is never larger than rounding can explain;
  every row that opens is opened (444 rows, down to the run) and the page it opens shows the amount the row showed.
- nothing jumps: positions and sizes of every block, tile, cell and reading field before and after cursor moves (pointer, touch, keys), help bubbles, split, lens, period, comparison and level changes.
- no sideways scroll: page and every element stay inside the viewport; no element scrolls sideways inside itself.
- targets: every link, button and field is at least 44x44 px.
- contrast and structure: axe-core (WCAG 2.1 A and AA) on every state, sheet and level, light and dark.
- focus: every stop is visible, has a name and a focus ring; the order follows the page; Escape closes bubble, panel and sheet; focus survives a redraw.
- flows: drill by tap and by keyboard, browser back and forward, own address per view, CSV download, add, change, remove and undo of a subscription, refused inputs in words.
- no request leaves the file; no console error.

Run: PW=<playwright module> AXE=<axe.min.js> [SCHEME=dark] node check/check.js <mockup.html> <result.json>
Pictures: PW=<playwright module> node check/shoot.js <mockup.html> <shots dir>
