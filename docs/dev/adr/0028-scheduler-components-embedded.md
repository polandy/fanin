# ADR-0028: Scheduler components embedded by value, with a host interface each

Status: accepted

## Context

`internal/sched` was one type, `Scheduler`, with 764 methods, about 35 `Deps` fields and many in-memory maps.
Every change to gate, merge or timers touched the same type and state, and its tests all went through the big
harness (arch review E13). The first step extracts three components: `MergeQueue`, `GateControl` and `Timers`.
It must be a pure move: no behaviour change, and the existing sched tests stay as they are. Those tests call
moved methods on the scheduler (`h.s.ownerGo`, `h.s.watchStalls`), read moved state (`h.s.goHead`) and build bare
`&Scheduler{...}` literals that set loop fields and call moved code.

## Decision

- **Embedded by value.** `Scheduler` embeds `MergeQueue`, `GateControl` and `Timers`. Promoted methods and fields
  keep every other scheduler file and every test compiling unchanged. A value, not a pointer: a bare
  `&Scheduler{}` then holds zero components whose maps read like the old nil maps, where a nil pointer panics.
  A named field (`s.merge.X`) was rejected: it rewrites every caller and about 70 test call sites.
- **A host interface each.** A component calls nothing on `Scheduler` directly: `mergeHost`, `gateHost` and
  `timerHost`, next to each type, list exactly the methods its moved code calls, other components' included
  (the scheduler offers them through the embedded component). `New` binds `d` (a pointer to the scheduler's
  `Deps`) and `host` (the scheduler). Each component has a one-line `logFor` that asks the host.
- **Receiver name `s` kept** in the moved methods, so the move diff shows only `s.host.` and the receiver type.
- **State a component owns** is the state only its files and the scheduler's own code use. State that other
  components use, or that a test literal sets (`held`, `busy`, `gates`, `heads`, `slotWaits`, `stuckReads`,
  `descReview`), stays on `Scheduler`; the component reaches it through a host accessor that returns the live map
  or makes the one write, so the behaviour is the same.
- **Reactor code stays.** `applyStoreEvent`, `reported` and `reconcile` live in `timer.go` but stay `Scheduler`
  methods: they are the reactor and the reconciler, the next step's scope.
- **Bare literals in tests** that reach moved code are wrapped in `wired(...)` (`internal/sched/wired_test.go`),
  which binds `d` and `host` as `New` does and leaves the maps nil like the literal's own. Nine literals in five
  test files needed it; no assertion changed.
- **Touched complex functions are split.** The lint limits gocognit to lines that differ from `origin/main`, so a
  moved function over the limit counts as new; each was split into helpers with the same control flow, and
  `lint.gocognit` in `quality/baseline.json` drops from 122 to 111.

## Consequences

- Each component has unit tests with a small fake host (`fakeMergeHost`, `fakeGateHost`, `fakeTimerHost`) that
  embeds the interface and overrides the calls under test; any other call panics, so a test sees the component
  reach further than intended.
- The host interfaces are wide (56, 94 and 51 methods): they show the coupling the move left. The next step
  (reconciler/restart, admission and reactor) moves more code out and narrows them.
- The method set of `*Scheduler` still contains the promoted methods; its declared methods drop from 764 to 649.
