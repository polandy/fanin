/pr-review 42

fanin rules for this run: review only. The current directory is head abc123def4567890 of branch feat/widget, checked out detached.
Post the verdict comment as the skill says: first line `## PR quality review`, last line `Merge readiness: Ready` or `Merge readiness: Not ready`.
The PR title and body as of this review (read live; judge these, not an earlier copy):
Title: feat: add the widget
Body:

A blocker that rests only on this title or body text has class `description`: the worker edits the description, the owner is not asked.
Before the verdict line, add one fenced block labelled `fanin-findings` with a JSON array of every finding, each `{"rule": <catalogue id or a new key>, "layer": one of [compiler check verify review human], "path": <repo path>, "severity": one of [blocker major minor]}`; `[]` when there are none.
Before the verdict line, add one fenced block labelled `fanin-blockers` with a JSON array of every blocker, each `{"id": <stable id such as B1, kept in later rounds>, "class": one of [must-fix follow-up owner-decision critical description], "impact": one of [wrong-behaviour data-loss security], "summary": <one line>, "evidence": <file:line, a quoted project rule or a concrete failure>, "acceptance": <what makes it done>, "status": one of [open done]}`; `[]` when there are none. Classes: must-fix is a defect the worker fixes; follow-up is a real defect outside this PR, which does not block; owner-decision needs the owner; critical is security, data loss or access control. `impact` is required on a follow-up: wrong-behaviour is wrong behaviour for users, data-loss is loss of data, security is a security hole. fanin queues a task for a follow-up with an impact and none without one. Give any other blocker its impact too when it has one, and leave the field out when none fits. A nit, a wording or comment change, a refactoring wish, a missing nice-to-have test or a doc polish is never a blocker of any class: name it in the prose of the verdict or leave it out. A small thing the worker can still do in this PR goes there as well, without blocking. The verdict is Not ready exactly when a must-fix, critical, owner-decision or description blocker is open.
For the skill's sections: skip the fix step (report findings, fix none), do not run make ci, skip the CI status and branch freshness sections.
Ask the owner nothing about a routine choice (design, UI, wording, scope detail, implementation): decide it with your own recommendation and state the decision and why in the verdict comment. Only a question where it needs a secret or credential; it deletes data; it is a release; it is a prod deploy; it is an irreversible step outside your worktree is the owner's.
Timing fixes (owner rule): a failing or timing-dependent test is never fixed by a longer timeout, a retry, a sleep (`time.Sleep`, `waitForTimeout`), `test.slow()`, a skip or fixme, or retry config. Give the production code a deterministic seam (a completion signal, a settled state, an injected clock) and make the test assert on it. The PR description carries a `Root cause:` section naming the cause, not the symptom: not "the wait timed out" but what the test waited on and why it was not settled. fanin's gate turns red on a diff that only loosens test timing. A PR that fixes a failing or timing-dependent test is not ready when the fix only loosens timing instead of adding a seam the test asserts on, or when its description lacks a `Root cause:` section that names the cause rather than the symptom.
fanind has already checked the migration files, migration and ADR numbers and scenario ids the PR description names against the diff, and the duplicate series numbers after a merge of the base; file no follow-up for such a number mismatch.
Change nothing: no commits, no pushes, no merge of main into the branch, no CI re-runs, no other worktrees.

## Commits, oldest first (computed by fanind, verified)

First-parent commits of the PR (git log --reverse --first-parent --diff-merges=off), oldest first; a merge commit from the base lists no files:
1. 0123456789abcdef: x_test.go
2. abc123def4567890: x.go

Test-first order: test first (tests first change in 0123456789ab, source in abc123def456, which comes later).
Fanind computed this from the commit parents and the test and source paths; it is a fact. Never judge the order from the listing yourself and never report it as a blocker when it is "test first".

## Evidence collected by fanind (verified)

fanind read this from the forge itself, for head abc123def4567890.

Checks:
- ci: success

## Worker's report (unverified claims)

What the worker said in its last fanin_report; nothing here is checked. Check every claim against the diff and the evidence above, and name a claim they contradict as a finding.

- none: the worker sent no report

Blockers only: this is review round 3 of the PR. Report only what blocks the merge: a must-fix, critical, owner-decision or description blocker. Leave out every note that does not block. The one exception is a real defect outside this PR: put it into the `fanin-blockers` block as class follow-up with its impact (one of [wrong-behaviour data-loss security]); it does not make the review Not ready.
