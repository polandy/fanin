# ADR-0005: Verify by a fresh agent run per PR head

Status: accepted (owner decision 2026-12-03: block named `verify_run`, the `verify` step list stays)

## Context

CI and the review read the diff; neither starts the change. A head can be green and still not work when run.
The worker that wrote the change is the wrong judge: it holds its own assumptions. The project key `verify` already
holds the fast shell steps of `fanin_verify` (AW-17), so a new block needs another name.

## Options

- **A. Extend the worker's `fanin_verify`.** Cheap, but the same agent grades its own work and a long run blocks it.
- **B. A CI job.** Fresh, but a CI job cannot follow a skill, drive a UI or leave evidence the owner reads.
- **C. A fresh agent per head that follows the project's verify skill, with its own status and gate cause.**

## Decision

C, opt-in per project as `verify_run: {skill, required_for, host, timeout, model}`. Each head gets a new agent on the
local host, status `fanin/verify`, gate causes `no_verify` and `verify`, verdicts `pass|fail|skill_broken`, and
evidence under `runs/<run>/evidence/`. The skill is read from the base branch, so a PR cannot weaken the check that
verifies it; a PR touching only `.claude/skills/verify-*/` is exempt so the skill can be introduced and fixed.

## Consequences

- A project without `verify_run` is unchanged; the gate gains a context only where the block is set.
- Every head costs one agent run; `required_for` and the docs-only skip bound it.
- `skill_broken` keeps a faulty skill from being blamed on the worker.
- A verify host must be local, so evidence and process cleanup stay on one machine. Revisit if remote runs are needed.
