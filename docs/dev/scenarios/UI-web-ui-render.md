## Web UI render check

**UI-1**
- CI renders every web UI view (`inbox`, `board`, `task`, `hosts`) at 1280, 390, 360 and 320 px and in landscape (844x390) from fixture data served by a
  fixture fanind (the real `api.Server` and embedded UI over an in-memory source), and uploads the pictures as the
  artifact `fanin-render`.
- Source: —. Test: `internal/api/renderfixture/fixture_test.go`, the `render` CI job. Mark: CHANGES (new).

**UI-2**
- The render fails on a page error, a request that answers 4xx or 5xx or fails, or a page wider than its viewport.
  The script presses no answer, go, cancel or hold button.
- Source: —. Test: `scripts/render/selfcheck.test.js` (Node, run by the `render` CI job). Mark: CHANGES (new).

**UI-3**
- `wire.Run` carries `host`, `agent`, `kind`, `runtime`, `model` and `context_pct`, read from the run's store
  columns and the effective worker kind of its task. A run with an unknown host or kind, or of a project that left
  the config, leaves those fields empty and the snapshot still answers.
- Source: —. Test: `internal/api/api_test.go`, `internal/api/renderfixture/fixture_test.go`, `cmd/fanind/runkinds_test.go`. Mark: CHANGES (new).

**UI-4**
- A project's derived colour is `PALETTE[fnv1a32(name) % 8]` over the UTF-8 bytes of its name, with the palette
  `blue`, `amber`, `violet`, `teal`, `rose`, `green`, `orange`, `cyan` in that order. It depends only on the name,
  so it is the same on every start and in every view; `color` in `projects/<name>.yaml` overrides it.
- Derived colours do not collide while the palette suffices: configured colours count as taken, then projects in
  name order get their hashed colour if free, else the next free one in palette order; with more projects than
  colours the repeats are spread evenly. The result depends only on the set of projects and the config.
- Source: —. Test: `internal/palette/palette_test.go`, `internal/config/config_test.go`, `cmd/fanind/projectinfo_test.go`. Mark: CHANGES (new).

**UI-5**
- A `color` override must be one of the eight palette names, lower case. Any other value, an empty one or another
  case fails config validation with the project file and `/color` named and the allowed names listed.
- Source: —. Test: `internal/config/config_test.go`, `internal/palette/palette_test.go`. Mark: CHANGES (new).

**UI-6**
- The snapshot's `project_info` has one entry per name in `projects`, in that order: `name`, `host`, `forge`,
  `worker_kind`, `runtime`, `max_parallel`, `paused` (a pause flag is set, requested or in force), `color` (the
  effective palette name) and `color_source` (`derived` or `override`). A project whose config cannot be read,
  or that left the config, keeps its entry with `error` set, the derived colour and its pause flag; the snapshot
  still answers. `projects` stays as it is.
- Source: ui-review-2026-11-28 "Proposed API additions" #2. Test: `internal/api/api_test.go`,
  `internal/api/projectinfo_test.go`, `internal/api/renderfixture/fixture_test.go`, `internal/store/pause_test.go`,
  `cmd/fanind/projectinfo_test.go`. Mark: CHANGES (new).

**UI-7**
- Every open task is listed in exactly one board stage of its project: `next`, `waiting`, `decisions`, `running`
  or `gating`. `running` gives the latest run's id, slot, host and start; `gating` gives the PR and the gate stage
  (`checking`, `ready`, `merging`; `post_merge` is `merging`). A task that moves state moves stage in the next
  snapshot; a blocked queued task stays in `next`; a task with a run but no PR has no `pr`. `ready` stays a subset of
  `gating`, and the ST-2 sections keep their content.
- Source: —. Test: `internal/api/board_test.go`, `internal/api/renderfixture/fixture_test.go`. Mark: CHANGES (new).

**UI-8**
- The board's `failed` section counts the project's failed tasks and lists the newest four, last updated first,
  each with its reason (the detail of its latest state change). Failed tasks stay under `waiting`.
- Source: —. Test: `internal/api/board_test.go`. Mark: CHANGES (new).

**UI-9**
- Extends ST-3. Each `snapshot.hosts` entry carries `capacity` (the sum of `max_parallel` of the projects on the
  host), `used` (unfinished runs whose worker lives there), `projects`, `reachable` and `last_seen`. A host
  without projects has capacity 0 and the hosts view still renders. An unreachable host keeps its capacity, used
  slots and projects, with `reachable` false and the time it was last read. A project moved to another host
  counts toward the new host's capacity, while its still-running run keeps a slot on the old host.
- Source: ui-review-2026-11-28 "Proposed API additions" #4. Test: `internal/api/hosts_test.go`,
  `internal/api/renderfixture/fixture_test.go`, `cmd/fanind/placement_test.go`. Mark: CHANGES (new).

**UI-10**
- `GET /api/v1/tasks/{id}` answers one task, open or closed, with all its runs (each with its pane `tail`, capped at
  `api.MaxTailBytes`), every question with its answer and who answered it (`owner`, `pane`, `fanin`), its gate
  verdicts and its event log. A task without runs answers `runs: []`; a task closed before a restart still answers.
  An unknown id is a 404 `not_found`, a malformed id a 400 `bad_request`, an unreadable store a 500 `internal` with
  no part of the task. The snapshot never carries `tail`.
- Source: —. Test: `internal/api/task_read_test.go`, `internal/store/task_questions_test.go`. Mark: CHANGES (new).

**UI-11**
- Every `gate_verdict` event the scheduler records carries a structured detail (`model.GateVerdict`: `gate`,
  `state` green, pending or red, `ready`, `pr`, `repo`, `head`, `summary`, `reviewer`, `at`). The board's ready
  entries and each open task of the snapshot and of `GET /api/v1/tasks` expose it as `gate_verdict`, with `pr_url`
  built by fanind from the forge's base URL, the repo and the PR number; a forge without a base URL, or a verdict
  without a repo, leaves `pr_url` empty.
- An old event with the `ready #<n>: <line>` detail still parses, and `fanin overview` prints the same text as
  before. A detail that parses as neither is marked `unparsed`: the snapshot still answers, the board lists the
  task under waiting, not ready, and the error is logged once per event, never a crash.
- Source: —. Test: `internal/model/verdict_test.go`, `internal/api/verdict_test.go`, `internal/api/board_test.go`,
  `internal/api/board_stages_test.go`,
  `internal/sched/verdict_test.go`, `internal/forge/prurl_test.go`, `cmd/fanind/prlinks_test.go`,
  `cmd/fanin/cmd_overview_test.go`. Mark: CHANGES (new).

**UI-12**
- The pipeline view's layout is a pure function of the snapshot. Columns run Queued, Needs you (`needs_owner`,
  `paused`, `failed`, open decision tasks and any task whose `attention.owner` is set, except `go`), Running, Gating, Merging (`post_merge`) and Done; a task is one node
  in one column. There is one lane per project in `projects` order, none for a project with nothing open and no
  done task. Each lane holds its chains (connected over `after`), ordered by their earliest stage, then creation,
  then id; inside a chain a task sits on the row of its lowest upstream and drops a row when the cell is taken, so
  the same snapshot always gives the same layout. An edge runs from the waiting task to the task it waits for; it
  is `hot` when that task is stuck, `dead` when it failed or was canceled, and absent when it is not in the
  snapshot. A stuck task counts the open tasks that transitively wait on it. A lane's done tasks fold into one
  "n done" toggle (`board.done.count`) and unfold on request. A dependency cycle still lays out.
- Source: concept "Pipeline view". Test: `scripts/render/pipeline.test.js` (Node, run by the `render` CI job). Mark: CHANGES (new).

**UI-13**
- The web UI has a `#pipeline` view, read-only, drawn from the snapshot (`tasks`, `board`, `runs`, `locks`, `holds`,
  `project_info`): stage columns with counts, a lane per project with slot use, host, worker kind, lock, hold and
  pause chips, a node per task linking to its task page, edges and the "n done" toggle. The render check opens it
  at 1280 px from the fixture and fails when a column, a lane's nodes, an edge or the toggle is missing.
- Source: concept "Pipeline view". Test: `internal/api/web_routes_test.go`, `scripts/render/app-requests.test.js`, `scripts/render/shoot.js` (the `render` CI job). Mark: CHANGES (new).

**UI-14**
- Selecting a pipeline card shows the task in the inspector, a permanent column beside the board (UI-R41) that never
  moves or rescales the board. Selecting scrolls the card into view when it is off screen; closing (the close button
  or Escape) empties the inspector and restores the page scroll from before the first selection. The "Now" box explains the
  node's state and offers the owner actions through the existing owner API: an open question's options and free
  text (answer with `question_id` and `revision`), go on a ready PR, lift on the hold a task is the fix for or a
  held merge, and resume on a failed or paused task, cancel on a failed one. Go, lift and cancel use the one confirmation (UI-R07).
  Cancel sits apart from Resume.
- Source: concept "Detail panel". Test: `scripts/render/drawer.test.js` (a real browser against a stub daemon, the `render` CI job). Mark: CHANGES (new).

**UI-15**
- The web UI has a "Needs you (n)" header link, on every view, whose count is the length of the triage queue and
  which stays at zero. It opens the review page (UI-R13b) that walks the queue one item at a time in a fixed order:
  open questions (oldest first), PRs ready for go, failed runs, dead waits (not when the upstream is itself a failed
  run in the queue), holds, paused projects (only an automatic pause, `project_info[].pause_source` `auto`, or an owner
  pause whose `resume_at` has passed; an owner pause with no deadline shows as paused on Projects and Hosts, not here). Each item shows the drawer's Now box and what it blocks. After an
  owner action resolves the item the card turns into "Resolved: <action>" and the mode advances to the next pending
  item (at once under reduced motion, else after 500 ms); a refused action leaves the card. Later skips an item
  until the end; progress is the text "3 of 8" and one dot per item (done, later, current, pending), the dots are no buttons; the end state
  is "Nothing needs you", "All done · n handled" or "Done for now · n handled · m left for later" with a button that
  reopens the later items. An item that vanishes on a refresh is shown as "Resolved elsewhere", new items append,
  and the position never changes by itself. Keys: `j` `→` `↓` `n` next, `k` `←` `↑` `p` previous, `1`-`9` the
  numbered option or action, `g` go (second press confirms), `l` later, `o` open the task in the pipeline, `Esc` leave
  (Enter too at the end); a digit on an answer only selects it and Enter sends it; a horizontal swipe moves on touch,
  but not when it starts within 30 px of the screen edge. Leaving restores the view underneath unchanged.
- Source: concept "Review mode". Test: `scripts/render/review.test.js` (a real browser against a stub daemon, the `render` CI job), `internal/api/web_routes_test.go`. Mark: CHANGES (new).

**UI-16**
- At a phone or tablet width (1099 px and below) the `#pipeline` view is one collapsed card per project instead of the graph,
  most urgent project first (needs you, then being fixed, then moving), every card closed at first (UI-R51). The card header is one
  tap target (project, hold, lock and pause marks, slots used, chevron) over a summary of the counts needing you,
  being fixed, moving, queued and done. An open card shows the hold, lock and pause banners (their one button opens the item in review), the tasks that
  need the owner or are being fixed, and the lists Running, In gate, Waiting and Done (UI-R51); a waiting chain is one
  row with the waiting task above the task it waits for. A row carries the title, state pill and PR number; the reason and the "blocks n" count only when the task waits for the owner or is stuck.
  Its one button opens the task page (UI-R10) as route `#task/<id>`; there is no bottom sheet on a phone. A fixed tab bar with Needs you
  (its count the triage queue), Inbox, Board, Pipeline and Hosts replaces the header nav; every touch target is at
  least 44 px high. The review mode works at that width with the actions in the card's one row (UI-R13c). Widening the
  window switches back to the desktop graph.
- Source: concept "Mobile (390 px)". Test: `scripts/render/phone.test.js` (a real browser at 390 px against a stub daemon), `scripts/render/shoot.js` (the fixture at 390 px), both in the `render` CI job, `internal/api/web_routes_test.go`. Mark: CHANGES (new).

**UI-17**
- Phone hotfixes from the phone review. The gate verdict in the drawer and the review pass renders as text: gate,
  state, the PR as a link when the forge has a base URL, the head cut to 7 characters, the reviewer. A task link works
  as `#task/<id>` and as `#/task/<id>`, the form the notifications use (`internal/notify` `taskPath`; a Go test ties the
  constant to `app.js`). Without a hash the phone opens the pipeline, a wider window the inbox. "Nothing waits for you"
  shows only when the Needs you count (questions, go, failures, dead waits, holds, paused projects) is zero; otherwise
  the empty inbox says how many items need the owner. Form fields are at least 16 px so iOS does not zoom on focus.
  An open phone project card lists the tasks that move or need the owner and folds the queued ones into one row
  "n queued · show".
