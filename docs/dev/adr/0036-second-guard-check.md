# ADR-0036: A second guard check by a fresh reviewer

Status: withdrawn 2027-01-01, nothing of it is built and nothing reads a guard check any more. The prompt, the run and
the answer parser stood unused in `internal/guardcheck`, the config key `gate.guard_check` in
`internal/config`, and `gate.Target.GuardCleared` in `internal/gate`; all of them are gone. What stays is the part the
gate uses on its own: the owner-path list with its `[checkable]` part and the rules of QL-55 and QL-56 in
[gate](../spec/gate.md#what-the-guard-settings-may-hold-scenarios-ql-55-ql-56). A guard verdict is the owner's own, and
no model is asked about a guarded diff. Narrows
[ADR-0018](0018-automatic-owner-answers-and-workers-never-ask.md) (fixed rules in code, never a model's judgement).

## Context

A green, reviewed PR that changes a guarded file ([owner paths](../spec/gate.md#owner-paths-ql-16)) waits for the
owner's go, whatever the change does. Most such changes loosen nothing (a clearer message, a refactor, a new test),
and the owner reads each of them. The mechanical loosening check (`quality.guard_paths`) sees a removed test or a
raised limit by pattern but cannot judge Go code.

## Options

- **A. Ask always (today).** Safe; the owner reads every change of guard code, however small.
- **B. A wider mechanical detector.** Deterministic, but it cannot judge Go code: a changed condition is not a
  pattern, so it either holds everything or misses a loosening.
- **C. A second check by a fresh, strong reviewer that answers one question: does the PR loosen anything?** The
  model can only remove a question; the code picks the files it may be asked about and every failure is the
  owner's question as before.
- **D. The normal review answers it too.** Rejected: it reads the PR text and knows the worker's reasons, and the
  verdict it posts is a status that anybody with a push token can post.

## Decision

Owner decision of 2026-12-23: option C, a narrow exception to "fixed rules in code, never a model's judgement".
A clear no merges; loosening, doubt or a core file waits for the owner. The verdict is a row in fanind's store bound
to the exact head, never a forge status. Modes `off` (default), `shadow` and `on`; only the owner sets the mode.

Owner additions of 2026-12-25:

- Two steps. Step 1: only other projects' guarded files, and only the finding "ambiguous change". Step 2: fanin's
  own checkable part, only after the go state lives in its own owner-only package (fanin-1703).
- Hard kinds are never cleared by the check: a baseline or limit raised, a rule disabled, an exception added, a
  check or CI step removed.
- The checker gets the diff as untrusted data: no PR text, no commit messages, no worker reasons, and a prompt that
  never comes from the PR. Its only tools are `Read`, `Grep` and `Glob`, which cannot leave a clean copy of the base; it
  has no shell and loads no user or project settings, hooks, `CLAUDE.md` or MCP servers. The host's managed settings
  still apply. What the CLI does with the flags that ensure this was to be probed on the host, not assumed. Anything
  but a strict, structured verdict is no verdict.
- A not-clear verdict goes back to the worker once; a second one is the owner's item.
- Before mode `on`, a fixture set of loosening diffs, prompt injection included, must all be caught.
- The normal review reads its instructions from the base (fanin-1702).
- Some files are guarded in every project, whatever its config says
  ([fixed protected paths](../spec/gate.md#fixed-protected-paths-scenarios-ql-60-to-ql-64-sc-66)): workflows and `secrets/`
  on every change, build, lint, verify and agent files on a loosening. The check clears them only by the rules above.

## Consequences

- The owner reads only the changes of guard code the check does not clear; a wrong "clear" is the risk this ADR
  accepts, bounded by the code-side file list, the hard kinds, the strict verdict and the fixture set.
- The owner-path list gets two parts, and the code of the check is itself on the list before it exists.
- Nothing is built by this ADR; every rule is marked with its slice in the spec.
