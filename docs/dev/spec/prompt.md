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
reason classes. No variant tells the worker to update the branch, set a title, wait for CI or review: fanind does
(SP-7). Golden files `testdata/worker-variant-*.golden.md` pin each variant.

The nudges (`prompt.Nudges`) are templates of their own: `nudge-stall` (no progress), `nudge-continue`
(NUDGE_CONTINUE, a stop without a result), `nudge-secure` (NUDGE_SECURE, push the unpushed commits; `nudge-secure-pr` for a PR task: push and carry on; `nudge-secured`, the answer to a pushed report after it),
`nudge-regate` (HINT, the re-gate before the merge was not green), `nudge-fix` (HINT, CI is red; `Vars.Log` appends the digest of the failed CI log in a code fence; `Vars.Lint` appends the lint findings in a fence, then `LintInstruction`, GH-71),
`nudge-review` (HINT, the review text), `nudge-verify` (HINT, the findings of a failed verify run and where its evidence is; VF-11), `nudge-conflict` (HINT and BASE, merge `origin/<base>` in, never
rebase), `nudge-pushed` (HINT, the pushed branch; open the PR and report `done_pr`, GH-16), `nudge-late` (HINT, the branch an earlier run reported late; continue from it, WD-10), `nudge-clash` (HINT, the clash note: other task and PR, path or number, next free number; renumber and report again, CH-32), `nudge-ci-fixed`
(BASE, the base branch is green again; merge it in), `nudge-hygiene` (HINT, the broken `pr_title_pattern` or `commit_trailers` rule with its correction; PH-10), `nudge-scope-widened` (HINT, the files fanind added to a blocked task's `allowed_paths`; finish and report, SC-8) and `nudge-verify-red` (HINT, the suspect test; BASE; finish
and open the PR, the forge CI decides, BR-2), and `nudge-quota-resumed` (no vars; the usage limit has lifted, carry on where it stopped, GH-67). The red-PR nudges (`nudge-fix`, `nudge-review`, `nudge-verify`,
`nudge-conflict`, `nudge-regate`) ask only to push the fix to the PR branch and never mention `done_pr` or `fanin_report`: the head trigger gates the
new head (GH-60, GH-61). The worker prompt says to report `done_pr` once, when the PR exists.

The worker templates put the task hint line last before the status-line part, so the hint is the last thing a worker reads before the format line.

## Rendering

`prompt.Render(name, Vars{Repo, Base, Hint, Worktree, Branch, Log, Handover})`:

1. `{{INCLUDE:part}}` is replaced by `parts/<part>.md`, repeatedly (at most 16 rounds, so a cycle is an error).
2. Any remaining placeholder other than `{{REPO}}`, `{{BASE}}`, `{{HINT}}`, `{{WORKTREE}}`, `{{BRANCH}}` is
   `ErrPlaceholder`. The worker templates send the worker to the prepared `{{WORKTREE}}` on `{{BRANCH}}` (SP-12).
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

## Report instruction

The bash status-line part becomes the `status-line` part: before finishing, call the MCP tool
`fanin_report` (`faninmcp.ToolReport`) once, then end with the one-line format of the template. The instruction is the
line right before the format line and appears once. No worker prompt asks for a review of the worker's own,
neither of the local diff nor of the PR: fanind's `fanin/review` is the one review per head (OC-15).

Golden files in `internal/prompt/testdata` pin each rendered template (`go test ./internal/prompt -update`).
