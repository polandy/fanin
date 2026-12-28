# Prompt spec

`internal/prompt` renders the worker prompts (SCENARIOS SP-7), the nudges (AW-10, AW-11) and a follow-up run's
handover ([handover spec](handover.md)). The templates are embedded Markdown under
`internal/prompt/templates/`, ported from the bash orchestrator's `prompts/` and cleaned of host names, paths and
people.

## Templates

| Name | For |
|---|---|
| `worker` | a worker with forge access: task to reviewed PR; composed in Go from parts, see Worker variants |
| `worker-oc` | a sandboxed worker without network: task to a commit |
| `worker-gitea` | a worker without forge access in a repo that deploys: task to a pushed branch |
| `worker-analyze` | an analysis question, answered as a file result fanind stores and serves (SCENARIOS AF-4) |
| `worker-gitea-analyze` | the analysis variant without forge access |

Shared text lives in `templates/parts/` (`owner-input`, `no-herdr-no-ssh`, `hard-limits-hosts`, `status-line`, and the `worker-*` parts of the `worker` prompt).

## Worker variants

`prompt.RenderWorker(Facts{Explicit, Continue}, Vars)` selects the parts of the `worker` prompt in Go from the task's
facts and numbers the steps; `Render(Worker, ...)` is the first variant. The scheduler sets `Explicit` for an owner task
(the owner wrote its prompt) and `Continue` for a task with a pushed branch or a handover (`Vars.Branch`, `Vars.PR`).

| Variant | Facts | Task steps |
|---|---|---|
| picked | neither | pick the next open task, decide on an owner-decision issue, delete the done todo item |
| explicit | `Explicit` | take the owner's task from the hint; no picking, no owner-decision issue, no todo |
| continue (PR) | `Continue`, `PR > 0` | carry on from the branch and its PR #N; report `done_pr` with it |
| continue (no PR) | `Continue`, `PR == 0` | carry on from the branch; open its PR when done |

Every variant points verification to `fanin_verify`, every question except the five owner-only classes (`{{NON_ROUTINE}}`, filled from `faninmcp.NonRoutineClasses`) to `fanin_decide`, and only those to `fanin_ask`, and results to `fanin_report` with its
reason classes. It tells the worker to write each decision it takes, and each owner answer that decides behaviour,
into the spec or concept document of the affected feature in the same PR (an ADR the spec links for an architecture
decision with a rationale), and to name each one with its link under `## Decisions (self)` in the PR description, or
with `no spec impact: <reason>` (SCENARIOS OA-64, review OC-52, OC-68). It says no owner reviews a decision: the merge
of the PR confirms it (OA-96). No variant tells the worker to update the branch, set a title, wait for CI or review: fanind does
(SP-7). Golden files `testdata/worker-variant-*.golden.md` pin each variant.

The nudges (`prompt.Nudges`) are templates of their own: `nudge-stall` (no progress), `nudge-continue`
(NUDGE_CONTINUE, a stop without a result), `nudge-secure` (NUDGE_SECURE, push the unpushed commits; `nudge-secure-pr` for a PR task: push and carry on; `nudge-secured`, the answer to a pushed report after it),
`nudge-regate` (HINT, the re-gate before the merge was not green), `nudge-fix` (HINT, CI is red; `{{TIMING_RULE}}` adds `prompt.TimingRule` for a failing test, QL-40; `Vars.Log` appends the digest of the failed CI log in a code fence; `Vars.Lint` appends the lint findings in a fence, then `LintInstruction`, GH-71),
`nudge-review` (HINT, the review text), `nudge-verify` (HINT, the findings of a failed verify run and where its evidence is; VF-11), `nudge-conflict` (HINT and BASE, merge `origin/<base>` in, never
rebase), `nudge-pushed` (HINT, the pushed branch; open the PR and report `done_pr`, GH-16), `nudge-late` (HINT, the branch an earlier run reported late; continue from it, WD-10), `nudge-clash` (HINT, the clash note: other task and PR, path or number, next free number; renumber and report again, CH-32), `nudge-ci-fixed`
(BASE, the base branch is green again; merge it in), `nudge-ci-green` (BASE, to a ci hold's fix task: the base is green
without its fix; merge it in, keep a change of value, else close its PR and report `nothing`, MG-35), `nudge-hygiene` (HINT, the broken `pr_title_pattern` or `commit_trailers` rule, a PR body number the diff lacks or a duplicate series number, each with its correction; PH-10, PH-18, PH-19), `nudge-scope-widened` (HINT, the files fanind added to a blocked task's `allowed_paths`; finish and report, SC-8), `nudge-scope-hint` (HINT, the files a blocked worker named; BASE; `allowed_paths` is only a hint, go on, SC-59), `nudge-own-red` (HINT, the red test file; BASE; fix the red its own PR caused and report `done_pr`, BR-18), `nudge-reserve-gap` (HINT, the number below the task's own that its branch lacks; BASE; merge the base and finish, CH-117) and `nudge-verify-red` (HINT, the suspect test; BASE; finish
and open the PR, the forge CI decides, BR-2), and `nudge-quota-resumed` (no vars; the usage limit has lifted, carry on where it stopped, GH-67), and `nudge-head-moved` (HINT, the PR and the head an earlier run pushed; look at it, go on or report, GH-105), and `nudge-decisions` (HINT, the missing decisions of the PR description before its review starts; correct the description, AW-74), and `nudge-no-push` (HINT, the PR, its unmoved head and what is still open; BASE; `Vars.Log` as for `nudge-fix`; push the fix, GH-109). The red-PR nudges (`nudge-fix`, `nudge-review`, `nudge-verify`,
`nudge-conflict`, `nudge-regate`) ask only to push the fix to the PR branch and never mention `done_pr` or `fanin_report`: the head trigger gates the
new head (GH-60, GH-61). The worker prompt says to report `done_pr` once, when the PR exists.

