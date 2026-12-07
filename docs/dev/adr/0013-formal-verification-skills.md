# ADR-0013: Formal verification as generated per-area skills, verdict in result.json

Status: accepted

## Context

Tests check the cases someone thought of. For a few properties (no merge without a green gate, a lock is never held
twice, a state machine never skips a state) a model checker, a verifier or a proof can check all cases within stated
bounds. A model drifts from the code unless something keeps it honest, and a tool differs per area (TLA+, a Go
verifier, a proof assistant, generated checks). The spec is [formal](../spec/formal.md).

## Decision

1. **One skill per area,** `.claude/skills/formal-verify-<area>/SKILL.md` plus `coverage.md`, in the project's repo.
   The project owns models, bounds and commands; fanin knows only the skill's name, the result and the gate cause.
2. **`coverage.md` is the contract.** Strict YAML frontmatter per property (`property`, `statement`, `harm`, `tool`,
   `tool_version`, `command`, `bounds`, `assumptions`, `files`, `functions`, `sync_commit`); an unknown key is an
   error. `files` and `functions` bind each model element to code, so a code change can mark the model `stale`.
3. **Five outcomes** in the `formal` section of `result.json`: `pass`, `violation`, `model_error`, `stale`,
   `skill_broken`. A violation is a finding about the code and fails the gate with its counterexample. `model_error`
   and `stale` are findings about the model: they open the task `maintain-formal-verification` and block the merge
   (cause `formal_maintenance`) until it is resolved.
4. **Fail closed.** An unreadable answer is an error, never `pass`.
5. **`sync_commit` moves only in a confirming run,** and only through the maintenance or setup PR; fanind never edits
   it.
6. **Bootstrap exemption** as for `verify-*`: a PR that only touches `.claude/skills/formal-verify-*/` is not
   verified by the skill it changes.
7. **Config:** `formal_verify: {timeout: 20m}`, a project key only. This slice builds nothing else.

## Alternatives

- **fanin ships the models.** Rejected: models are project knowledge and change with its code.
- **Treat `model_error`/`stale` as a failure of the PR.** Rejected: the code is not shown wrong; blocking the merge on
  a maintenance task keeps the model honest without blaming the diff.
- **Let the run advance `sync_commit` itself.** Rejected: a daemon edit would make the claim "model matches code"
  unreviewed; a PR makes it reviewable.
- **A tool-specific config block.** Rejected, as in [ADR-0012](0012-explore-bombadil.md): the next tool would force an
  incompatible schema change.

## Consequences

- A model that drifts blocks merges until a maintenance PR lands; the owner pays this price for a trustworthy `pass`.
- Properties are bounded: a `pass` means "no violation within `bounds` under `assumptions`", and `coverage.md` says so.
- Each run costs up to `formal_verify.timeout` per area.
