# ADR-0007: A config reload refuses to drop a project with live tasks

Status: accepted (owner order 2026-12-03, "das muss möglich werden")

## Context

Config changes needed a fanind restart, and at the time a restart waited until no task was live (#197 since lets it
happen at any time). The reload ([spec](../spec/config.md#runtime-reload)) swaps the config whole. Most keys are read on every step and simply
take effect. A project that leaves the scheduler is different: its runs hold slots, timers, worktrees and PRs the
scheduler drives, and dropping the project mid-run leaves them to nobody.

## Options

- **A. Refuse.** A reload that drops (or adds) a project while it has a task past `queued` is refused as a whole,
  `409 conflict` naming the project; the owner pauses the project, lets the live tasks finish and reloads again.
  Nothing is half-applied.
- **B. Drain.** The reload is applied; the project stops taking queued tasks, its live runs are driven to the end and
  the project leaves when the last one ends. Needs a `draining` state per project, a second project list in the
  scheduler, a surface that shows the drain, and tests for every timer and hold on a draining project.
- **C. Cancel.** The live runs are cancelled with the reload. Loses work the owner did not ask to lose; the task
  says "make config changes take effect", not "stop workers".

## Decision

A. `pause` already exists for stopping intake to a project, and a refused reload tells the owner exactly which
project blocks it. The same rule applies to `max_parallel`: a lowered limit stops no worker and only holds back new
ones (CR-6), so no running work is ever lost by a reload.

The `config_reloaded` event is the first event without a project: it belongs to the daemon, so `EventType.Daemon()`
marks it and the store takes it without one; every other event still needs a project.

## Consequences

- Removing a busy project is two steps: pause, wait, reload. The reload's answer names the project.
- Restart-only keys (listener, store, forge clients, project `path`/`host`/`forge`/`base`/`loop`) keep their old
  value and are named as kept; nothing is rebuilt at runtime.
- Should draining become worth it, it is an addition behind the same refuse-by-default: option B with its own ADR.