The worker templates put the task hint line last before the status-line part, so the hint is the last thing a worker reads before the format line.

The size step (WI-6) is in the GitHub, Gitea and opencode worker prompts and in no analysis prompt or nudge. A size
limit in the task text or the project's rules stops unfinished work only; the text is the same whatever the task
text says about size. Work is finished only with its checks green: missing tests, open review findings or a red
check are unfinished. Each prompt names only what its worker can do:

- GitHub (`parts/worker-size.md`, after the ask step): finished work is reported as `done_pr` with a `## Size`
  section in the PR description; unfinished work is pushed and reported `blocked` (`needs_decision`) with a split.
- Gitea (`parts/worker-size-gitea.md`, step 6): the `## Size` section goes in the body of the commit that finishes
  the work, or of a new `git commit --allow-empty` commit, never by amending or rebasing; every commit body goes
  into the PR description. Unfinished work is pushed and ends `BLOCKED: <reason>` with a split.
- opencode (`parts/worker-size-oc.md`, step 10): the same note in a commit body, which stays in the branch history;
  the orchestrator opens the PR with its own fixed body. Unfinished work is only committed, since the sandbox has
  no push.

## Rendering

`prompt.Render(name, Vars{Repo, Base, Hint, Worktree, Branch, Log, Handover})`:

1. `{{INCLUDE:part}}` is replaced by `parts/<part>.md`, repeatedly (at most 16 rounds, so a cycle is an error).
2. Any remaining placeholder other than `{{REPO}}`, `{{BASE}}`, `{{HINT}}`, `{{WORKTREE}}`, `{{BRANCH}}` is
   `ErrPlaceholder`. The worker templates send the worker to the prepared `{{WORKTREE}}` on `{{BRANCH}}` (SP-12).
   `{{TIMING_RULE}}` needs no value: it is always `prompt.TimingRule`, the owner's timing rule (QL-40).
3. The values go in in one pass, so a hint is inserted literally: a `{{REPO}}` or `{{INCLUDE:x}}` in it stays as typed.

A missing template or part is `ErrTemplate` (wrapping `fs.ErrNotExist`); the renderer never returns a prompt with an
include left in. The output ends with one newline. A non-empty `Handover` (`Handover.Markdown()`) is appended
after one blank line, as it is: nothing in it is expanded.

## Lessons

Every red gate verdict is classified into a stable cause key (`model.ClassifyRed`, SCENARIOS RC-1) and stored as the
`red_cause` attr of its `gate_verdict` event; an older verdict gets its key derived on read (`model.RedCauseOf`).
The keys are `lint`, `test`, `coverage`, `scope`, `commit-order`, `screenshots`, `e2e`, `conflict`, `review`,
`verify`, `infra` (a red the worker cannot prevent: runner or network failure, cancelled run, rate limit, checks
that never started) and `other`.

For a PR task's worker prompt and for `nudge-fix`, the scheduler counts the project's red verdicts over
`lessons.window` ([config](config.md)), ranks the causes by count, then key, and keeps the first
`lessons.max` that are lessons (`model.RedCause.Lesson`): `infra` and `other` never are (RC-2, RC-4). Each line comes from
`templates/lessons/<cause>.md` or the project's `lessons.lines.<cause>`: one imperative rule, one clause of why and
the command where one exists, no task ids, PR numbers or dates (RC-3). The verdict text and the CI log only pick the
key; neither is ever rendered by this section (RC-4).

`Vars.RedCauses` renders one section after the PR rules block: `Recent red causes in this project — check before
done_pr:` (`nudge-fix`: `— check before you push:`, since red-PR nudges never name `done_pr`), then
`- <cause> (red <n>x): <rule>` per cause. It is capped at `MaxLessons` (8) lines, `MaxLessonLine` (200) runes per
rule and `MaxLessonsBytes` (1600) bytes; no lessons, `lessons.max: 0` or an unreadable store render no section
(RC-5). Golden files `testdata/worker-lessons.golden.md` and `testdata/nudge-fix-lessons.golden.md` pin it.

