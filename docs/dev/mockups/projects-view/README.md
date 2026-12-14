# Projects view: approved mockup

`index.html` is the mockup of the redesigned Projects view (round 2), approved by the owner on 2026-12-13. It is
copied unchanged: one self-contained file, inline CSS and JS, no external request. Open it in a browser.

The rules that follow from it are in [spec/ui.md](../../spec/ui.md#projects-view-redesign-specified-not-built);
where the two differ, the spec wins. The build order is in [tasks.md](tasks.md).

## What it shows

Three clickable frames: a phone (390 px) with every project collapsed, a phone with `fanin` open, and a desktop
(1180 px) with `fanin` open on Waiting with its chains unfolded. On a real phone the bar at the top switches between
the two phone frames. A button that would leave the view shows a toast that says where it leads.

## What is not the design

- The grey bar at the top, the frame captions and the toasts are mockup chrome.
- The data is invented. Projects, tasks, hosts and numbers are samples.
- The phone frames show four tabs. The real tab bar keeps its tabs (Now, Projects, Queue, Decisions, Hosts).
- The mockup is dark only. The build uses the theme tokens of the app in both themes; the hex values in the file are
  not the source.
- The mockup draws the pause the owner set as an amber "Needs you" block. Since the approval such a pause no longer
  counts as "needs you"; the spec draws it as a neutral block with the same text and button.
- The mockup was not checked in a browser before the approval.

## Known defect, to fix in the build

The chevron of the footer button "Collapse fanin" renders broken at desktop width. The build draws the same chevron
in the head and the footer button, and its render test checks both at 390 px and at desktop width.
