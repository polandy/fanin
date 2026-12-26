## Project worker instructions

**WI-1**
- A project's `instructions` (text) or `instructions_file` (path in its checkout) is the standing rule block of
  its workers. Neither set means no block.
- Source: bash prompt headers pasted into every task text. Test: `internal/config/instructions_test.go`. Mark: CHANGES (new key).

**WI-2**
- `instructions` and `instructions_file` are project-only keys: both together, an empty text, an absolute or
  `..` file path, a text over 16 KiB and an unknown sibling key are config errors naming the key.
- Source: —. Test: `internal/config/instructions_test.go`. Mark: CHANGES (new).

**WI-3**
- An `instructions_file` that is missing or empty fails the task before its worker starts, naming the key, the
  file and the fix; it is never skipped.
- Source: —. Test: `internal/config/instructions_test.go`, `internal/sched/dispatch_test.go`. Mark: CHANGES (new).

**WI-4**
- A file over 16 KiB, or one that links out of the checkout, is refused the same way.
- Source: —. Test: `internal/config/instructions_test.go`. Mark: CHANGES (new).

**WI-5**
- Every worker prompt ends with the block `Standing rules of this project:` and the rules, after the template and
  before any handover; the rules are inserted as they are, never expanded. Nudges carry no block.
- Source: —. Test: `internal/prompt/prompt_test.go`, `internal/sched/dispatch_test.go`. Mark: CHANGES (new).

**WI-6**
- The GitHub, Gitea and opencode worker prompts carry the size step once: a size limit stops unfinished work only.
  GitHub: finished, green work over it is reported as `done_pr` with a `## Size` section in the PR description;
  unfinished work is `blocked` (`needs_decision`) with a split. Gitea and opencode name only what those workers can
  do: the `## Size` section goes in the body of the commit that finishes the work or a new `--allow-empty` commit, never an amend or rebase; unfinished work is pushed (Gitea) or committed
  (opencode) and ends `BLOCKED: <reason>` with a split; neither names `done_pr`, a PR description or, for opencode,
  a push. The analysis prompts and nudges do not carry the step, and a task text with a stop line leaves it unchanged.
- Source: —. Test: `internal/prompt/worker_test.go`. Mark: CHANGES (new).
