# Simplification plan

The record of what was taken out of fanin and in which order, and of what is still queued. One wave per commit
series: each ends with `make ci` green, the scenario lists and `scripts/scenario-open.txt` consistent, and the docs
saying what the code does.

## Done in this branch

| Wave | What left | Why |
|---|---|---|
| Shadow importer | the bash state importer under `scripts/` and its golden tests | fanind reads its own store; nothing ran the importer since the cutover |
| Second guard check | `internal/guardcheck`, `gate.guard_check`, `gate.Target.GuardCleared` (ADR-0036 withdrawn) | nothing ever called it; a guard verdict is the owner's own |
| Load half of placement | `internal/hostload` with its readers, judge, hysteresis, settling charge and idle watch; the keeper and its loop, snapshot and gauges in `cmd/fanind`; the config keys `placement.load`, `rank`, `max_workers`, `local_max_workers`; the snapshot blocks `host.load` and `host.idle`, the status load lines, the queue and rank chips, the five `fanin_host_*` metrics; the load scenarios LD-2 to LD-9, LD-11, LD-18, LD-19, LD-22 to LD-24, LD-27 to LD-31, ST-11, ST-12 and UI-38 to UI-44 | the operator runs fanind locally with workers on a few hosts they own; a start needs to know which hosts are up, what they are and where the worktrees live, not what their load average is. The choice is the live workers for their cores; `fanin host-probe` keeps os, arch, cores and the asked filesystems (ADR-0034 withdrawn as a load probe, the smaller half kept) |
| TUI | `fanin tui` (`cmd/fanin/cmd_tui.go` and its registration) and `internal/tui` (frame, glyphs, model, palette, render, run) with its tests and screen goldens; the roughly twenty vendored charmbracelet and termenv modules only it used; the TU scenarios TU-1 to TU-28, their open marks and the `Terminal client` section of `docs/user/operation.md` | a stub: every data call answered "No data yet."; the web UI is the UI, and `fanin overview` and the one-shot CLI commands cover the terminal |

## Queued for the orchestrator

The orchestrator holds the queue file and imports it with `fanin-orch task import <file> --project fanin`. Each line
is one task, each waits for the one before it.

1. **The learning layer.** `internal/learn` (curate, eval, memory), `internal/lesson`, `internal/milestone`,
   `internal/triage` and their loops hang on the scheduler through the `Deps.Learner` seam alone. Decide first whether
   the operator uses lessons at all; when not, cut the seam and the layer, the `learn` config block, the learn task
   kind and the LR and RC scenarios with it.
2. **Structure after the cuts.** With the load half gone, several `cmd/fanind` files are thin (hostcheck, hosthealth,
   spread, sched wiring). Merge what only wires, drop the config keys no file reads any more, and let
   `docs/dev/spec/sched-files.md` and scenariocheck follow.

## Rules for every wave

- A test commit naming the scenarios before production code (`scripts/check-test-first.sh`); an ID that leaves the
  lists is a quality-guard change and is named in the commit.
- Scenario files, `scripts/scenario-open.txt` and `quality/baseline.json` stay consistent with the code in the same
  wave; `go run ./cmd/scenariocheck -strict` is the gate.
- Generated things (`config/schema/*.json`, `docs/dev/openapi.yaml` with its oapi-codegen client,
  `scripts/render/stream-types.json`) are edited with the code they describe, not after it.
- Nothing moves a running worker's host; a task keeps its host until the reaper removes its worktree
  ([placement](spec/placement.md), [kept host](spec/kept-host.md)).
