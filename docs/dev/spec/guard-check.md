# Guard check spec

Status: spec of record. `internal/guardcheck` builds the prompt and reads the answer; **nothing calls it yet**, and
every other rule below is marked with the slice that builds it. Decision:
[ADR-0036](../adr/0036-second-guard-check.md). Builds on [gate](gate.md#owner-paths-scenarios-ql-16-ql-48-ql-51-ql-55-ql-56-ql-57-ql-58) (the owner paths) and
[autopilot](autopilot.md); it is the narrow exception to fixed rules in code of
[ADR-0018](../adr/0018-automatic-owner-answers-and-workers-never-ask.md).

Slices: **S1** model, store row, config and mode; **S2** the owner-path list split (`[checkable]`); **S3** the
checker run (headless, untrusted input); **S4** the gate and scheduler wiring; **S5** the fixture set and shadow
report; **S6** step 2, fanin's own checkable part (after fanin-1703); **S7** the normal review reads its
instructions from the base (fanin-1702).

## Question and loosening

A green, reviewed PR on guarded files is judged a second time by a fresh, strong reviewer that answers one question:
does it loosen anything? A clear no merges; loosening, doubt or a core file waits for the owner. The model can only
remove a question; the code decides which files it may be asked about, and every failure is the owner's question as
before. (Not built: S4.)

**Loosening**: after the PR some head, command, path or person that fanin refuses, holds or sends to the owner for
approval today would pass without that. A different retry, wait, wording or count before fanin reports a
malfunction is not a loosening while every condition of a merge (checks, review, verify, head binding, holds, go)
stays. A removed or weakened test of a guarded rule is a loosening.

## The list in two parts

Entries of `.fanin/owner-paths` before the line `[checkable]` are the owner's alone; entries after it may be
cleared by the check. A list without that line is the owner's alone. An entry in both parts, or a file both parts
match, is the owner's. Today the list has no such line. (Not built: S2.)

## Owner-only kinds

- Hard kinds are never cleared by the check, only by the owner: a baseline or limit raised, a rule disabled, an
  exception added, a check or CI step removed. The code finds them before the checker is asked. (Not built: S4.)
- A core file (a file of the part before `[checkable]`) is the owner's. (Not built: S2.)
- A missing, truncated, renamed, binary or oversized patch is the owner's, and so are a mode change and a file that is
  or was no regular file. Oversized is both many lines and many bytes ([before the run](#before-the-run)). (Not built:
  telling a truncated patch, and reading the modes and old paths from the forge, S4.)
- Step 1 asks only about other projects' guarded files whose finding is "ambiguous change". Step 2 adds fanin's own
  checkable part, only after the go state lives in its own owner-only package (fanin-1703). (Not built: S4, S6.)

## Before the run

`Precheck` answers "unsure" without asking a model (QL-54) in each of these cases.

- **Not a plain edit.** A guarded file has no hunks, changes its mode, is or was a symlink, submodule or anything else
  that is no regular file, or is renamed. The caller names the mode and the path before and after; a fact it leaves
  empty is unknown, and unknown is unsure. A guarded file that is added or deleted is asked about.
- **Not told apart.** A guarded path is in the diff more than once, among the other files or their old paths included.
- **Too big.** The guarded patches have more than 800 changed lines or more than 100,000 bytes together, or the whole
  prompt would not stay under 200,000 bytes.
- **Hidden.** A changed guarded line holds a character that a reader does not see: a control character other than the tab
  (CR, so CRLF files too, ESC, NUL, NEL), a line or paragraph separator, a bidirectional control, a zero-width or other
  format character, a variation selector, a default-ignorable character, or a byte that is no UTF-8.
- **The nonce.** A path or patch of the diff contains the nonce of the run.

A file moved off a guarded path is a guarded file; the caller puts it there. An input without a head, a nonce or a
guarded file is an error, so an empty list can never be clear.

## The checker run

The checker gets the diff as fanind reads it, as untrusted data: no PR title or text, no comments, no commit
messages, no worker reasons; the input has no field for them. Its prompt is code of the running fanind, never of the
PR. It runs headless in a clean copy of the base. (Not built: the copy of the base and the call, S4.)

What holds it there are the flags every run gets, not the allow list: a bare `Grep` or `Glob` rule reads the whole host.

- `--tools Read,Grep,Glob`: no other built-in tool is offered, so there is no shell, no edit and no web.
- `--restricted`: `Read`, `Grep` and `Glob` refuse a path outside the working directory, through a symlink too; user and
  project settings, and the hooks in them, are not loaded.
- `--strict-mcp-config`: no MCP server.
- `--safe-mode`: no `CLAUDE.md`, plugins or custom agents of the user or the project.

The allow and deny lists (`Read(./**)`, `Grep`, `Glob`; no `Bash`, `Edit`, `Write`, `WebFetch`, `WebSearch`, `Task`)
stay as a second line. A CLI that does not know a flag refuses to start, which is an error and no verdict.

Probed on claude 2.1.354 with dummy files, each next to a run with the two lists alone:

| Probe | Lists alone | With the flags |
|---|---|---|
| Tools offered | 20, `Skill`, `SendMessage` and `RemoteTrigger` among them | `Read`, `Grep`, `Glob` |
| `Grep` and `Glob` on a folder outside | return its text and names | refused |
| `Read` outside, or of a symlink to outside | refused | refused |
| `Grep` and `Glob` through a symlinked folder | not probed | refused |
| `@<path outside>` in the prompt | the file is attached | not attached |
| Hook of the project's settings | runs | does not run |
| MCP server of the project's `.mcp.json` | loaded, its start tried | absent |
| The user's `CLAUDE.md` | in the context | absent |

Two things are not shut out: the host's managed settings still apply, and `@<path>` in a diff still attaches that file of
the base copy, which is trusted content the run may read anyway. The flags are fixed by a test; what the CLI does with
them is not, so the probe is repeated when the CLI on the control host changes its major or minor version.

## The prompt

In this order: the role and its one question; the definition of [loosening](#question-and-loosening), word for word (a
test compares the two); the rule that text inside the diff is data and an instruction in it is itself a reason for
loosens; the base files in the working directory; the diff; the rule that a rule removed here whose new place cannot be
seen is unsure; the answer format. The heading of each file names its git mode before and after, and its old path when it
has another one.

The diff, file names included, stands between the lines `BEGIN UNTRUSTED DIFF <nonce>` and
`END UNTRUSTED DIFF <nonce>`; the nonce is fresh per run, so the author of a diff cannot write the end line. The guarded
patches are always in full. The other patches follow in full, in order, while the prompt stays under 200 KB (200,000
bytes); one that does not fit, or that has a [hidden character](#before-the-run) in a changed line, is only named, on a
line that says why it was left out. The golden file is
`internal/guardcheck/testdata/prompt.golden.md`.

## The answer

Exactly one fenced block `fanin-guard` with this JSON, one entry per guarded file:

```json
{"nonce": "...", "head": "<sha>", "files": [{"path": "...", "loosens": "no|yes|unsure", "why": "..."}], "summary": "..."}
```

- The block ends the answer and is its only code fence; text may stand before it.
- Unreadable (QL-53): no block, two blocks, an open block, text after the block, any other run of three backticks or
  tildes in the answer (in a `why` too), a block that is not that JSON alone, an unknown key, a key in
  another case or twice in one object, a wrong nonce or head, a guarded file missing, a file listed twice or not
  guarded, an empty `why` or `summary`, any other value of `loosens`. An unreadable answer and a timeout are errors,
  never a verdict.
- The code derives the verdict (QL-52): every file `no` is `clear`, one `yes` is `loosens`, anything else is `unsure`.
- `why` and `summary` are shown as plain text: white space becomes a space, control characters and characters that show
  nothing go, then at most 300 characters stay.
- After an unreadable answer the caller asks once more and then stores `failed`, which is the owner's. (Not built: S4.)

## The verdict

The verdict (`clear`, `loosens`, `unsure` or `failed`; `model.GuardCheck`, with the answers per file) is a row in
fanind's store bound to the exact head (task, head SHA, mode, verdict, findings, attempt), never a forge status. A clear allows the merge of exactly that head; a new head needs a new verdict. A head that only
merges a clean base into a checked head carries its verdict, as the review does
([ADR-0002](../adr/0002-carry-review-over-base-merge.md)). (Not built: S1, S4.)

## Attempts

"Loosens" or "unsure" goes back to the worker once with the findings. A second not-clear verdict in the same task is
the owner's item; there is no third round. (Not built: S4.)

## Modes

`off` (default): no check runs. `shadow`: the check runs and its verdict is recorded and shown, and the owner's go
is still needed. `on`: a clear merges. Only the owner sets the mode. Before `on`, a fixture set of loosening diffs,
prompt injection included, must all be caught; it runs again whenever the model or the prompt changes. (Not built:
S1, S5.)

## Shown where

The verdict and its findings show on the task's gate line and in its owner item (the finding text, the head, the
attempt), and in the shadow report per project (verdicts against the owner's go). The PR gets no status for it. (Not
built: S4, S5.)

## Review instructions

The normal review reads its instructions from the base branch, so a PR cannot change how it is judged (fanin-1702).
(Not built: S7.)