- Source: the owner-approved phone review of the web UI, 2026-12-02. Test: `scripts/render/drawer.test.js`,
  `scripts/render/phone.test.js` (the `render` CI job), `internal/notify/link_internal_test.go`. Mark: CHANGES (new).

**UI-R01**
- Every web and API answer carries a `Content-Security-Policy` without `unsafe-inline` (`script-src 'self'`,
  `manifest-src 'self'`, `frame-ancestors 'none'`) and `X-Content-Type-Options: nosniff`. The page has no inline
  script or style; `el()` applies `style` through the CSSOM. The UI footer and `GET /api/v1/health` show the build id.
- Source: the owner-approved web UI review of 2026-12-02 (C1 part 1, A5, E6). Test: `internal/api/security_headers_test.go`.
  Mark: CHANGES (new).

**UI-R04b**
- The drawer head is a grid: row 1 the task id (one line, ellipsis, full id as tooltip) and the 44x44 px close button
  "Close task details" at the top right, row 2 the title, row 3 the chips (state pill, project, PR link). The drawer
  takes focus on open, Esc closes it and returns focus to the opener, a live re-render keeps the focused control and the
  drawer scroll, the selected node is not covered (the inspector is a column of its own, UI-R41), and the width is
  400 px from 1200 px and 360 px below.
- Source: the UX review of 2026-12-05. Test: `scripts/render/drawer.test.js`. Mark: CHANGES (new).

**UI-R04**
- Layout fixes. The sticky rule applies to the page header only (`body > header`), so the drawer head is no second
  banner. The drawer head layout is UI-R04b. A dependency between two tasks of one column is drawn vertically from the top of the waiting node to the
  bottom of its predecessor (`Pipeline.edgePath`, the layout hands over `sameCol`). Render checks: no edge ends outside
  its node, a queued task (a rail count, UI-R41) draws none, and no more than three edge ends lie within 8 px of one point.
- Source: the owner-approved web UI review of 2026-12-02 (D3, D2) and the UX review of 2026-12-05. Test:
  `scripts/render/pipeline.test.js`, `scripts/render/drawer.test.js`, `scripts/render/shoot.js`. Mark: CHANGES (new).

**UI-R05**
- The UI tests have one foundation. Pure Node tests (`pipeline.test.js` and the unit tests) run in `make ci`; the browser
  tests run as `make ci-ui` in the pinned Playwright container against the render fixture server and are required for
  a PR that touches `internal/api/web`. The fixture server answers a client's next owner command with 409 `stale`, 409
  `conflict` or 503 `busy` when `POST /_fixture/next-answer?answer=stale|409|503&client=<id>` armed it for that client
  (once; any other answer or no client is a 400 and arms nothing; a command of another client, named by its
  `X-Fixture-Client` header, never takes it); the browser intercepts only network errors. The browser tests share `scripts/render/helpers.js`,
  check the request the page sends instead of the page's source, and cover the failure paths of `app.js` (first load
  fails, a command message and a typed draft survive a refresh, the stream drops). The render check also runs at 320,
  360 and 390 px wide and in landscape at 844x390, and fails when the body scrolls sideways.
- Source: the owner-approved web UI review of 2026-12-02 (C6, A7, E5) and the phone review (M5, M6, M19). Test:
  `internal/api/renderfixture/fixture_test.go`, `scripts/render/*.test.js`. Mark: CHANGES (new).

**UI-R16**
- First load, messages and freshness. A failed first snapshot is retried on the backoff 1, 2, 5, 10 s (the last step
  repeats) while the event stream connects on its own; the page shows "fanind does not answer. Next try in N s." with a
  "Load now" button and never claims last data when there is none. Action messages and load messages are apart: an
  action error (`#notice`, role alert) stays until closed or the next action succeeds, a success is confirmed briefly
  (`#done`, "Answer sent"), a read error is a note over a view that stays readable. The error body is read defensively
  (`{error:{code,message}}`, a string error, or a non-JSON body falls back to the status line); the stubs build it with
  `apiError` in `helpers.js`. On `visibilitychange` (visible) and `online` the snapshot is read and the stream reopens.
  The header reads "live · updated 8 s ago"; after 60 s without data (stream down or reads failing) a band says "State of
  11:42, reconnecting" and the action buttons are disabled with that reason. A failed send keeps the input and offers
  Retry (not for a refusal that sending again cannot change).
- Source: the owner-approved web UI review of 2026-12-02 (U1, U2, C3) and the phone review (M20). Test:
  `scripts/render/freshness.test.js`, `scripts/render/app-errors.test.js`. Mark: CHANGES (new).

**UI-R03**
- Drafts survive rendering. Every free-text answer (drawer, task page, review, inbox, decision correction) is a 16 px
  textarea whose text lives in one map keyed by question id, so a draft never moves to another question when the
  selection changes. The map is kept in `localStorage`, so a draft survives a dropped connection and a reload; it is
  dropped when the answer is sent and when its question is no longer open. A repaint gives the field with focus its
  focus and caret back. A snapshot read that serializes like the last one repaints nothing.
- Source: the owner-approved web UI review of 2026-12-02 (U3, U12) and the phone review (M9, draft part). Test:
  `scripts/render/drafts.test.js`, `app-errors.test.js`. Mark: CHANGES (new).

**UI-R06**
- Every read and every command needs the owner; only `GET /api/v1/health`, `whoami`, the static page and the sign-in
  routes are open. The owner signs in through OIDC (authorization code with PKCE) against the configured issuer; fanind
  checks state, nonce, signature, `iss`, `aud` and `exp` of the id token and the allowed subject or email, then sets
  its own session cookie (HttpOnly, SameSite=Lax, Secure over HTTPS, 30 days, renewed on use). The event stream works
  with the cookie. An expired session returns to the exact route after sign-in; a 401 during an action repeats it once
  signed in. A refused identity, a bad state or token and an unreachable provider fail closed. The bearer owner token
  keeps working for the CLI and scripts. The header shows the user and a sign-out; the page holds no token.
- Source: the owner-approved web UI review of 2026-12-02 (C1 part 2, E1 option b, U11, A6), phone review M21, decision E-M5.
  Test: `internal/api/oidc_test.go` (`TestUIR06*`), `internal/config/oidc_test.go`, `cmd/fanind/oidc_test.go`,
  `scripts/render/auth.test.js`. Mark: CHANGES (new, breaking for unauthenticated readers).

**UI-R07**
- One confirmation and one answer pattern in every view (inbox, board, drawer, sheet, review). Go (merge), Cancel,
  hold Lift and project Resume send nothing on the first click: the button arms, says "Confirm <action> · 4s" and
  counts down, the second click within 4 seconds sends it, and after 4 seconds (or on any other arm, selection or
  navigation) it disarms. Lift and project Resume name their effect in the button ("Lift hold · 18 tasks start"). Answers:
  with a mouse an option is one click; with a keyboard a digit only selects and Enter sends; on touch
  (`pointer: coarse`) the options are radios with the recommended one preselected and labelled, and a footer button
  "Send: <choice>" sends. After an answer the sheet opens the next open question, review advances. Lists and
  banners never act: a phone row has one 44 px button on the right that only navigates and says where (Answer,
  Review, Open); the banners' one button opens the item. Lift and Resume are in the detail footer, the hold detail
  links its fix task with state and age, Cancel never sits next to Resume. The review footer is one row in the card (main
  action, Later, Show in the pipeline) and a swipe from the screen edge pages nothing.
- Source: the phone review of 2026-12-02 (one confirmation, select-then-send, one-button rows). Test:
  `scripts/render/confirm.test.js` (injected clock, a real browser against a stub daemon), `drawer.test.js`,
  `review.test.js`, `phone.test.js`. Mark: CHANGES (new).