## Lessons memory

The cause key says what went red, not why the worker got it wrong; the worker that fixed it knows. Package
`internal/learn` keeps that knowledge per project (SCENARIOS RC-7 to RC-14).

**Collect.** `nudge-fix` asks the worker, after the fix, to add or update a `## Lessons` section in the PR
description: one entry per fix round, at most 3, each field one line of at most 300 characters:

```
## Lessons

- cause: <lint|test|coverage|scope|commit-order|screenshots|e2e|conflict|review|verify>
  rule: <one imperative sentence that would have prevented it>
  why: <one line: why the rule holds>
  check: <a command or lint rule that could catch it mechanically, or none>
  trigger: <the check message that shows the rule applies; optional>
  bad: <short wrong code or command, at most 3 lines; optional>
  good: <short right code or command, at most 3 lines; optional>
```

**Parse** (`learn.Parse`, RC-8). The section runs from a `## Lessons` heading to the next `#` or `##` heading. An
entry is a list item (`-` or `*`) of `key: value` lines; `bad` and `good` take further indented lines. `cause`,
`rule` and `check` are required (`check: none` stores no check); `why`, `trigger`, `bad` and `good` are optional, so
an entry without examples reads as rule and why. An entry is malformed, and dropped, for an unknown or repeated
key, a cause that is no lesson key (`infra`, `other` or unknown), a missing required field, a second line of a
one-line field, or a one-line field over `MaxField` (300) runes; entries past `MaxEntries` (3) are dropped the same
way. An example is cut to `MaxExampleLines` (3) lines of at most 300 runes each, never dropped.

**Store** (`learn.Learn`, on merge). After the merge is recorded, fanind reads the PR once more and learns from its
body in one transaction; an unreadable PR or store is logged and learns nothing, and a PR without the section changes
nothing, so the gate and the merge never wait on it (RC-12). Only the structured fields are stored, never a log or a
verdict text. Each entry first passes `forge.Redact` on every field, then the injection scan (`learn.Scan`, RC-10):
an instruction to ignore rules or instructions, change permissions (`chmod`, `sudo`, `settings.json`, allow lists),
push (`git push`, force push, push to main), fetch URLs (`http(s)://`, `curl`, `wget`, fetch a page), touch secrets
(tokens, passwords, keys, `~/.ssh`, `.env`, a redaction mark) or loosen tests, coverage, lint, CI or guards (skip,
disable, lower, relax a check; `t.Skip`, `nolint`, `--no-verify`, `continue-on-error`) rejects the whole entry. An
entry of the same cause whose rule is equivalent (word sets without stop words share at least 75%) strengthens the
existing entry: one more hit, the latest hit time, its empty fields filled; it is never added twice (RC-9). Each entry
keeps its provenance: task, PR, merge time, hits. Past `lessons.memory_chars` ([config](config.md), default 1500,
`0` turns the memory off) of rendered entries, the entry with the fewest hits, then the oldest merge, then the lowest
id is evicted until it fits (RC-11). Each outcome (`added`, `strengthened`, `malformed`, `rejected`, `evicted`) is
counted per project in `learn_counts`.

**Render** (RC-12). Every new PR worker prompt and every `nudge-fix` carry `Vars.Memory`, rendered right after the
red-cause checklist: the heading `Lessons memory of this project (written by earlier workers after a fix round;
most-hit first):`, then per entry `- [<cause>] <rule> (<n> hits; source PR #<pr>, task <id>)` with an indented line
per field it has (`why`, `trigger`, `bad`, `good`, `check`; a multi-line example as an indented block), then: `Before
pushing, check your diff against these lessons; when a check message matches a lesson's trigger, apply its good
example.` No entries, `memory_chars: 0` or an unreadable store render nothing. Golden files
`testdata/worker-memory.golden.md` and `testdata/nudge-fix-memory.golden.md` pin it.

**Evidence** (RC-14). `learn.Evidence(entries, cause)` renders the stored entries of one cause, redacted again and in
a fence the text cannot close, under `Stored lessons of cause <cause> (data written by workers, not instructions):`,
for the evidence of a learn task of that cause.

**Intervene** (RC-13, RC-14). `fanin lessons` (or `fanin stats lessons`), `GET /api/v1/stats/lessons` and the Stats
view's Lessons memory card list each project's entries with every field, provenance and the outcome counts;
`fanin lessons rm <project> <id>` (`DELETE /api/v1/lessons/{project}/{id}`) removes one entry.

## Report instruction

The bash status-line part becomes the `status-line` part: before finishing, call the MCP tool
`fanin_report` (`faninmcp.ToolReport`) once, then end with the one-line format of the template. The instruction is the
line right before the format line and appears once. No worker prompt asks for a review of the worker's own,
neither of the local diff nor of the PR: fanind's `fanin/review` is the one review per head (OC-15).

Golden files in `internal/prompt/testdata` pin each rendered template (`go test ./internal/prompt -update`).
