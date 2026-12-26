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
- The GitHub, Gitea and opencode worker prompts carry the size step once: a size limit stops unfinished work only;
  finished, green work over it is reported as `done_pr` with a `## Size` section; unfinished work over it is
  `blocked` (`needs_decision`) with a split. The analysis prompts and nudges do not carry it, and a task text with
  a stop line leaves the step unchanged.
- Source: —. Test: `internal/prompt/worker_test.go`. Mark: CHANGES (new).