**UI-R15**
- Every queued task says why it waits. The snapshot gives it `waiting` (`kind`, `short`, `text`, and `root` for a
  chain member), derived in `model.WaitingOf` next to the scheduler rules that cause the wait, in the order they
  apply: a predecessor that is not done (`predecessor`: "waits for fanin-105, which waits on open PR #159 of
  fanin-206: one open PR per project", naming the root of the chain), an open owner question (`owner_question`),
  a paused project (`project_paused`), the active PR limit (`active_pr`) or the parked ceiling (`parked_ceiling`),
  a hold that stops dispatch (`hold`), a fix-lane task already started (`fix_lane`) and all slots busy
  (`slots_busy`). A task nothing holds back has no `waiting` and starts on the next tick. Every project with ready
  tasks and no worker has `project_info.why_nothing`, one line "N ready tasks wait, none starts: <reason>". The
  pipeline row shows `short`, the detail shows `text`, the lane head shows `why_nothing`; the sentence "Starts on the
  next tick" appears only for a task without a reason.
- Source: the owner-approved phone review of 2026-12-02 (M4), decision E-M11 option b. Test:
  `internal/model/waiting_test.go` (one case per kind, chain root, dead predecessor, cycle, project line),
  `internal/api/waiting_test.go`, `scripts/render/waiting.test.js`. Mark: CHANGES (new).

**UI-R13b**
- "Needs you" is a page like Pipeline and Hosts. Desktop: `#needs` is a routed view in the main container under the
  one sticky header; "Needs you" with its count badge is a nav link beside Pipeline, Decisions and Hosts and is marked
  active there. There is no overlay, no header button and no title bar or close button of its own; the "n of m"
  counter and prev/next sit in the view body. The view, its progress bar and its action bar have the width of the main
  container that Hosts uses; the item is a `.card` (one radius token) with no nested bordered box and no 13px text,
  its heading is the card's `h2` (UI-R13c), the kind label is the pipeline's small pill. The actions follow the content on
  the desktop; the phone keeps the tab name "Now" and shows the same items in the
  same order. An empty queue is one `.muted` line, as on Hosts.
- Source: the owner's render review of 2026-12-05 (follow-up to UI-R13). Test: `scripts/render/ownerview.test.js`
  (Needs you, Pipeline and Hosts at 1440x900 and 390x844, the empty state), `scripts/render/review.test.js`. Mark: CHANGES (new).

**UI-R13c**
- One card for every item of the Needs you page, at most 720 px wide and centred (padding 20 px, 16 px at 1099 px and
  below). Row 1: kind pill (fit-content, never stretched), project and task id as a link to `#task/<id>`. Row 2: the
  question (for a question) or the title as `h2`, 18 px, in full. Row 3, only when the task blocks others: "Blocks:
  <id>, <id>, <id> +N more" (at most three ids, each a link to `#task/<id>`). Row 4: the options, at least 44 px high at
  1099 px and below and with a coarse pointer, radio inputs 22 px. Row 5, 16 px under the options, one row: the main
  action (Send on touch), Later, and the link "Show in the pipeline" (it replaces "Open task"). The keyboard hints
  ("1-9 answer, J/K next/previous") follow on one line and are hidden with a coarse pointer. No action sits at the
  bottom of the viewport.
- Source: the owner's measurement of the question card at 1440x900 and 390x844. Test: `scripts/render/review.test.js`
  (question card at 1440, 1024 and 390). Mark: CHANGES (new).

**UI-R14a**
- Focus, dialogs and names. The task drawer is a `<dialog>` labelled by its title (on the desktop the permanent
  inspector of UI-R41, opened without moving focus; modal on the phone): selecting a task moves focus to the title, Esc
  empties it and focus goes back to the node. The review pass
  stays a page (UI-R13b): entering it focuses the item heading, leaving it focuses the opener again, never a hidden
  button. The phone tab reads "Now 3 need you" to a screen reader. A node's name starts with its visible title, then
  state and id; nodes sit in the DOM in lane and column order. A skip link is the first tab stop, and each view has its
  own title with the counter ("(8) Pipeline · fanin"). axe-core finds no violation on any view of the render fixture.
- Source: the owner's review of 2026-12-02 (U8, U9, M26) and the split of UI-R14 of 2026-12-05. Test:
  `scripts/render/a11y.test.js`. Mark: CHANGES (new).

**UI-R14b**
- Type scale and target sizes. One scale lives as custom properties next to the color tokens and every view uses it:
  desktop font 12/13/15/18 px (12 px is the smallest and the pipeline is no longer zoomed, so it stays 12 px), phone
  (1099 px and below) in rem 13 (meta)/14 (secondary)/16 (body)/20 (titles) so the system font size applies, space
  4/8/12/16/24, radius 6/10; form fields stay at 16 px against the iOS zoom. For a coarse pointer and up to 1100 px
  width (a 1024 px tablet reports a coarse pointer only on some devices) every button, list link and field is at least
  44 px high, the main action (review footer, Send, sheet actions) 52 px, with at least 8 px between two targets;
  named: the task id links in Decisions, "Review all" on Now, "← Back" on the task page, the queued, done and backlog
  fold buttons and the radio inputs of question options. Keyboard hints are hidden on `hover: none` and coarse
  pointers; below 480 px height the header and the tab bar are 44 px and the review footer is one line. At 320 px
  nothing scrolls sideways (render check, as does the landscape viewport).
- Source: the owner's review of 2026-12-02 (D5, M13, M14, M17, M19, decision E-M4) and the split of UI-R14 of
  2026-12-05. Test: `scripts/render/typescale.test.js`, `scripts/render/viewports.test.js` and the shooter. Mark: CHANGES (new).

**UI-R14c**
- Wording, times, theme and install. An empty state names its cause and the next step ("Nothing is in the pipeline. No
  project has an open task; add one with fanin task add."); no text says "next tick" (a task without a reason "starts
  when a worker slot is free"). "CI red" appears only for failed checks; any other red gate reads "gate red". "Being
  fixed" names problems the worker owns, "Show in the pipeline" is the review link. A time reads relative ("3 h ago")
  with the absolute time as the tooltip. An unknown route shows "There is no page "x". This is the start view." and
  lands on the start view. The root's `data-theme` (dark, light, none for the system scheme) is toggled by a button in
  the header, behind a ⋯ menu at 860 px and below, remembered in `localStorage`; in the dark scheme an overlay (drawer,
  sheet, menu) is a lighter step than the cards. The viewport has `viewport-fit=cover` and every edge pads by its
  `env(safe-area-inset-*)`; a web manifest (standalone, icons 192 and 512), `apple-touch-icon` and light and dark
  `theme-color` make the UI installable. No service worker, no offline mode.
- Source: the owner's review of 2026-12-02 (U13, M22, D10, M25, decision E-M6) and the split of UI-R14 of 2026-12-05.
  Test: `scripts/render/install.test.js`, `attention_test.go` `TestUIR13RedGateKind`, `web_routes_test.go`. Mark: CHANGES (new).

**UI-R14d**
- Brand icons. `index.html` links `favicon.svg` and `favicon.ico` as `rel=icon`; `/ui/favicon.svg`, `/ui/favicon.ico`,
  `/ui/apple-touch-icon.png`, `/ui/icon-192.png` and `/ui/icon-512.png` answer 200 with their type and the bytes of
  `docs/brand/icon` (`make sync-icons` copies them); an unknown `/ui/icon-x.png` is 404; `/favicon.ico` redirects to
  `/ui/favicon.ico`. The render check loads every icon link and manifest icon without a 404.
- Source: the owner, 2026-12-17 (the favicon did not match the logo). Test: `web_routes_test.go`
  `TestUIR14d_IconsAreTheBrandFiles`, `scripts/render/install.test.js`. Mark: CHANGES (new).

**UI-R17**
- `#decisions` is the read-only "Decisions log". Title without a count; the line "What workers decided, as written into
  the specs. Read-only: to overturn one, open its task."; the groups Project (All and each project) and State (All,
  confirmed, pending, void, overturned) as wrapping `aria-pressed` buttons; a Search field (question, choice, task id);
  a `role="status"` line "n of N decisions · newest first"; one row per decision (project marker, task id, time,
  question, "→ choice", state dot and word, one "Open" button to the task with its Decisions section open); 50 rows per
  page and "Show more". A filter with no match says "No decisions match <filters>." with "Clear filters". An unreadable
  read shows the error with Retry and keeps the stale rows, never "No decisions". The log has no Confirm, no Overturn
  and no Accept all. Controls are 44 px high on a touch screen or at 1099 px and below; nothing scrolls sideways at 320,
  390, 1194 and 1440 px.
- Source: owner task fanin-1064 (replaces fanin-519). Test: `scripts/render/decisions.test.js`,
  `internal/api/renderfixture/fixture_test.go` (`TestUIR17_FixtureServesDecisions`). Mark: CHANGES (rewritten).

**UI-R19**
- No Decisions nav link, tab or badge exists. The desktop nav has no Decisions link; the phone tab bar is Now, Projects,
  Queue, Hosts (Hosts only with host data), never more than 4 tabs, each at least 44 px high and 64 px wide with a one-line
  label. The decisions log is the item "Decisions log" of the header "⋯" menu on every device, and "All decisions in
  <project> →" at the end of a task's Decisions section leads to it filtered. There is no `aria-label="Decisions, N open"`
  anywhere and `openDecisions` does not exist.
- Source: owner task fanin-1064 (replaces fanin-522). Test: `scripts/render/decisions.test.js`,
  `scripts/render/phone.test.js`. Mark: CHANGES (rewritten).

**UI-R19**
- The desktop pipeline (from 1100 px) has an insight strip between the header and the canvas: `<section class="insight"
  aria-label="Summary">`, one row 44 px high, gap 8 px, outside the canvas so it neither scrolls sideways nor zooms.
  Its buttons, in this order: "<n> need you" (owner tone, opens the review like the header button), "<n> being fixed"
  (warn, selects the first task whose attention is not the owner's), "<n> running" (running, selects the first
  running task), "<n> in gate" (gating, selects the first gating or merging task), "<n> merged today" (done, no
  action; its title lists the last five merge titles), then one
  "PR limit: <project> <active>/<max>" per project whose `active_prs` reached `max_active_prs` > 0 (warn, scrolls to the
  lane head), at most three, then "+N more". The five numbers are the counts of `nowGroups` (`now.js`), the same as the
  phone's Now tiles. A zero item stays, muted. Selecting scrolls the card to the centre and selects it with
  `pipeSelect`; a task without a card (queued) shows in the inspector only. When the row overflows (1100 px), the labels of zero
  items go first, then the PR limit items collapse into "PR limit: n projects". Every button has a text label and an
  aria-label that starts with its visible text and adds the action ("3 need you. Open the review"); the strip comes
  before the nodes in the tab order, and a focused strip button keeps focus across a live re-render. The phone has no
  strip.
- Source: the owner's task fanin-520 of 2026-12-06 and the concept's insight strip
  (`docs/dev/mockups/pipeline/concept.md`). Test: `scripts/render/insight.test.js` (1440x900, 1100x768 and 390x844
  against the render fixture, and a stub daemon with projects at their PR limit). Mark: CHANGES (new).

**UI-R13**
- `attention.owner` (except `go`) decides the owner stage: a queued or running task with an open question is in the
  Needs you column, never in the queued fold, with the pill "asks you" and its question as the sub line; a PR that
  waits for the go keeps its gating stage. The column head's title names the items that are not tasks of that column
  (UI-R13 tests: `attention_test.go`, `scripts/render/pipeline.test.js`, `needs.test.js`).
- The attention `go` ends with the recorded go, not with the merge: once an `owner_go` is newer than the verdict,
  `gate_verdict.ready` is false in the snapshot, the task list and the task read, and the PR leaves `board.ready`, until a newer ready verdict asks again
  (UI-R13 tests: `gate_head_test.go`, `board_stages_test.go`).
- A red gate names its real cause. `gateRedKind` (`internal/api/attention.go`) sorts a gating task's red verdict into
  `review_open` (summary has "review: not ready" or "no review for head", "review has no verdict"; reason "Review not ready yet: the reviewer
  or the worker continues"), `conflict` ("CONFLICTING"; "Merge conflict: the worker rebases") `ci_red` (summary has
  "failed: "; "CI red: the worker fixes it") or `gate_red` (anything else, e.g. a timeout; "Gate red: the worker looks
  into it"); none is the owner's. The verdict carries its gate `reason` (`ci_red`, `conflict`, `review_not_ready`,
  else `gate_red`, so a closed PR or a wrong base is never CI red); only a verdict recorded without a reason is read
  by its summary (`TestUIR13RedGateKindFromReason`). One label table (`Pipeline.RED_KINDS`) gives the pill
  "review open", "conflict" or "CI red" on the node, the Now row and the task page; only the checks-failure task shows
  "CI red", and a pill never cuts in a commit hash (UI-R13 tests: `attention_test.go` `TestUIR13RedGateKind`,
  `scripts/render/pipeline.test.js`, `redgate.test.js`, `now.test.js`, `taskpage.test.js`).
- One owner view. The snapshot delivers per open task its `stage` (queued, owner, running, gating, merging, done) and
  its `attention` (`kind`, `reason`, `owner`, and `dead` for a dead wait), derived in Go; per project `slots_used`
  and, above `max_parallel`, `slots_note` naming the cause (a fix-lane task passes the limit, or the limit was
  lowered below the runs in flight); and `merged_today`, the done tasks of the clock's day, newest first. The attention
  kinds `question`, `go`, `failed` and `dead_wait` (on a canceled task) are the owner's; `paused`, `asks`, `ci_red`, `review_open`, `conflict`, `gate_red`,
  `held` and the other dead waits are stuck. The browser only draws: one function "what needs the owner" (the
  questions, the tasks with an owner attention, the holds and the paused projects) feeds the counter, the order of the
  cards and the review pass; one `actions.js` holds every owner action (request, confirmation, message), used by every
  view. Desktop: Pipeline is the start page, "Needs you" replaces the Inbox, the Board is gone and `#inbox` and
  `#board` redirect to `#pipeline`. Phone: the start page is "Now" with the sections Needs you, Running, Gate & merge, Being
  fixed, Queued (the next task and "Open the Queue (n)"), Done (merged today), Today and Projects in that order (UI-R41), an empty one saying so in one line, summary tiles that jump to their section, the
  review pass as a link in Needs you; the tab bar has Now (with the one counter), Projects and Hosts (only with host
  data). State is colour plus word; the project colour is a narrow bar beside the name. The drawer's stage bar derives
  the stage from the last run and shows a pause or failure as its own warning marker; slots over capacity are drawn in
  the warning colour with the note as tooltip.
- Source: the owner-approved web UI review of 2026-12-02 (E2 option b, E8 option b, A4, A2, U6, U7, D9, D6) and the
  phone review and mockup (M1, M2, M10, M24, M27; E-M1, E-M7). Test: `internal/api/attention_test.go`,
  `scripts/render/now.test.js`, `scripts/render/needs.test.js`, `scripts/render/actions.test.js`. Mark: CHANGES (new).

**UI-R09**
- The event log keeps no per-report noise. A worker's usage report adds to the run's running total (`runs.total_tokens`,
  `billable_tokens`, the ledger) and appends no `token_usage` event; the scheduler's budget check is a queued check per
  run, cleared once it ran. Migration 0035 deletes the old per-report `token_usage` events of runs and keeps the totals
  and the headless calls' events (pick, plan, review). `/api/v1/events` replays at most a page (`limit`, default 500,
  at most 2000); a longer replay ends with a `page` event naming the next cursor (`after=<next>`) and closes, and a
  replay that fits stays open for new events. The Go client and the web UI follow the pages.
- Source: the owner-approved web UI review of 2026-12-02 (A8). Test: `internal/store/budgetcheck_test.go`
  (`TestUIR09*`), `internal/api/events_page_test.go`, `internal/api/client/client_test.go`
  (`TestUIR09ClientEventsFollowsThePages`). Mark: CHANGES (new).

**UI-R12**
- The pipeline is dense on the desktop and the phone. Desktop: tasks without edges stack column-wise inside a lane and
  share a row when their column is free there; chains keep their own rows because the edges carry the information. The
  queued column of a lane with more than five queued tasks folds into one `+n queued · show` stub; the column head still
  counts them. A lane of a project without open work is one compact row (name, last merge) that expands on click; the
  fold states are remembered. The pipeline is not zoomed (UI-R14b) and fits the page width (UI-R41); node text is at
  least 12 px. Queued tasks are counted in the Queued rail instead of drawn (UI-R41), so the queue never makes a lane
  taller. Phone: a chain folds into one row (`Chain · n tasks · next: <title>`) that a tap
  opens; slots read `n of m slots` or `slots full`; the summary counts `running` and `in gate` apart and names one
  state word and one icon per state; a waiting row shows its reason (UI-R15). The render check runs a large fixture
  (8 projects, about 120 open tasks in one) with a height budget: the 120 queued tasks are one rail card, not 120
  cards; at 390 px the page stays within its budget.
- Source: the owner-approved web UI review of 2026-12-02 (D1, D4, E4 option c) and phone review (M3, M23, M4), owner
  addition 2026-12-05, revised by UI-R41 (2026-12-15). Test: `scripts/render/pipeline.test.js`, `scripts/render/phone.test.js`,
  `scripts/render/shoot.js` (`pipeline-large`, `pipeline-phone-large`), `internal/api/renderfixture/fixture_test.go`.
  Mark: CHANGES (new).

**UI-R11**
- The scripts are ES modules without a build step: one `<script type="module" src="app.js">`, explicit imports, no
  global script order. The state lists and the state table (label, colour, column) are exported once from
  `pipeline.js`; the table has a row for every Go task state, `canceled` included. The phone and narrow breakpoints
  and the lane head height are named constants that match `style.css`. The snapshot is indexed once (task by id, last
  run by task). A task that vanished between two snapshots counts as "done, next" in the review. An unexpected error
  or an unhandled rejection shows in the message line.
- Source: the owner-approved web UI review of 2026-12-02 (A3, E7 option b, C7, C5, C10). Test:
  `scripts/render/modules.test.js`, `scripts/render/pipeline.test.js`, `scripts/render/review.test.js`,
  `scripts/render/app-errors.test.js`, `internal/api/web_routes_test.go`. Mark: CHANGES (new).

**UI-R10**
- The task page loads the task through `GET /api/v1/tasks/{id}`, not the snapshot, so a done or canceled task shows its
  title, "merged 10:41", the PR link, its runs and its history; an id the daemon does not know says "unknown task id".
  The read carries the whole title (not the 80-rune cut of the list, which ends at a word boundary with "…") and the gate verdict with the PR link. On a
  phone a row opens the page as route `#task/<id>`: the system back gesture returns to the list at its scroll position;
  back from a deep link lands on the start page. On the desktop the detail is the inspector (UI-R41); it keeps its
  scroll to itself and never locks the page beside it. The page starts with the stage bar and the Now box ("Running for 38 min · run 1",
  context, tokens, last sign of life, "Waiting behind this", the actions); an open question is shown and answered there.
  The activity is the last five events, newest first, with a 24 h clock (no date today) and the relative time with the
  absolute time as tooltip; `token_usage` and `progress` collapse into one line ("12 reports, last 320 958 tokens") that
  expands; the task text is folded and in body font. Branch and PR, PR as a link, are separated; an event type is a pill
  with the detail in its own column.
- Source: the owner-approved web UI review of 2026-12-02 (U5, D7) and phone review (M6, M7, M8, M9, M16, M23, E-M2
  option b). Test: `scripts/render/taskpage.test.js`, `scripts/render/phone.test.js`, `scripts/render/confirm.test.js`,
  `internal/api/task_read_page_test.go`. Mark: CHANGES (new).

**UI-R18**
- Tablet two-column layout. Below 700 px the phone layout stays. From 700 to 1099 px `#now` and `#task/<id>` are two
  columns: Now at a fixed 360 px on the left (the stage list of UI-R41: Needs you, Running, Gate & merge, Being fixed,
  Queued with its counter, Done), the task page (UI-R10) on the right with the rest of the width (768 px:
  360 + 408; 1024 px: 360 + 664), in its own scroll under the header. Without a selected task the right column shows
  the first Needs-you item that has a task, else the one line "Nothing needs you. Pick a task on the left." Every row
  with a task, a Needs-you row included, selects it: the right column and the route `#task/<id>` change, the row is
  marked, focus moves to the task heading, and the back gesture returns to the previous selection. The tab bar keeps
  Now, Projects and Hosts with Now active; Projects fills both columns. From 1100 px the desktop pipeline shows
  (`PHONE_MAX_W` 1099, `SPLIT_MIN_W` 700 in `pipeline.js`). The render check runs at 768x1024, 820x1180 and 1024x768
  in light and dark (both columns visible, the left 360 px wide, no sideways scroll) and at 1100x800 (the pipeline).
- Source: the owner-approved phone review of 2026-12-02 (M18, E-M10 option b), revised after the UX review of
  2026-12-05 (range 700 to 1099 px and the pipeline from 1100 px, owner-approved 2026-12-05). Test:
  `scripts/render/tablet.test.js`, `scripts/render/modules.test.js`. Mark: CHANGES (new).

**UI-23**
- The hosts view (UI-R16a). One card per `snapshot.hosts` entry: the name, the load as "n of m slots" with a bar
  (`used` of `capacity`; capacity 0 reads "no slots: no project runs here" with an empty bar, `used` above `capacity`
  fills and marks it), the projects on the host and the workers grouped per project (agent, kind, the task's model and
  a link to the task route `#task/<id>`; owner sessions in their own group). An unreachable host (ST-3) keeps its load,
  shows the warning and "Last seen" ("never" without `last_seen`) while the other hosts show as usual. A reachable host
  without workers says "No workers running on this host." No hosts: the Hosts tab is hidden and the page names the cause
  and the next step ("No hosts reported. The daemon has no fleet view: add a host to the fleet config and reload it.").
  The render check shoots `hosts` at 1280, 390 and 320 px in light and dark.
- Source: the owner-approved phone review of 2026-12-02 (M2, E-M7) and the hosts mockup (`#hosts`). Test:
  `scripts/render/hosts.test.js`. Mark: CHANGES (new).

**UI-24**
- Extends UI-9. fanind wires a real fleet: `snapshot.hosts` always lists the built-in `local` host first (`local`
  true, `label` the daemon's hostname), then every `hosts.yaml` host by name (`observe` true for an observe-only one).
  Each host lists its agents from `hc ls --json` (remote hosts through `hc exec --on <host>`): a terminal with a
  status is an agent; one that is the agent of an unfinished run is a managed worker with that run's project and task,
  any other is an owner session, and `blocked` means waiting on the owner. An empty `hosts.yaml` still shows `local`
  with its running runs.
- Source: owner request 2026-12-06 (the Hosts tab was always empty). Test: `internal/fleet/fleet_test.go`,
  `cmd/fanind/fleet_test.go`. Mark: CHANGES (new).

**UI-25**
- Extends UI-24. A host that cannot be read (ssh down, hc missing, an answer that is no terminal list) shows with
  `warning` set to the error, no workers and `reachable` false; the snapshot and the scheduler are served as usual.
  Each host read is bounded by a 5 s timeout, and a host's answer, a failure too, is reused for 10 s so a snapshot
  never asks a host twice inside that time.
- Source: owner request 2026-12-06. Test: `internal/fleet/fleet_test.go`. Mark: CHANGES (new).

**UI-26**
- Extends UI-23. The hosts view shows the local host first with its hostname and a "this host" mark, and an
  observe-only host with an "observe only" mark, its owner sessions and the line "Observed only: no worker is placed
  on this host."
- Source: owner request 2026-12-06. Test: `scripts/render/hosts.test.js`. Mark: CHANGES (new).

**UI-R08**
- Event flow and snapshot cost. `GET /api/v1/events` takes `?task=<id>` (also `GET /api/v1/tasks/{id}/events`) and
  streams only that task's events; on a reconnect `Last-Event-ID` wins over `?after=`. The snapshot carries an `ETag`
  (AC-18: sequence, config generation and body hash), and answers 304 to a matching `If-None-Match`. Its runs and nudge counts are read in
  one batch each, not per task. JSON is gzipped (never the event stream), embedded static files carry an `ETag` from
  the build hash and content, and the HTTP server has an `IdleTimeout`. In the browser, `progress` and `token_usage`
  trigger no snapshot read; a 304 repaints nothing and counts as fresh data (UI-R16); the task page opens its stream
  once per task after its read, appends events and reads the task again only for a run, question or state change; a
  dropped task stream shows "reconnecting" and reopens from its cursor; one render shell keeps focus, caret and scroll
  by key across every repaint.
- Source: the owner-approved web UI review of 2026-12-02 (C2, A1, C4, C9, C8) and the phone review (M20). Test:
  `internal/api/event_flow_test.go`, `internal/store/eventflow_test.go`, `cmd/fanind/idle_test.go`,
  `scripts/render/eventflow.test.js`. Mark: CHANGES (new).

**UI-R28**
- Live refresh from the server's event list. The board stream listens only to the snapshot's `stream.refresh_types`
  and its heartbeat; app.js keeps no list of event types. A refresh type reads the snapshot (200 ms debounce); a
  heartbeat, `progress` or `token_usage` reads nothing. The task page's stream listens to every `stream.event_types`.
  Every heartbeat or refresh event re-arms a watchdog of two `heartbeat_ms`; when it runs out the header shows
  "reconnecting" and the stream is reopened (no watchdog while `heartbeat_ms` is 0).
- Source: owner's task fanin-652 (arch review E16, merged fanin-351). Test: `scripts/render/livestream.test.js`
  (`make ui-unit`), `scripts/render/eventflow.test.js`, `scripts/render/app-requests.test.js`. Mark: CHANGES (new).

**UI-R20**
- Stats is a top-level desktop nav entry: Pipeline, Decisions, Stats, Hosts (only with host data), then "Needs you".
  `#stats` is a known route (no unknown-route hint), titled "Stats · fanin". It reads `GET /api/v1/stats/view` (summary,
  health and breakdowns in one round trip, SF-44) for the range and project of the URL (`#stats?range=7d&project=q`; ranges 1h,
  12h, 24h, 2d, 7d, 30d, default 24h, an unknown one falls back); a range or project click replaces the history entry.
  Six headline cards (merged PRs, cycle time p50 with p85, first review ready, zero-touch merges, tokens per merged PR
  with the USD equivalent, slot utilisation) show value, target and status; the throughput card has the total and one
  row per project with its colour, by count, zero-merge projects last, honouring the filter; the flow card has lead
  time p50, cycle time p50 and p85 and the service level expectation. A read in flight shows skeletons with
  `aria-busy`; a range without finished work says "No finished work in this range" and offers 30 days of all
  projects; an unreadable answer shows its cause and Retry, never numbers. The phone has no Stats tab: Now has a
  "Today" section above Projects (merged today, median cycle time, tokens with USD, read with `range=today`) that fits
  one screen at 390x844 and 820x1180 and links "All stats" to `#stats`, a page with a back link to Now and no sideways
  scroll. Value, label and count text keep a contrast of 4.5 in light and dark. The render check shoots `stats` in
  light and dark.
- Source: the owner's task fanin-550 (M10, stats view part 1) and the metrics dashboard mockup. Test:
  `scripts/render/stats.test.js`, `internal/api/renderfixture/fixture_test.go` (`TestUIR20_FixtureServesStats`).
  Mark: CHANGES (new).

**UI-R21**
- Below throughput and flow, the Stats view has five cards: Utilisation (slot utilisation, by host), Quality (first
  review ready, red CI on PRs, red CI by project), Cost (tokens and tokens per merged PR with USD, tokens by model with
  USD), Autonomy (zero-touch merges, real owner questions, runs per merged PR) and Health (lag, facts version, one
  line per gap with its count or "Nothing limits these numbers", coverage below 100%). Breakdown rows sort by value.
  Every number of the twelve measures links to `#stats/<measure>?range=…&project=…`: on the desktop a drawer
  (`role="dialog"`, titled with measure and value, focus on the title) lists the tasks of `GET
  /api/v1/stats/tasks`, worst first, each linking its task page, a row without a task reading "No task", and the sum
  of tasks and samples; slot utilisation lists its hosts. Escape or Close leave it and focus returns to the opener.
  Loading sets `aria-busy`, an empty answer says "No task contributed to this number in the range", a failed read
  shows its cause and Retry. An unknown measure falls back to `#stats`. At 390x844 and 820x1180 the drill-down is a
  page with "← Stats" and no sideways scroll. Rows, title, values and gap lines keep a contrast of 4.5 in light and
  dark. The render check shoots `stats-drill` in light and dark.
- Source: the owner's task fanin-538 (M11, stats view part 2; fanin-285) and the metrics dashboard mockup. Test:
  `scripts/render/stats-drill.test.js`, `internal/api/renderfixture/fixture_test.go` (`TestUIR21_FixtureServesDrill`).
  Mark: CHANGES (new).

**UI-R23**
- The queued tasks of a lane are one card in the Queued rail of the desktop board (UI-R41): the count, the next task
  (the first of the daemon's `board.next` that is queued in the project, else the oldest queued task without a wait,
  else the oldest) as a link that selects it in the inspector, the reason line of `queuedWhy` (the labels of `whyLabel`,
  shared with the phone's fold), the backlog count, and "Open in Queue →" to the project's Queue view, which lists
  every queued task in pick order. No queued task is a card on the board and none draws an edge; the phone layout is
  unchanged. It replaces the open queue of compact rows inside the lane.
- Source: the owner's task fanin-524 (2026-12-06), replaced by the rail of task fanin-1013 (2026-12-15). Test:
  `scripts/render/pipeline.test.js` (`UI-R23 …`), `scripts/render/queue.test.js`. Mark: CHANGES (new).

**UI-R22**
- Resume, release and project pause or resume are buttons of the web UI, each one function of `actions.js`. The task page
  and the drawer show at most one primary button (resume for a failed or paused task, release for a dead wait); the
  other valid actions (cancel of any task the daemon can cancel, UI-R43; further releases) sit behind one "More actions" menu, at least 44 px
  high on touch. Resume and release carry the optional field "Reason (logged)"; an empty field sends no reason. No
  button sits on a pipeline node or a Now row. A task in a state without the action shows no button for it. A refused
  command (409) shows the API's message. Pause and resume of a project sit behind the "⋯" button at the end of the
  lane head (on the phone at the top of the project card's expanded part); the lane head stays on one line at
  1440x900, 1024x768 and 390x844.
- Source: the owner's task fanin-655 and the revisions of 2026-12-05 and 2026-12-06. Test:
  `scripts/render/owner-actions.test.js`. Mark: CHANGES (new).

**UI-R23**
- The web UI has a "New task" form (`#new`; the link "New task" in the header, behind "⋯" on the phone) that queues a task
  through `POST /api/v1/tasks` without the CLI: project (the snapshot's projects), shape (`pr` sends `task`, `analyze`,
  `plan`), the task text, priority (`normal` or `high`) and optional after-ids (a field with the snapshot's task ids as
  suggestions; Enter or a comma makes a chip). The page holds no token (UI-R06): the request carries the session cookie,
  which the queue route takes as the owner. A success shows "Task <id> queued" and opens `#task/<id>`. A refusal stays
  on the form with every input kept and shows the API's message at the field it names: an unknown project at the
  project, an `after` id that is no task at the after field, a missing text at the text; any other refusal sits at the
  submit button. Every control is at least 44 px high on the phone and nothing scrolls sideways at 390 px. The refusals of
  a request come from the live intake check before the add (UI-R60); Queue stays disabled without a project and a text.
- Source: the owner's task fanin-430 (needs the queue token tier of fanin-289). Test: `scripts/render/newtask.test.js`.
  Mark: CHANGES (new).

**UI-R24**
- Below the Stats cards, "Compare before and after a change" reads `GET /api/v1/stats/markers` and `compare` for the
  newest marker (a select picks another, a second one the window, default 7d). It shows the pills "N h before" and
  "N h after" and a Metric | Before | After | Change grid with the sample size (`n=`) on each side, the USD equivalent
  for tokens, "within noise" under 5% and "too few runs" when `too_little_data` is set, and the project mix. Without a
  marker it says so; a failed read stays inside the card and the rest of the page shows.
- Source: the metrics dashboard mockup. Test: `scripts/render/stats.test.js`. Mark: CHANGES (metrics M12).

**UI-R25**
- The web UI opens with the splash P2 "Pipeline" of [web-splash](../spec/web-splash.md): a `position: fixed` overlay
  (`#splash`, states only through `data-phase` wait, settle, handoff, fade, done) over the app, which renders below it into its final
  layout. In wait, queue rings feed workers through three slot bars to the gate and into the amber main dot, with the
  labels QUEUE, SLOTS, GATE, MAIN and the caption "Loading the snapshot…"; it loops until the snapshot. A snapshot
  within 120 ms shows no splash; later the snapshot starts the morph: the slot bars widen into the wedges, the gate
  becomes the cut-out, the workers pop into the dot, then the wordmark fades in. The end frame is the static logo, which
  then flies into the header logo (UI-R50); settle and handoff end after 1200 ms at the latest. A snapshot that hangs
  3000 ms hands over to `main[aria-busy]` with "Loading the snapshot…"; a snapshot error ends the splash at once, so the
  first-load notice shows; a click, tap or key ends it in the same tick. Under `prefers-reduced-motion` the splash is
  the static logo with the dot and the caption, no pipeline and no outro; the snapshot only cross-fades it out. The overlay uses the tokens `--bg`,
  `--muted`, `--mark` and `--brand-amber` in light and dark, makes no request of its own, breaks no content security
  policy, and shifts no layout (CLS 0 from the snapshot to done). Without `app.js` a CSS fuse hides it after 4 s. It
  exists once per page load.
- Source: owner's choice P1 of 2026-12-03, replaced by P2 "Pipeline" on 2026-12-07. Test:
  `scripts/render/splash-controller.test.js` (every transition and the frames with a manual clock, the end frame against
  the brand mark), `scripts/render/splash.test.js` (wait frame, end frame equal to the static logo in light and dark,
  phone, reduced motion, outro cap, CLS, fuse). Mark: CHANGES.

**UI-R26**
- The snapshot's tasks carry an empty `prompt`; the task page reads the text from `GET /api/v1/tasks/{id}` when it
  opens, so the polled snapshot holds no task text.
- Source: owner's task fanin-651. Test: `internal/api/snapshot_bound_test.go` (`TestUIR26SnapshotDropsPrompts`),
  `scripts/render/taskpage.test.js` (the folded task text). Mark: CHANGES (new).

**UI-27**
- Given: queued tasks wait, some as planned and some stuck (`waiting.wait_kind`, BR-9).
- Then: the queued fold line and the open queue show two counts, `n planned` and `n stuck`; the queue groups name their
  `wait_kind`, planned groups before stuck ones. The render fixture has both.
- Source: arch review E09, owner task fanin-491. Test: `scripts/render/waitclass.test.js`,
  `internal/api/renderfixture/fixture_test.go` (`TestUI27_FixtureShowsPlannedAndStuckWaits`). Mark: CHANGES (new).

**UI-28**
- Given: a phone (390 px, both themes) with the Projects card of a project open: two running tasks, one of them a fix-lane
  task, and a ci hold; badges on the Now and Decisions tabs.
- Then: the status mark of a running row keeps its 14 px size (the global `.live` header style no longer reaches it), the
  title, meta line, pill and button of a row overlap no other part of the row and stay inside it, the page has no horizontal
  overflow and the action row is as high as its button. In the tab bar every tab's icon and label share the same top and
  line whether or not it carries a badge or is active; the badge sits on the icon's corner without moving either. The
  slots label counts running fix-lane tasks apart: `1 of 1 slots · 1 fix`, never `2 of 1 slots`.
- Source: owner's task fanin-772 (phone report of 2026-12-08). Test: `scripts/render/phone-card.test.js`. Mark: CHANGES (new).

**UI-R27**
- Given: a running task past its project's budget (`project_info[].state_budgets`: `worker_max_wall` for running,
  `review_timeout` for gating and post_merge) and one within it.
- Then: the age in the task's state shows as a relative time with the absolute time in its `title`: in the sub line
  of a pipeline node after ` · `, in the detail of a Running and Being fixed row on Now, and as `In this state since`
  in the Now box of the drawer and the task page. Past the budget it reads `over 3h` in the warn colour; the node
  gets no red and no ring for it. A queued node shows no age; the task page does.
- Source: owner task fanin-536 (2026-12-05 revision). Test: `scripts/render/stateage.test.js` (1440x900 and 390x844).
  Mark: CHANGES (new).

**UI-R29**
- Given: the task page of a running task, on a 390 px phone and on a 1440 px desktop, in light and dark.
- Then: the action row has a `Live` button with a green dot; it opens the live view (docs/dev/spec/ui.md "Live view"):
  on the phone a bottom sheet at half height under the visible task header with no sideways page scroll, a handle
  that toggles it tall and a full-screen button; on the desktop a 480 px panel on the right beside the still usable
  task page. Header "Live", task id, "read-only", the connection pill, wrap, full screen and close as 44 px targets;
  run state, elapsed time, viewers and the newest note; the screen with tinted tool, diff and thinking lines, wrapped
  by default; it follows the bottom and, scrolled up, offers "Jump to latest (n new)"; the footer "Read-only ·
  nothing stored". A hidden tab pauses it (the stream closes) and a visible one resumes it; the end of the run shows
  Ended with the last screen; a full cap shows Full with "Try again", a failure Error with "Retry now"; close and
  leaving the task page end the stream.
- Source: owner's task fanin-782 (mockup variant A approved). Test: `scripts/render/live.test.js`,
  `scripts/render/livetext.test.js`. Mark: CHANGES (new).

**UI-R30**
- Given: `GET /api/v1/queue` (CH-47) with a project that has running and gating tasks, ready tasks with pick positions
  and wait reasons, tasks waiting on an `after` (one behind a task that is not listed), a paused project and an idle
  one; a 1400 px desktop and a 390 px phone.
- Then: `#queue` (docs/dev/spec/ui.md "Queue view") is a nav entry after Pipeline and a tab on the phone. Per project
  with rows: the running and gated tasks first, then the ready ones in pick order numbered `#n`, each row with id,
  title (a link to the task page), `high` and its wait's `short`; waiting tasks fold under the task they wait for
  ("n waiting behind", indented, `aria-expanded`), a group headed by a task that is not listed reads "not in the
  queue"; Open all and Fold all. Project, state and priority (only normal and high) filter the list and live in the
  URL; search over id and title opens the matching chains and dims their dependency; `/` focuses the search. The
  phone puts the filters behind a disclosure, every target is at least 44 px and nothing scrolls sideways. The
  Pipeline's open queue and the phone card's open queue link `#queue?project=<p>`; a queued task's page shows
  "pick #n". A queue that cannot be read is an error with Retry, never an empty list. Moves: UI-R31.
- Source: owner task fanin-804 (queue view 2/7, mockup v2 approved 2026-12-09). Test:
  `scripts/render/queueview.test.js`, `internal/api/renderfixture/fixture_test.go` (the fixture's queue for the
  `queue` render shot). Mark: CHANGES (new).

**UI-R31**
- Given: the UI-R30 queue with ready tasks q2 (high), q1 and q3 in a project and one ready task in another; a 1400 px
  desktop and a 390 px phone; a stub API that applies `move` and `priority` like the real one.
- Then: a row's Actions button opens one action bar (docs/dev/spec/ui.md "Row actions, details and Undo"): Top, Up,
  Down, High/Normal and "Move before…" with only the project's other ready tasks, each button naming the pick position
  it leads to (a normal task never passes the high one). A command posts a one-op queue batch
  (`/projects/{p}/queue/batch`, OA-61), the queue is read again, the row slides (FLIP; not under reduced motion), an
  inline effect line names the real new position and an Undo toast sends back the inverse batch the API answered,
  with its revision (a chain head's move carries its chain, UI-R36); when the queue changed meanwhile the Undo is refused with "Not undone: the queue changed since
  this move ..." and nothing moves. A refusal leaves the row and shows its reason. `j`/`k`, `Alt+↑/↓`, `t`, `p`, `z` and `Enter` do the same by keyboard.
  Details opens a non-modal sheet: a right panel beside the list on the desktop, in flow and at most half the
  screen on the phone. Targets are at least 44 px on the phone, the toast clears the tab bar, nothing scrolls
  sideways, axe finds nothing.
- Source: owner task fanin-807 (queue view 3/7, mockup v2 approved 2026-12-09); the batch and its Undo: fanin-805
  (queue view 4/7). Test: `scripts/render/queueactions.test.js`. Mark: CHANGES (new).

**UI-R32**
- Given: the UI-R31 queue plus a chain (w1 waits for q1); a 1400 px desktop and a 390 px phone.
- Then: outside a field and without Ctrl or Meta, `j`/`k` select the next or previous row, `Alt+↑`/`Alt+↓` move the
  selected ready row, `t` tops it, `p` toggles its priority, `z` undoes, `→` opens and `←` folds the chain of the
  selected row (on a waiting row it folds its head and selects it; no command is sent), `Enter` opens the details and
  `/` focuses the search. `?` opens and closes the shortcut help (`#qv-keys`, a disclosure under the filters listing
  every key, 44 px summary on the phone). In a field the keys type, with a modifier or on another view they do nothing.
- Source: owner task fanin-809 (queue view 7/7). Test: `scripts/render/queuekeys.test.js`. Mark: CHANGES (new).

**UI-R34**
- Given: the UI-R31 queue with a fix lane task, high and normal ready tasks; a 1400 px desktop and a 390 px phone; a stub
  API that applies `expedite` like the real one.
- Then: a ready task outside the fix lane has Fix lane… in its action bar (a fix lane task that waits has Start now…). It
  opens an inline confirm under the bar that says it cannot be undone and keeps the go button disabled until a non-blank
  reason is typed; Cancel sends nothing. Confirming (or Enter) posts `/tasks/{id}/expedite` with the reason and
  `now: true` (Start now is checked by default), the queue is read again, the
  row gets the fix lane mark and slides to its place behind the lane's tasks (not under reduced motion), the effect line
  names the new pick and says it cannot be undone, and no Undo toast is shown. A refusal stays in the confirm with its
  cause; a duplicate answer leaves the row, names the open fix task and offers Fix lane anyway, which resends with
  `force`. On the phone the confirm fits the screen with targets of at least 44 px; axe finds nothing.
- Source: owner task fanin-808 (queue view 5/7, mockup v2 approved 2026-12-09). Test: `scripts/render/queueexpedite.test.js`. Mark: CHANGES (new).

**UI-R35**
- Given: a project with a running task, a fix lane task, two high and several normal ready tasks, a chain of three
  waiting tasks (one behind another) and a second project; a 1400 px desktop (also 400 px high) and a 390 px touch
  phone; a stub API that applies queue batches like the real one.
- Then: (docs/dev/spec/ui.md "Drag and drop") a ready row outside the fix lane and a waiting row have a grip; a running
  and a fix lane row have none. A real mouse drag lifts the row: a ghost follows the pointer with the pill
  "#6 → #2 · normal → high · passes 4", the rows open a gap where it would land, their `#n` update live, the lanes show
  and the target lane is tinted; the drop sends one queue batch (priority and place), the effect line and Undo follow.
  A drop at the old place sends nothing. Over another project or a running row the ghost turns red with the reason;
  dropped there it slides back (none under reduced motion) and the row says "<id> stays where it was: <reason>."; a
  waiting row moves inside its chain only and never before what it waits for. Near the bottom edge the page scrolls;
  Escape cancels. Under reduced motion the rows jump and the ghost does not slide back. On the phone a CDP touch drag
  from the grip moves the task, a swipe on the rest of the row scrolls the page, grips are 44 px and nothing scrolls
  sideways; axe finds nothing.
- Source: owner task fanin-806 (queue view 6/7, mockup v2 approved 2026-12-09). Test: `scripts/render/queuedrag.test.js`,
  `scripts/render/queueplan.test.js`. Mark: CHANGES (new).

**UI-R36**
- Given: the UI-R35 queue, whose task c1 has a chain of five waiting tasks.
- Then: (docs/dev/spec/ui.md "Chains travel along") "Chains travel along" is on by default: Down on a chain head sends
  its op and one `after` op per chained task in one batch, the effect line adds "with its 3 chained tasks" and Undo
  puts all of them back; off, the task moves alone. A move of 6 or more tasks (drag or `t`) shows an inline confirm on
  the row ("Move c1 and the 5 tasks chained to it (6 in all) to pick #4?") and sends nothing until "Move 6 tasks";
  Cancel sends nothing. A drop above the fix lane opens the expedite confirm on the row. On the phone the confirm and
  the toggle are 44 px targets inside the screen; axe finds nothing.
- Source: owner task fanin-806 (queue view 6/7). Test: `scripts/render/queuedrag.test.js`,
  `scripts/render/queueplan.test.js`, `scripts/render/queueactions.test.js`, `scripts/render/queuekeys.test.js`. Mark:
  CHANGES (new).

**UI-29**
- Given: a project whose forge (`forges.yaml`, kind `github` or `gitea`, `url` for Gitea) has a base URL, and a task
  with a branch, a PR and gate verdicts naming a head commit.
- Then: `GET /api/v1/tasks/{id}` carries `forge_links` (the URL prefixes for `pr`, `commit`, `branch`, `run`; GitHub
  `pull/`, `tree/`, Gitea `pulls/`, `src/branch/`) and `known_shas` (the heads of the task's verdicts). The task page
  links the branch, the PR and `head <short sha>` in the header, the branch in the runs, and in every event detail a
  SHA that is a short or full form of a `known_shas` entry and the task's own `PR #n`, each in a new tab with its text
  kept. A hex-like word that is no SHA of the task is left alone. A project without a forge URL, or without a repo,
  has no `forge_links` and the page shows plain text.
- Source: owner task fanin-780. Test: `internal/forge/links_test.go`, `internal/api/forge_links_test.go`,
  `cmd/fanind/forgelinks_test.go`, `scripts/render/forgelinks.test.js`, `scripts/render/taskpage.test.js`. Mark: CHANGES (new).

**UI-30**
- Given: tasks with and without a PR on a project whose forge has a base URL, one of them queued, running and in a
  decision; a fix task fanind created for a red base branch whose head headline ends in `(#41)`.
- Then: the snapshot and the task read carry `pr_url` of every task with a PR. The web UI shows `#<n>` linked to it (new
  tab) beside the task id on the pipeline node, the queue row, the phone row, the decision item and the task page head,
  which adds the PR state (open, merged, closed) and the short head; a task without a PR shows none. On a phone (390 px)
  and a desktop (1280 px) the chip stays inside its row, on one line, overlapping neither pill nor title. The fix task
  records a `fix_origin` event (`head`, `pr`) and its task read shows `fixes red main after #41` with the PR linked; a head
  without a PR number records the commit only.
- Source: owner task fanin-784. Test: `scripts/render/pr-chip.test.js`, `internal/api/forge_links_test.go`,
  `internal/sched/ci_hold_digest_test.go`, `internal/forge/github/branch_test.go`. Mark: CHANGES (new).

**UI-31**
- Given: a gating task whose stored gate verdict names head A (ready or red), and a `gate_started` event after it that names head B.
- Then: the snapshot shows no `gate_verdict`, no attention (no "ready for your go", no red-gate kind) and no board "ready" entry of head A for the task, and `fanin why` says the gate runs on the new head B and that the verdict of head A is old. A `gate_started` on the verdict's own head, or one that names no head, or no `gate_started` at all, changes nothing. A verdict whose head is empty counts as not current once a gate start is known (fail closed: it never shows "ready for go"). The next verdict of head B shows again.
- Source: owner task fanin-990 (gate visibility series). Test: `internal/api/gate_head_test.go`. Mark: CHANGES (new).

**UI-R37**
- Given: the `render` CI job and the pinned Playwright image named in `scripts/ci-ui.sh`.
- Then: `scripts/ci-ui.sh image` prints the reference (the cache key); `scripts/ci-ui.sh load <tarball>` runs `docker load`
  when the Actions cache restored the tarball, and otherwise (or when the restored tarball lacks the pinned image) pulls once and `docker save`s it for the cache. The image,
  the tests and the timeouts are unchanged; a registry stall no longer reddens `render` once main has saved the cache.
- Source: owner task fanin-986. Test: `scripts/test-checks.sh`. Mark: CHANGES (new).

**UI-R38**
- Given: the generated render fixture (`renderfixture.Generate`, seed `GeneratedSeed`): 400 tasks across 6 projects,
  every task state, chains and running tasks with their runs; `scripts/ci-ui.sh` serves it on `127.0.0.1:7423`.
- Then: the same seed gives the same fixture byte for byte and it loads like a fixture file. `pipeline-hundreds` (1440)
  and `pipeline-phone-hundreds` (390) render it with no page error, no failed request and no sideways scroll; the desktop
  draws a lane head per project with open work.
- Source: owner task fanin-511 (arch review E33). Test: `internal/api/renderfixture/generate_test.go`,
  `scripts/render/viewports.test.js`, `scripts/render/shoot.js` (run by `make ci-ui`). Mark: CHANGES (new).

**UI-R39**
- Given: the desktop pipeline showing many tasks, and a refresh whose snapshot changes one task.
- Then: the board rows are keyed by task id (`keyed.js`): only that task's node is replaced; every other node, the
  queue block and the canvas keep their DOM identity (no full rebuild); an equal snapshot replaces nothing.
- Source: owner task fanin-511 (arch review E33). Test: `scripts/render/keyed.test.js`, `scripts/render/boardkeys.test.js`.
  Mark: CHANGES (new).

**UI-R41**
- Given: the desktop pipeline from 1100 px on an iPad in landscape (1194x834, 1180x820) and at 1440x900, two projects with
  about 130 queued, 3 running and 127 done tasks and one long title.
- Then: the board is a flow board of four columns, Queued rail (184 px), Running and Gate & merge (one fraction each of
  the rest) and Done rail (152 px), with no stub column; a centre column without a task says so in one line ("Nothing
  running.", "Nothing at the gate."); the owner tasks of a lane are a Needs-you band above its columns; Queued and Done
  are counter cards with the next or newest task and a drill-down (Queue view, Stats merged). The inspector is a
  permanent column of the page grid beside the board (360 px, 400 px from 1200 px), empty with Needs you, Moving now and
  Merged today, or showing the selected task; selecting swaps its content only, so the column widths are the same with
  the inspector empty and with a task selected, and with Gate & merge empty and filled. The page scrolls, the column
  head sticks under the header, nothing scrolls sideways (`scrollWidth` equals `clientWidth`) at those widths, at
  834x1194 and at 390x844. Card titles wrap to three lines (rail cards four) and no title is cut. At 1194x834 the three
  running cards are on the first screen, no card lies below the board, and the board keeps at least half of the
  viewport with the inspector showing a task. On a touch screen every link and button of the board and the inspector is
  at least 44x44 px. Measured in WebKit with a touch screen, light and dark.
- Source: owner task fanin-1013 (mockup variant B, permanent inspector, approved 2026-12-15). Test:
  `scripts/render/ipadboard.test.js`, `scripts/render/pipeline.test.js`. Mark: CHANGES (new).

**UI-R42**
- Given: a fixture with one pending cancel confirmation of a task four open tasks wait on, at 1440x900 and 390x844.
- Then: the confirmation counts in the header "Needs you" number and the phone "Needs you" tile; it is an item of the
  Needs you review after questions and go PRs and before holds, with the kind label "Confirm", the sentence of what
  will happen ("Cancel task <id>: 4 open tasks wait on it") and the buttons Approve and Deny (keys 1 and 2; 52 px high
  on touch); its task shows the pill "asks you" in the Needs you column; the task page and the drawer show the same
  card at the top. Approve posts `/api/v1/confirmations/{id}/approve` with no Authorization header; a 401 opens the
  "Unlock approvals" dialog, whose token goes once to `/api/v1/confirmations/session` and is then retried; a 409 shows
  the API's message in the notice. There is no separate list, view or nav entry for confirmations.
- Source: owner task fanin-656 (UX review 2026-12-05). Test: `scripts/render/confirmflow.test.js`. Mark: CHANGES (new).

**UI-R43**
- Given: a gating task ready for go and a running task, on the task page and in the pipeline drawer.
- Then: Go and Cancel task request the action (`POST /api/v1/tasks/{id}/go`, `/cancel`, answered 202) and the next
  snapshot shows the pending confirmation as the card with Approve and Deny at the top.
- Source: owner task fanin-656 (moved from fanin-540). Test: `scripts/render/confirmflow.test.js`. Mark: CHANGES (new).

**UI-R44**
- Given: a stub daemon with a queued, a paused, a blocked (`after` a running task), a parked (waiting on the PR limit),
  a running, a gating task, a fix-lane task that waits and one with `start_now`; the task page and the pipeline
  inspector at 1440x900 and 1194x834, the phone task page at 390x844, dark and light.
- Then: the Now box shows Fix lane… for the queued, paused, blocked and parked task, only Start now… for the waiting lane
  task, and nothing for the running, gating and start-now task, with the accessible names "Take <id> into the fix
  lane…" and "Start <id> now…". Its inline confirm needs a non-blank reason (blanks or Enter send nothing, Cancel sends
  nothing), has Start now checked by default and sends `{reason, now: true}`; unchecked it sends `{reason}`. A 409, an
  unreachable daemon and a duplicate answer show in the bar (an alert with the cause; the duplicate with Fix lane anyway,
  which resends with `force`). After an accepted send the bar says the task starts at the next pass and the action goes
  or turns into Start now…. A phone pipeline row opens the task page with the same action. The action and the bar's
  controls are at least 44 px, nothing scrolls sideways, axe finds nothing.
- Source: owner request 2026-12-17 (fanin-1056). Test: `scripts/render/fixlane.test.js`,
  `scripts/render/queueexpedite.test.js`. Mark: CHANGES (new).

**UI-R45**
- Given: every route of the web UI (`#now`, `#projects`, `#pipeline`, `#queue`, `#decisions`, `#stats`, `#stats/<measure>`, `#hosts`, `#needs`, `#new`, a task page, `#verify/<p>`, `#formal/<p>`) at 360x800, 390x844 and 1194x834, with eight projects and long names.
- Then: `document.scrollingElement.scrollWidth <= clientWidth` and no element reaches past the viewport or scrolls sideways inside itself, except an element with `data-hscroll="<reason>"` (or an allowlist entry with a reason; an empty reason fails). The failure names the element and its width. No element is allowlisted (the Statistics project row was, until the Projects multiselect of UI-R47 replaced it). A UI project's PR without this check at the phone viewport is flagged by the review (`.claude/skills/pr-review/SKILL.md` 3a) and the worker prompt requires it.
- Source: owner rule 2026-12-16, task fanin-1047. Test: `scripts/render/overflow.test.js`, `scripts/render/overflow.lib.test.js`. Mark: CHANGES (new).

**UI-R40**
- Given: the keyed pipeline and a refresh in which a task is gone, or a task moved to another project or queue group.
- Then: the removed task's row disappears with no stale copy; the moved task is drawn once, in its new lane or group, at
  its new place in the order; the rows around it keep their identity.
- Source: owner task fanin-511 (arch review E33). Test: `scripts/render/keyed.test.js`, `scripts/render/boardkeys.test.js`.
  Mark: CHANGES (new).

**UI-32**
- Given: gating tasks whose `gate` has each phase (CI runs, review runs, catching up, being fixed, held, gate unreadable, waits for merge turn, merging) and an undriven task and a task waiting for the go.
- Then: the pipeline node pill is the daemon's `gate.word`; the sub line comes from `gate` (counts and eta while CI, review or the turn is waited on, else the sentence, and the sentence for an unreadable gate); the warn border sits on being fixed, held and unreadable only; the amber ring only on the undriven task (and the owner's go), never on another gate phase. A real browser at desktop width checks it.
- Source: owner task fanin-996 (gate visibility series, mockup approved 2026-12-14). Test: `scripts/render/gatephase.test.js`. Mark: CHANGES (new).

**UI-33**
- Given: a gating task whose snapshot task has no `gate`.
- Then: its node pill and sub line say "gate state unknown" in the gating colour with the warn border, its Now box says "Gate state unknown", and the page never says "waiting for the gate" nor shows a ready or done colour for it.
- Source: owner task fanin-996. Test: `scripts/render/gatephase.test.js`. Mark: CHANGES (new).

**UI-34**
- Given: a gating task with a gate object and `gate_phase` events.
- Then: the task page shows the sentence, the four-step condition bar and the condition rows (green count, open check names, usual minutes), "Where the time went" summed from the phase events, and the activity list shows each `gate_phase` event with its phase word as the pill.
- Source: owner task fanin-996. Test: `scripts/render/gatephase.test.js`. Mark: CHANGES (new).

**UI-35**
- Given: a check list of 30 long names at a 700 px window, and the phone width.
- Then: the task page has no sideways scroll and the condition rows stay inside their box; the phone Now list shows the phase word of the gating task and lists the undriven task under Needs you.
- Source: owner task fanin-996. Test: `scripts/render/gatephase.test.js`. Mark: CHANGES (new).

**UI-36**
- Given: an open task with `attention.kind` `undriven` and its repair.
- Then: its task page says nothing drives it, how long it was quiet and what was seen last, and offers one confirm button for the named repair that posts `/api/v1/tasks/{id}/repair` once; a refused repair (409) shows the daemon's message and keeps the box.
- Source: owner task fanin-996. Test: `scripts/render/gatephase.test.js`. Mark: CHANGES (new).

**UI-37**
- Given: a snapshot with a pending go or cancel confirmation of a task.
- Then: the snapshot lists it in `confirmations` (with a cancel's reason, replacement and cascade) and the task's
  attention is `confirm` with `owner` set ("<action> waits for your confirmation <id>"), before a question or a ready
  go, and its stage is `owner`; an answered or expired confirmation is gone from the next snapshot.
- Source: owner task fanin-656. Test: `internal/api/attention_test.go`, `internal/api/confirm_session_test.go`. Mark: CHANGES (new).

**UI-R46**
- Given: the Stats view at 1440, 1194, 390 and 360 px, browser zone Europe/Zurich, the ledger starting on 10 Nov.
- Then: the range chips are Today, 24h, 7d, 30d, This month, Last month, 90d, All and Custom; below 700 px one row of
  24h, 7d, 30d and More, which names the chosen preset and opens a sheet. A rolling chip reads `range`; This month,
  Last month, All and Custom read `from` and `to` as local midnights with the offset (to left out when it is in the
  future), `tz` unless UTC, so Last month in December reads `2026-11-01T00:00:00+01:00` to `2026-12-01T00:00:00+01:00`.
  Custom picks two days in a two-month calendar or the typed fields (days before `data_from` and after today
  disabled), Show applies `#stats?from=…&to=…` (inclusive), Escape closes without a change and focus returns to the
  opener. A range that starts before `data_from` shows "No tokens were recorded before <day>"; All starts there and
  shows none. Old ranges (1h, 12h, 2d) stay valid in the URL; anything unknown is 24h.
- Source: owner task fanin-1052 (Variant A, 2026-12-17). Test: `scripts/render/stats-range.test.js`, `scripts/render/statsrange.test.js`, `scripts/render/stats.test.js`. Mark: CHANGES (new).

**UI-R47**
- Given: the Stats view with projects p, q, z and idle.
- Then: one Projects button names the set ("All projects", the name, "2 projects" with a count badge) and opens a
  checklist (popover from 700 px, sheet below) of 44 px rows: All projects, then each project with its tokens in the
  range. A tick applies at once (`#stats?…&project=q&project=z`, the read repeats `project`) and keeps the focus; Space
  ticks; the last ticked project cannot be cleared; All resets; Escape and Done close it and focus returns to the
  button. An unknown project in the URL is dropped.
- Source: owner task fanin-1052. Test: `scripts/render/stats-range.test.js`, `scripts/render/statsrange.test.js`, `scripts/render/stats.test.js`. Mark: CHANGES (new).

**UI-R48**
- Given: a cost answer with a fee, prices, two projects, two models, top tasks, a series and two usage readings (one
  unknown); and one without a subscription.
- Then: the Cost section shows Paid (real spend, solid), API equivalent (hypothetical, dashed and hatched) and Value
  (×factor, "$450 not paid") never summed; per merged PR; the trend with bars as buttons whose readout names the API
  by model and the paid fee; by project and model with paid split and per PR; tokens by kind; the top tasks with "not
  finished" for an open one; limits as meters and "unknown; no meter" for an unknown reading; the prices with the
  checked day and the subscription line; the footnote with the unpriced rows. Without a subscription Paid and Value
  are "–" with the reason, never $0.
- Source: owner task fanin-1052. Test: `scripts/render/stats-range.test.js`. Mark: CHANGES (new).

**UI-R49**
- Given: the Stats view with a project set and the cost answer at 1440x900, 1194x834, 390x844 and 360x780, dark and
  light.
- Then: nothing scrolls sideways (the UI-R45 check), closed, with the range panel open and with the projects panel
  open; below 700 px the tables are lists (no header, each cell labelled); on touch every toolbar target is at least
  44 px; the cost values, labels and the projects label reach 4.5:1.
- Source: owner task fanin-1052, owner rule 2026-12-16. Test: `scripts/render/stats-range.test.js`. Mark: CHANGES (new).

**UI-R50**
- Given: the web UI at 1440x900, 1194x834, 700, 699, 390x844 and 320 px, light and dark; the first-load splash with the
  snapshot held for 119, 121, 250, 399, 401 and 500 ms; a dropped event stream; with and without reduced motion.
- Then: the header h1 is the brand logo (28 px mark with three masked wedges, the cut-out and the amber dot; the
  wordmark from 700 px at the lockup spacing; named "fanin"; no link; a unique mask id) and the header keeps the
  height it had with the text "fanin" (at 320 px it is never taller); nothing scrolls sideways. A snapshot under 120 ms
  shows no splash; 120 to 400 ms only cross-fades the overlay in 200 ms over the header logo (no morph, no flight);
  from 400 ms the 500 ms settle ends on the static logo, which stands one frame and then flies part by part into the
  header logo in 600 ms (wedges 0/40/80 ms, wordmark 60 ms, dot 120 ms and last, pop 1.3 over the last 100 ms, the
  ground faded in 280 ms), starting exactly on the end frame boxes and landing exactly on the header boxes; the landed
  frame equals the static header logo pixel for pixel; CLS is 0 from load to done; the header does not move; settle
  and handoff end within 1200 ms; a key or click during the handoff ends it in the same tick with the header logo
  shown; reduced motion only cross-fades. While the header word is not "live" the wedges pulse in turn (1.2 s, 150 ms
  apart), the dot still; under reduced motion no loop, the wedges at 0.45; on "live" the pulse stops.
- Source: owner request 2026-12-16 (fanin-1055), mockup "fanin logo in the header" variant C. Test:
  `scripts/render/splash-controller.test.js`, `scripts/render/splash.test.js`, `scripts/render/brand.test.js`. Mark:
  CHANGES (new).

**UI-R51**
- Given: the Projects view at 390x844 (stub daemon, twelve projects with running, gating, queued and done tasks).
- Then: every card starts closed and shows its summary line; one card is open at a time and opens on its first list
  with entries (Running, In gate, Waiting); one list is open per card. Opening a head outside the top 40 % of the view
  scrolls it under the sticky context bar (back, name, "<project> · <list>" as a polite live region, four list chips
  with `aria-current`) and keeps focus on it; Back, Collapse and Esc (the list first, then the card) give back the
  scroll saved at open and focus the head with the "you were here" ring until the next tap; a second tap closes in
  place. Browser back closes the open card and a second back leaves the view. A live snapshot keeps the open card,
  list, scroll and focus; a closed card whose counts changed shows the accent dot (`aria-hidden`) and "Changed: …",
  cleared on open. Failure paths: an unreadable snapshot keeps the open card and turns its actions off (P6); an open
  card gone from the snapshot closes and focus goes to `main`; an empty list says so in one line; a deep link to an
  unknown list opens nothing and shows no error.
- Source: owner task fanin-1057, canvas "Mobile panels that keep orientation" variant D (owner 2026-12-17). Test:
  `scripts/render/disclosure.test.js`. Mark: CHANGES (new).

**UI-R52**
- Given: the task page of a running task at 390x844 and at 1280x800.
- Then: the Now box is never folded; Activity, Checks and evidence, Task text and Details are `h3` heads, closed at
  first, one open at a time; Esc closes the open one and focuses its head; browser back closes it and stays on the
  task. From 1100 px the one-open rule holds without a context bar.
- Source: owner task fanin-1057. Test: `scripts/render/disclosure.test.js`. Mark: CHANGES (new).

**UI-R53**
- Given: the anchored accordion on Projects and the task page at 320, 360, 390x844 and 1194x834 px, light and dark,
  with and without reduced motion; the render fixture and the large fixture.
- Then: card heads are at least 64 px, section heads 48 px, rows 58 px, chips and the back button 44 px and 8 px
  apart; nothing scrolls sideways closed or open; under reduced motion the scroll is not smooth and the chevron has no
  transition (smooth without it); axe-core finds no violation with a card or a section open, every head has
  `aria-expanded` and `aria-controls` inside an `h2` (card) or `h3` (section), and the bar is a `nav` labelled "Where
  you are" with a polite live region; the render shots show each view closed, open and after close, and the large
  fixture's harbor card with Waiting open stays within the 2400 px phone budget.
- Source: owner task fanin-1057. Test: `scripts/render/disclosure.test.js`, `scripts/render/a11y.test.js`,
  `scripts/render/viewports.test.js`, `scripts/render/shoot.js`. Mark: CHANGES (new).

**UI-R54**
- Given: tasks with confirmed, pending, void, overturned and no decisions, and one pending decision the review holds as
  not in the spec.
- Then: the task page has the level-1 section "Decisions (n)" first after the Now box, closed at first, its summary line
  the API's `decisions_summary`; `?section=decisions` opens it; absent without decisions (Details says "Decisions:
  none"); each decision shows the question, "Decided: <choice>", "Why: <why>" and a meta line with the state mark
  (confirmed on merge `--s-done`; goes in with PR #n, void and queued `--s-queued`; overturned `--s-paused`; not in the
  spec yet `--warn`, never amber), "In spec: <path> · <section>" or "In spec · PR #n" and the time. The section ends with
  "All decisions in <project> →". A gating task the review holds for a decision missing from the spec shows the
  daemon's attention and reason in the Now box and never in Needs you.
- Source: owner task fanin-1064. Test: `scripts/render/decisions.test.js`, `scripts/render/shoot.js`. Mark: CHANGES (new).

**UI-R55**
- Given: a confirmed and a pending decision on a task page.
- Then: "Overturn…" under each (none on void and overturned); step 1 "What should it be instead?" with the effect as a
  hint, Cancel, and "Next: check the effect" disabled while empty with "Write the correction first."; step 2 the confirm
  card with the effect as a question, a preview, Back and "Overturn and queue task" or "Overturn and tell the worker"
  (52 px), which sends `POST /api/v1/decisions/{id}/overturn {text}`. A 401 opens the Unlock dialog and sends again; a
  409 shows "Not done: <message>" and keeps the text; a network error keeps the draft; the draft survives a live update.
  Success shows "Overturned: follow-up <id> queued in <project>." or "Overturned: the correction went to the worker on PR
  #n.", then the decision shows "Your correction: …" and the follow-up link.
- Source: owner task fanin-1064. Test: `scripts/render/decisions.test.js`, `scripts/render/drafts.test.js`. Mark: CHANGES (new).

**UI-R56**
- Given: `#decisions` and a task page with the Decisions section open, the overturn form and the confirm card, at 390x844 and
  1440x900.
- Then: axe-core finds no violation.
- Source: owner task fanin-1064. Test: `scripts/render/a11y.test.js`. Mark: CHANGES (new).

**UI-R57**
- Given: the real render fixture with decisions in every state.
- Then: `#decisions` and `#task/<id>` (merged, PR blocked, void, overturned, none) render in the light and the dark scheme
  at 390x844, 1194x834 and 1440x900 without sideways scroll, and the phone tab bar has four tabs.
- Source: owner task fanin-1064. Test: `scripts/render/shoot.js`, `scripts/render/decisions.test.js`. Mark: CHANGES (new).

**UI-R58**
- Given: a queued task of a project with lanes, on the task page and in the Queue view, at 1400x900, 1194x834 and 390x844.
- When: the owner opens **Queue…**, picks Priority (high, normal, low), Move (top, bottom, before, after) or Lane and applies it.
- Then: the bar names what changes and sends nothing until **Apply**; each command posts `/tasks/{id}/priority|move|lane`
  with its body; the Queue view reads the queue again and shows the effect line; a refusal (owner only, invalid lane, not
  queued) stays in the bar with the API's message and the order is kept; a running task has no button; targets are 44 px
  and nothing scrolls sideways.
- Source: owner task fanin-1138. Test: `scripts/render/queuecmd.test.js`. Mark: CHANGES (new).

**UI-R59**
- Given: a snapshot with a deploy record (deployed equal to main, or behind it with merged-not-deployed tasks), a drain, and
  `GET /api/v1/deploy/main` green, red or failing.
- Then: `#deploy` shows the running and deployed commit, the main head with *up to date* or *n merges behind*, the CI chip
  (red names the failing checks, a forge error shows `unknown` with its message), the last deploy time, the drain state
  (not draining, draining with n in flight, ready) and the merged-not-deployed list with task links; it has no button;
  without self-deploy it says so; nothing scrolls sideways at 360x800, 390x844 and 1194x834.
- Source: owner task fanin-1140. Test: `scripts/render/deploy.test.js`, `scripts/render/overflow.test.js`. Mark: CHANGES (new).

**UI-R60**
- Given: `#new` with projects of which one has models and lanes and one runs on another host, at 1280x800, 390x844,
  360x800 and 1194x834.
- When: the owner picks a project, model, priority, shape, types the text, picks allowed paths from the repo tree, a
  lane and waits.
- Then: about 400 ms after each change the form sends its body to `POST /api/v1/tasks/check` and the "Intake check"
  panel shows `ok` ("Intake accepts this task."), each finding (`warn`), the findings as refusals under
  `intake.strict` (`strict`), a refused field such as a `..` path at its field (`refused`), or a failed check
  (`failed`); Queue is enabled only on `ok`, or on `warn` once "Queue it with these N warnings" is ticked; a changed
  list of findings clears the tick; `POST /api/v1/tasks` carries the checked body (`model`, `allowed_paths`, `lane`,
  `after` only when set) and nothing is queued while refused, strict or failed. The paths field reads
  `GET /api/v1/projects/{p}/paths?prefix=`, lists folders first, ↑↓ and Enter open a folder or chip a file, Add chips
  typed globs, Esc closes; a remote project shows the API's note and takes typed paths. Lane shows only for a lanes
  project, with the derived lane in "From the paths (…)"; model lists `project_info.models`. Targets are 44 px and the
  filled form with long chips, warnings and the open picker does not scroll sideways; the real render shoots `#new` at
  390x844, 360x780 and 1194x834 in both schemes; a change paints `data-pending` and a disabled Queue at
  once while focus and caret stay in the text; a shape radio keeps keyboard focus through a change and a settled
  check; Queue chips a typed, not added path and checks again before it sends; axe finds no violation on `#new` with
  findings and the open picker at the desktop and the phone, and the settled check is announced in `#nt-live`;
  typing and a settled check keep the same task textarea node with its scroll and a hand-resized height.
- Source: owner task fanin-1139. Test: `scripts/render/newtask.test.js`, `scripts/render/a11y.test.js`,
  `scripts/render/shoot.js`, `cmd/fanind/projectinfo_test.go`. Mark: CHANGES (new).

**UI-R61**
- Given: an open page, with a dialog holding a half-written answer or not, at 1280x800, 360x800, 390x844 and 1194x834.
- When: the build read (UI-R64) reports another build than at load.
- Then: the banner "A new version is available" (lead word "Update") shows with **Reload**, which loads the page again; the page never
  reloads by itself, the dialog stays open with its text and caret, the footer keeps the page's build, and nothing
  scrolls sideways; the same build shows no banner.
- Source: owner task fanin-1087. Test: `scripts/render/update.test.js`. Mark: CHANGES (new).

**UI-R62**
- Given: the update banner.
- When: the owner presses **Dismiss**.
- Then: it stays hidden for that build and shows again for a third one; a rollback to the page's build shows none. Focus on a button of a
  banner that hides moves to `main`.
- Source: owner task fanin-1087. Test: `scripts/render/update.test.js`. Mark: CHANGES (new).

**UI-R63**
- Given: a build read that fails (HTTP error, dropped connection) or names no commit or `unknown`; reconnects in a
  row; a hidden tab.
- Then: no banner and no error, and a later readable build still counts; the build is read at most once a minute, a
  reconnect after it reads again, and a hidden tab reads nothing.
- Source: owner task fanin-1087. Test: `scripts/render/update.test.js`. Mark: CHANGES (new).

**UI-R64**
- Given: an open page; a fanind whose public `GET /api/v1/health` names the commit, or one whose public answer is
  trimmed and whose owner route `GET /api/v1/health/detail` names it.
- When: the page reads the build.
- Then: the footer shows the version and commit; a public answer with a commit causes no owner read; without a commit
  anywhere the footer shows the version alone; a failed read keeps the footer's text and shows no error.
- Source: owner task fanin-1153. Test: `scripts/render/update.test.js`. Mark: CHANGES (new).

**UI-N1**
- Given: `#new` opens.
- Then: the title is "Add a task"; Project, "What you want back" (A change, An analysis, A plan) and Task come
  first; "Files it may change", "Waits for", Model, Priority and "Work area" are inside the closed fold "More
  settings", whose head names the current values; the request body is the one of UI-R60.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 05 of the build order adds it (`scripts/render/`: newtask.test.js). Mark: CHANGES (new).

**UI-N2**
- Given: a field of the form whose hint changes or which the daemon refuses.
- Then: the field is label row, control and one message slot of fixed height that always holds text; the refusal
  replaces the hint in the slot, sets `aria-invalid` and is tied by `aria-describedby`; the slot keeps its height.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 05 of the build order adds it (`scripts/render/`: newtask.test.js). Mark: CHANGES (new).

**UI-N3**
- Given: a "?" button of a label, by tap, click, Enter or Space.
- Then: one bubble opens over the page above its field (below it when it would reach under the header), is
  `role="status"`, covers neither its field nor moves or scrolls the page; Esc (focus back), a tap outside, its
  button or another bubble close it; nothing opens on hover and the bubble holds nothing needed to act.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 04 of the build order adds it (`scripts/render/`: help.test.js). Mark: CHANGES (new).

**UI-N4**
- Given: the live check in any state (idle, pending, accepted, findings, refused, failed).
- Then: "Can a worker finish it?" always shows five rows in a fixed order with a mark, a name, one line and a repair
  button that keeps its space while hidden; the rows follow the daemon's finding codes, the count slot reads
  "Checking…", "3 of 5" or "not checked", and a settled check is spoken once.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 06 of the build order adds it (`scripts/render/`: newtask.test.js). Mark: CHANGES (new).

**UI-N5**
- Given: a refusal or a finding that belongs to a field (`after_done`, `path_missing`, a refused path or wait).
- Then: it sits in the slot of that field, the chip it names turns red and "Remove" removes it and checks again; the
  head of the closed fold says "1 to fix".
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 06 of the build order adds it (`scripts/render/`: newtask.test.js). Mark: CHANGES (new).

**UI-N6**
- Given: a label, hint, refusal, count or check changes, or a help bubble or a picker list opens, at 360x800,
  412x915, 744x1133, 1133x744 and 1280x800.
- Then: no other element changes its position or size; the same check fails on a copy without the reserved heights.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 06 of the build order adds it (`scripts/render/`: newtask.test.js, help.test.js). Mark: CHANGES (new).

**UI-N7**
- Given: the form in each state (no project, no text, accepted, open points, complete tasks only, refused, check
  failed, add refused).
- Then: "What happens" shows the one sentence of the spec for that state in a box of fixed minimum height, and the
  send button is described by it.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 07 of the build order adds it (`scripts/render/`: newtask-status.test.js). Mark: CHANGES (new).

**UI-N8**
- Given: the owner presses "Add to the queue" (or Ctrl+Enter in the text).
- Then: the label never changes; the button is off, with the reason in "What happens", while the check runs, when a
  field is refused, and in a project that takes only complete tasks with an open point; with open points elsewhere
  one sheet lists them ("Keep editing" first, "Add as it is"), and only then the request carries `accept_warnings`.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 07 of the build order adds it (`scripts/render/`: newtask.test.js). Mark: CHANGES (new).

**UI-N9**
- Given: "Insert template" or "Show example".
- Then: the template of the project guidelines fills an empty text, or the labelled lines a text lacks are appended;
  the example of the chosen kind is shown in a sheet and can be taken over; both can be undone from the notice.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 08 of the build order adds it (`scripts/render/`: newtask-template.test.js, newtask.test.js). Mark: CHANGES
  (new).

**UI-N10**
- Given: a reload with a typed draft; "Discard".
- Then: every field of the draft is back from the device and one check runs; a successful add removes the draft;
  "Discard" empties the form and offers Undo.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 08, 09 of the build order adds it (`scripts/render/`: newtask.test.js). Mark: CHANGES (new).

**UI-N11**
- Given: a task was added.
- Then: the page stays on `#new` and shows "Added", the task number and title, "What happens next" in three lines
  (now, then, you), "Open the task", "See the queue" and "Add another task"; focus is on the heading.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 09 of the build order adds it (`scripts/render/`: newtask.test.js). Mark: CHANGES (new).

**UI-N12**
- Given: focus or typing in "Files it may change" or "Waits for".
- Then: a list lies over the page (arrow keys, Enter, Esc, tap); "Waits for" lists the open tasks of the chosen
  project with number, title and state and filters by both; a typed value becomes a chip.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 10 of the build order adds it (`scripts/render/`: newtask.test.js). Mark: CHANGES (new).

**UI-N13**
- Given: `#new` with no project configured; `#new?project=<name>`; one project; a project used last on this device.
- Then: without a project one card says "No project is set up yet" with "Open System" and "See what is moving" and
  no form; else the project of the link, the only project or the last used one is chosen, and with several and no
  memory the page asks.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 11 of the build order adds it (`scripts/render/`: newtask.test.js). Mark: CHANGES (new).

**UI-N14**
- Given: the connection drops while `#new` is shown.
- Then: the form stays editable and does not move, no banner is laid above it, "What happens" says "No connection
  since <HH:MM>. Your text is kept on this device. Adding is off until the connection is back." with "Try again",
  and no check is sent.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 11 of the build order adds it (`scripts/render/`: freshness.test.js). Mark: CHANGES (new).

**UI-N15**
- Given: `GET` of the snapshot's `project_info`.
- Then: each project carries `default_model`, `default_allowed_paths` and `intake` (`min_text_chars`, `strict`); a
  project the config no longer has carries none.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 03 of the build order adds it (`cmd/fanind/projectinfo_test.go`). Mark: CHANGES (new).

**UI-N16**
- Given: any state of `#new`, light and dark, at the five viewports of UI-N6.
- Then: a row of buttons starts 12 px under its field, chip list or hint; neighbouring buttons, and a field and its
  own button, are 8 px apart; the check fails on a copy with 2 px and 6 px.
- Source: the approved target of "Add a task" (docs/dev/mockups/new-task/concept.md, section 5). Test: none yet;
  slice 05 of the build order adds it (`scripts/render/`: newtask.test.js). Mark: CHANGES (new).
