# Review spec

`internal/review` runs a project's review skill headless on a PR head and posts its verdict as the commit status
`fanin/review` (`gate.ReviewContext`) on that head (concept D5). Branch protection requires the status like CI;
the gate reads it ([`gate.md`](gate.md)). An unreadable review is an error, never a verdict. The scheduler
starts the run once every check of a head is green and the head has no status ([`sched-gate.md`](sched-gate.md), Review run).

## Settings

| Key | Default | Use |
|---|---|---|
| `review_skill` | `/pr-review` | skill or command the run starts with, followed by the PR number |
| `review_model` | `sonnet` | model of the headless run |
| `review_timeout` | `30m` | longest run (OC-3); past it the run is killed and `headless.ErrTimeout` returned |
| `review_skip_paths` | none | project file only: patterns of low-risk paths whose PRs get no run (OC-17) |

The defaults come from the config schema; `review.Config` without a skill, a model or a positive timeout is
`runtime.ErrInvalidSpec` before anything runs. The run is a headless `claude -p` (`internal/runtime/headless`);
the opencode review of OC-4 is `review.Opencode` (see below).

`review_kind` (default `claude`) picks who reviews an opencode PR (OC-11). `claude` gives it the run below, like
any other PR, once CI is green: `review_model: opus` gives an Opus review. `opencode` gives it `review.Opencode`
right after the push, with `review_model` as the opencode model and `review_timeout` as its limit. A Claude worker's
PR always gets the run below.

Only GitHub projects are reviewed for now: the skill posts its comment with `gh`, and fanin reads it back through
`forge.Comments`, which the Gitea client does not have.

## The run (SCENARIOS OC-3)

1. Read the PR. It must be open (`forge.ErrNotOpen`), its head a hex SHA and its head and base branch names git cannot
   read as a flag; otherwise `review.ErrUnreadable` and git never runs. The head must be the one the gate read
   (`Request.Head`, OC-13); otherwise `review.ErrNotSettled` and git never runs. The run waits for no check
   (OC-40): when it starts against CI is the scheduler's order, `gate.review_parallel` (in parallel by default,
   after green CI with `false`). A failed check that lands meanwhile stays evidence (OC-9).
2. With `review_skip_paths` set, read the PR's files (`forge.Files`); when every file matches, post the skip
   below and stop. Then read the PR's comments as the baseline.
3. `git -C <dir> fetch -q origin <base> <branch>`, then check for a base merge (see below); a carried review ends here.
   Otherwise check for an incremental review or a review of the new part (see below), then
   `git -C <dir> worktree add -q --detach <dir>/.claude/worktrees/fanin-review-<n> <head sha>` with
   `GIT_LFS_SKIP_SMUDGE=1`. A directory already at that path is a restart's leftover: before registering its own worktree the review
   releases a registered one through the reaper's removal function (`Events.RemoveResource`, `sched.Remover`;
   OC-38). A directory nothing registered stops the add with an error naming `git worktree remove --force`. The first
   reaper pass after fanind's start removes every other registered leftover (SW-15). All git goes through
   `runtime.Runner`.
   Once the evidence is collected, the worktree gets the merge base's
   [instruction files](#instructions-come-from-the-base-scenarios-oc-76-to-oc-79).
4. Run `claude -p` in the worktree with the prompt `<skill> <n>` plus fanin's rules: review only, the head SHA, the
   comment contract, change nothing, and skip the skill's fix step, `make ci`, CI status and branch freshness
   sections. It names the timing rule (`prompt.TimingRule` and `review.TimingNotReady`, QL-40): a fix of a failing
   test that only loosens timing, or whose description lacks a `Root cause:` section naming the cause, is not ready
   (kind `weakened-guard`). It carries the [blocking rule](#the-blocking-rule-scenarios-oc-73). The tools are read-only (`Read`, `Grep`, `Glob`, `git diff/log/show/status`,
   `gh pr view/diff/checks`) plus `gh pr comment`.
5. Read the comments again. The one comment that is new or changed against the baseline and is
   [the run's own](#whose-comment-is-the-review-scenarios-oc-82-to-oc-84) is the review. None
   gets one retry with the correction note `you posted no review comment` (OC-14); none again is
   `review.ErrNoComment`. The retry shares `review.MaxTries` with the verdict retry below. Such an error, or
   `review.ErrUnreadable`, ends the call only while no not ready answer stands (OC-85).
6. Parse the verdict and post `fanin/review` on the head SHA the worktree had: `success` with `ready: verdict of the review run's own answer`, or
   `failure` with `not ready: see the review comment`. The target URL is the comment.
7. Remove the worktree with `git worktree remove --force`, also on error and on a cancelled context.
8. Record the summed token usage as a `token_usage` event with counts only, never the review's text.

`Result.Text` is the canonical review on one line, cut to 1500 characters. On any error nothing is posted: the
head keeps no review and the gate stays RED `no review for head <sha>`. A push after the review moves the head,
and the new head has no status until it is reviewed again or carries the review of a base merge (D5).

A run that returns leaves its verdict in `<run dir>/review-<head>.json`, written atomically by the scheduler before
the loop applies it; the review lease names the file. A fanind stop between the two applies that verdict once at the
next start. A stop that cut the run off leaves no file: the reaper removes the worktree with the
leftover code of step 3 and the review runs again on the same head. An unreadable or foreign file is never a
verdict; the review runs again (SCENARIOS RP-21 to RP-23, `sched-restart.md` Activity leases).

## Whose comment is the review (SCENARIOS OC-82 to OC-84)

Anyone who can comment on a PR can write a text that looks like a review, and workers post with the same login as the
review run. So a comment is the verdict only when all of these hold (`internal/review/marker.go`):

- **Login:** its author is the login the review run posts as. fanind asks `gh api user` for it without a forge token,
  as the run itself has none. An unreadable login is an error before the run.
- **No app:** no app posted it, also not in the name of that login (`performed_via_github_app`, a `Bot` account).
- **Marker:** it carries the marker line `<!-- fanin-review-run: <random> -->`. Each try gets a new random marker, only
  in its prompt. The marker appears in no log and no error text, and fanind strips it before it reads the comment.
- **One only:** exactly one comment carries it. The marker is public once the reviewer has posted, so a second one may
  be a copy: that is no verdict, but one retry with a new marker, then the call fails. The standing
  blockers of all these comments count as the first answer.

Every comment of another login or of an app is ignored.

**An unmarked comment of the review login can only hold the PR back.** The reviewer may forget the marker line, and its
"not ready" must not get lost. So a comment of that login that is new or edited during a try and lacks the marker is
never the verdict, but its standing blockers count as part of the first answer, and so does a `Not ready` that names none
(`holdUnmarked` in `internal/review/retry.go`). [The correction retry can only add](#the-blocking-rule-scenarios-oc-73)
to them: the retry prompt names them, a marked `Ready` of this or the next try is unreadable while one stands, and fanind
logs each such comment (`review.UnmarkedHeld`). With the
review header, an unmarked comment is not ready unless it reads as `Ready` (`readUnmarked`): no verdict, an unknown one
such as "blocked", or a `fanin-*` block that never closes all hold, as unknown never means ready. Without the
header it holds only when an unquoted line gives `Not ready` under `Verdict` or `Merge readiness`. With or without the
header, a `fanin-blockers` block that cannot be read holds too, as it may list an open blocker. Any other comment
without a blocker block holds nothing.
Its other blockers, a `follow-up` or a `done` one, are dropped. A standing one counts as `in_fix_diff`, so a later round
does not turn it into a follow-up task; only an arbiter ruling can. The same holds for the blockers of several comments
that all carry the marker, as any of them may be a copy. Cost: whoever has the review's login can block a PR's review run this way, never pass it.

**A block that never closes gives no `Ready`** (`Parse`, for every review, opencode's too). What follows its first line
may be data or prose, so a `Ready` in such a comment does not count, inside the block or before it. A `Not ready`
does, wherever it stands; without one the comment is unreadable. A header before the block, also one that follows text on
its line, goes before a header inside it, so a repeated header hides no verdict above it.

Limit: whoever has the review's login can still edit the reviewer's comment between its post and the end of the run, or
delete it and post a copy with the marker and another verdict.

**A not ready answer outlives a failed call** (OC-85, `internal/review/hold.go`). No retry on a head may turn a not ready
into a ready one, so what stands at the end of a call does not depend on whether the call worked:

- When the call ends in an error (no marked comment, an unreadable one, several, a timeout, a quota notice) while a not
  ready answer or an open blocker stands, fanind posts `fanin/review` `failure` and returns a not ready review instead of
  the error. Its blockers are the standing ones, each `in_fix_diff`. A not ready without a readable open blocker, marked or
  not, becomes a must-fix blocker whose evidence is the comment's link. The kept text lists these blockers. The cause is
  logged (`review.HeldPosted`).
- Each of these blockers gets an ID of its own, `fanind-held-<hash>-<n>`; the hash covers the head, the comment's link and
  the blockers, and the summary names the reviewer's ID. For a not ready without a readable open blocker it also covers the
  comment's text, so an edit to another objection on the same head gives another ID. An ID the ledger holds as accepted,
  done or a follow-up is never given again, not even to the same text (`freeID` takes the next hash): the ledger never
  reopens an accepted ID, so a reused one would pass a new objection. Cost: the owner accepts a repeated objection again.
  A blocker keeps its ID only when the ledger blocker of that ID takes its place without settling or weakening it
  (`keeps`): it stands there, or it is done there and opens again (an open follow-up of the comment first takes its
  ledger class, `reopened`), and its ledger class is no weaker than the blocker's. The ledger takes only the status of a
  known blocker, never its class. So one that is accepted or a follow-up there, or weaker there (an owner-decision
  ledger blocker named must-fix, a must-fix one named critical), gets a `fanind-held-` ID.
- A finished review needs the same for what it takes from a comment that may not be the run's own: without the marker,
  remembered from an earlier call, or one of several with the marker (`coveredIDs`). A standing blocker of it whose ID the
  ledger knows gets the ID a held review gives it, a `fanind-held-` one where the ledger would settle or weaken it; the
  retry prompt names it. One that is new to the ledger keeps its ID, as nothing covers it. One the ledger holds as done
  in no weaker class keeps it too and is open again, also when the comment lists it as a follow-up (`reopened`).
- A finished not ready review also keeps an answer that was not ready and named no readable open blocker: it gets the
  must-fix blocker a held review gives it (`noBlockerNamed`). Else an acceptance of the other blockers would pass it.
  Cost: when the retry already lists the findings of that answer, the next review has one blocker more to set `done`.
- Such a held review did not finish, so nothing builds on it. The kept text carries `held`, and the ledger takes the
  blockers without counting a round, a stall or the cap. The next review covers the whole PR (`Texts.unfinished`): no
  incremental note, no diff to look at, no late-finding rule, its blockers count as `in_fix_diff`, and the delta note
  says so (`review.UnfinishedNote`). This is also the rule when the kept review is unreadable or of a head other than
  `Since`, which holds for every whole review after a skipped or carried `Since`: it builds on no finished review. Only
  a review of the new part (OC-86) builds on the newest review up to `Since` that ran, as a carried base merge keeps no
  text. Cost: one full review more.
- The call may fail before that: the first run times out after its comment, a comment read or the status post fails, a push
  cancels the review, or fanind stops. So each head has a memory in `state/reviews/<project>/<pr>.<head>.start.json`: the
  comments the first call on it started from, and each comment that holds the head back, written as soon as it is read. An
  edit or a deletion of the comment after that changes nothing. A later call on that head holds them all as unmarked ones,
  with every comment new or edited since the start, and its first prompt names the blockers. A memory that cannot be read
  or written is an error that names it.
- A posted verdict removes the file of its head: the blockers are in the ledger then, and a later review of the same head,
  such as one after an edit of the PR text, must set each `done` or `open`. A review of another head leaves it alone, so a
  force-push back finds it. The file of a head that never got a verdict stays; it is small and nothing else reads it.

**No review is read back from the PR.** When a run gives its verdict, fanind keeps the comment's text, without the marker, in
`state/reviews/<project>/<pr>.json` next to the store (`review.Texts`), replacing that of the round before, and only
then posts the status; a text it cannot write is an error and posts nothing. For fanind's own blocker (OC-52) it keeps
the text of that comment, for an opencode review the sandbox's answer. The worker's nudge and the incremental review
read this file only. A PR without one is nudged with the gate's reasons and the blocker checklist, and reviewed in full.

**Reviews from before this rule** (OC-84). A ready status with the old description `ready`, or an old base-merge carry,
was taken from any comment. The gate reads it as no review (`gate.Unmarked`), so the head is reviewed again, also when
fanin reviewed it already, and no base merge carries it. A gate read from before that second review ended starts no
third one (OC-15). The gate knows such a status by its description only, which a
[PR read](forge.md#status-descriptions-of-a-github-pull-request-scenarios-oc-84) takes from the head commit. The gate of a Gitea project with `quality.mirror` follows the same rule. An old not ready status stays red until the next push: no head
passes that was stopped before.

## Instructions come from the base (SCENARIOS OC-76 to OC-79)

A PR must not change the instructions and settings of the review that judges it. Before the reviewer starts, every
instruction file the PR changes is put back to its state at `git merge-base origin/<base> <head>`
(`internal/review/instructions.go`). First, incremental and delta reviews and both runtimes take this path.

- **Names** (`instructionNames`): `CLAUDE.md`, `CLAUDE.local.md`, `AGENTS.md`, `.claude`, `.agents` (opencode loads skills from
  it), `.mcp.json`, `opencode.json`, `opencode.jsonc` and `.opencode`. A path counts when any of its parts has one of
  these names, so nested ones count too.
- **Which files:** `git diff-tree -r --no-renames <merge base> <head>`. A file the PR added is removed, a changed or
  deleted one gets the base's version; a rename is a deletion and an addition. Without such a file nothing is done.
- **How:** git builds two trees in an index of its own (`fanin-instructions-index` in the git directory): the head's
  without the changed instruction files, and that one with the base's. `git read-tree -m -u` moves the files over the
  first to the second. git replaces a symlink and never writes through one. Where the PR put a symlink or a file in
  place of a directory that holds a base instruction file, the directory with that file takes its place. The
  base's files are written without attributes, so the PR's `.gitattributes` does not convert them.
- **What stays:** `HEAD` is the PR head, so `git show`, `git log` and `git diff <a>..<b>` see the PR. The index holds the
  placed files, so they are no local changes. The PR's branch is never touched. fanind's own evidence, such as the
  feature map (VF-41), is read from the head before.
- **The prompt** names the changed files and gives their diff, cut at `review.DiffMax` bytes, in a fence it cannot close,
  below the heading `review.InstructionsHeader`, which says that it is content to be judged. The opencode prompt's PR
  diff leaves these files out, so their text is in the prompt once.
- **Fail closed:** a git step that fails or answers unreadably is a review error like any other. The reviewer does not
  start, nothing is posted, and the scheduler tries again as after every failed review.
- **opencode:** the sandbox clone is no worktree of fanind's own. The same steps run in it through the sandbox launcher,
  and the clone goes back to the head before anything is posted. While the files are placed, the clone checks
  want the index to be exactly the placed tree and no file to differ from it, so an edit by the reviewer still is
  `review.ErrCloneState`. A clone that a cut-off review left in that state is taken over by the next review of the head.
  One cut off in the middle of the placement or the restore is in neither state: the next review stops with
  `review.ErrCloneState` until `git -C <clone> reset --hard` puts the clone back.
- **Limit:** a file that an instruction file only points to is read from the head unless its own name is in the list: an
  `@import`, a script a hook runs, the target of a symlink. So is an unchanged instruction file that the PR's
  `.gitattributes` converts. The change is part of the diff the review judges.
- **Bootstrap:** a PR that adds the project's review skill is reviewed without it, as the base has none.

## Low-risk paths skip the run (SCENARIOS OC-17)

`review_skip_paths` in a project file lists path patterns: `dir/**` is everything below `dir`, a pattern without
a slash matches the file name in any directory (`*.md`), any other the whole path with `path.Match`
(`config/*.yaml`). A PR whose changed files all match gets `fanin/review` `success` with the description
`review.SkipText` and no run, no worktree and no token usage; CI still gates it. A PR with one other file, or
without files, gets a run. Unreadable files are an error and post nothing; a pattern `path.Match` cannot read is
`runtime.ErrInvalidSpec` before anything runs.

## The blocking rule (SCENARIOS OC-73)

`prompt.BlockingRule` is the one wording of what makes a review not ready. It lists the blocking kinds and calls
everything else minor. The review prompt, the opencode prompt, the arbiter's prompt and the correction note carry
the const; `shared/claude/pr-review.base.md` repeats it word for word, held by a test. Other documents point here.

- **Kinds.** Each kind is a `model.BlockerImpact` (`model.AllBlockingImpacts`, `Blocks()`). An open `must-fix`,
  `critical` or `description` blocker names one as its `impact`. One without a kind, or with an unknown one, makes the
  comment unreadable: one retry asks for the kind, then fanind posts not ready with the blocker as it is
  ([a not ready answer outlives a failed call](#whose-comment-is-the-review-scenarios-oc-82-to-oc-84)). It never turns such
  a review into a ready one.
- **The correction retry can only add.** Whatever made the first answer unreadable, its blockers are the base of the
  result (`firstAnswer.merge` in `internal/review/retry.go`), also when it was unreadable for lack of
  [the run's marker](#whose-comment-is-the-review-scenarios-oc-82-to-oc-84). Nothing makes an open one minor, `done`, a `follow-up` or
  absent. If it still has no kind, fanind posts not ready with it; a reviewer who thinks the finding is minor
  says so in the next full review, on a new head.
- **Never weaker than either answer.** A blocker both answers list is merged field by field (`strongest`), and each
  field takes the stronger value:
  - `status`: `open` wins over `done`.
  - `class`: `critical`, `must-fix`, `description`, `owner-decision`, `follow-up`, from strong to weak: what only a fix
    settles wins over what an edit of the PR text or the owner's word settles. So a blocker one answer calls
    `must-fix` and the other `owner-decision` goes to the worker, not to the owner.
  - `impact`: a kind that also queues a task wins over one that only blocks, and that over a missing or unknown one.
  - `in_fix_diff` and `rule_quote`: set in either answer is set, so a late blocker is not demoted.

  Between equally strong values, and for `summary`, `evidence` and `acceptance`, the first answer counts; the second
  counts when only there the blocker is open or makes the review not ready. A property test compares every field of
  `model.Blocker` and fails for a new field without a comparison.
- **What the retry adds.** A blocker only the second answer lists joins the result and needs a kind like any other. One
  that is open in either answer is open, also when the first set a ledger blocker `done`. A ready verdict with an open
  blocker in the result is unreadable. The open blockers of the first answer are logged, and so are those the second
  left out or closed; the correction note gives each and says all this.
- **A first answer without a readable open blocker** has none to build on: its block is missing, does not parse, or lists
  only follow-ups and done ones. When that answer was not ready, or its block does not parse and it has no readable
  verdict, a ready retry is unreadable; a not ready retry is read as it stands.
- **Exempt from the kind:** an `owner-decision` blocker, a blocker the stored ledger already knows (it may predate the
  kinds), a `done` one, and `fanind-decision-spec`, a requirement fanind checks itself (OC-52).
- **Minor findings** stand in the comment. They never block and never queue a task. The review nudge asks the worker to
  fix every blocker and, in the same round, the minor findings the comment names; without a blocker there is no round
  and they are dropped.
- **Late findings.** From round 2 on a new blocker that is not in the fix diff, not critical and quotes no project rule
  becomes a follow-up (`ledger.Apply`), whatever its kind. Only the kinds `wrong-behaviour`, `data-loss` and
  `security` queue a task (`model.AllBlockerImpacts`). So such a late `weakened-guard`, `untested-behaviour` or
  `wrong-user-docs` finding neither blocks nor queues a task; it stays in the ledger as a follow-up.
- **opencode reviews** return no `fanin-blockers` block. There the kinds are prompt text only: fanind reads the verdict
  and checks no kind, and the correction retry has no blockers to build on.
- **Precedence.** `prompt.BlockingRuleWins` follows the rule in the review prompts: a project's own review skill,
  `CLAUDE.md` or guideline that blocks on more loses. The project's repo is not changed.
- **Unchanged:** the gate's own checks (CI, a review of the current head, the guard check, scope, the owner's go) and
  the push guard's test-first check. The rule only says what a reviewer counts as blocking.

## A fix push is reviewed on its diff (SCENARIOS OC-16)

`Request.Since` is the head fanin reviewed last on the task. The new head gets an incremental review when all of
these hold, else a review of the whole PR:

1. `Since` is a hex SHA other than the head, and its newest `fanin/review` (`forge.CommitChecks`) is a failure.
2. The review text fanind keeps for the PR is one of `Since` and `Not ready`.
3. `git merge-base --is-ancestor <since> <head>` exits 0 (exit 1 is a full review).
4. Every file of `git diff --name-only <since> <head>` is named in that text as a whole path: `internal/x.go`
   names `internal/x.go`, not `x.go`.

The prompt then adds a note: review only `git diff <since>..<head>`, check that each earlier blocking finding is
fixed and that the fix adds none (an unfixed minor finding does not block), with the earlier comment cut to `review.EarlierLimit` characters. The verdict is
posted as for any run; `Result.Since` names the earlier head. Any other git exit or an unreadable status is an
error and posts nothing.

A run that misses one of the conditions above but keeps a delta note with an open ledger blocker (OC-24) is told to
review only `git diff <since>..<head>`, not the whole PR. One condition (`diffOnly`) sets that sentence and the record:
such a run is recorded as `fix_diff` with `Result.Since` the earlier head, never as `whole`, so it counts toward
`review.NewPartRun` and is no baseline of a later new part (OC-87, OC-88). After a held or unreadable kept text, or
without an open ledger blocker, the run reads the whole PR and is recorded as `whole`.

## After a ready review only the new part is reviewed (SCENARIOS OC-86 to OC-88, ADR-0041)

A push after a ready review gets a run that reads what is new since that head, not the whole PR
([ADR-0041](../adr/0041-review-the-new-part-after-a-ready-review.md)). It applies when `Request.Since` is a hex SHA
other than the head and its newest `fanin/review` is a success; a head that only merges the base is carried before
(ADR-0002) and a not-ready `Since` takes the fix-diff path above. The note under the heading `review.NewPartHeader`
carries the earlier review's text as fanind kept it from that run (cut to `review.EarlierLimit`) and the new part, cut at `review.DiffMax` bytes in a
fence it cannot close.

- **The new part** is the task's own commits since `Since`, read with `git log -p --first-parent --diff-merges=off
  --no-renames --reverse <since>..<head>`. Every merge of the base between them must be clean (item 8), so it adds
  nothing to read.
- **What the run is told:** judge the new part with the same blocking rule and the same ledger (the delta note of the
  ledger is added as for any run, with the late-finding rule, but without its "diff since the last review" sentence, as
  the note names what to read), open any file it touches or that calls it, check that it does not break what the
  earlier review relied on, and give a verdict that covers the PR at this head. The gate is unchanged: every head still
  needs its own `fanin/review`.
- **One rule:** the new part is read only when everything it builds on is recorded and proven; anything missing or
  unproven reads the whole PR. What it builds on is the chain from the newest whole review up to `Since` (`historyWhy`):
  the reviews that ran, fix diffs and new parts included, and the carried base merges among them. A carry read no PR,
  so it sets no decisions baseline and does not count toward the third review, but its merge took base commits as
  base content: it records the merged base commit as its merge base (`Result.MergeBase`) and its base branch, and
  both are checked like those of a review that ran. A carry must stand on the head of the review or carry just before
  it (`PastReview.Earlier`, the `earlier_head` attr): a carry of an older ready head, after the branch was reset to
  it, reads the whole PR (`review.FallbackRewritten`; without a recorded earlier head `review.FallbackNoRecord`), as
  that head's base, merge base, decisions and count were never compared. Skipped reviews are left out.
- **The whole PR is read instead** (`Result.Fallback`, one of the `review.Fallback*` constants) when:
  1. no finished ready review is kept (OC-83) of the head of the newest review up to `Since` that ran: `Since` itself,
     or after a carried base merge the ready head it carried, as a carry keeps no text. The kept text is not ready (an
     owner's acceptance, OC-50), of another head, held (OC-85), unreadable or missing;
  2. a skipped head (`review_skip_paths`, OC-17) lies after the newest review up to `Since` that ran, up to `Since`
     (`review.FallbackSkipped`): unlike a carry it has content of its own that no review read; or a review of the
     chain recorded a base branch other than the PR's, or none (`review.FallbackBase`, the `review_result` attr
     `base_branch`): a retarget makes the old base's commits PR content;
  3. the history has no whole review up to `Since`, or a review of the chain has no decisions key recorded
     (`review.FallbackNoRecord`), saw a base branch other than the PR's (2 above), or saw other `## Decisions (self)`
     items than the PR body has now (`review.DecisionsKey`: the normalized items, sorted, hashed). Every review of the
     chain is compared, so a fix diff or carry after a retarget or a decisions change launders neither. A carried or
     skipped review read no body, so the key it records is no baseline: decisions added before a carried base merge
     still read the whole PR;
  4. a review of the chain has no merge base recorded, or its merge base is no longer an ancestor of `origin/<base>`
     (`git merge-base --is-ancestor <merge base> origin/<base>`, `review.FallbackMergeBase`, the `review_result` attr
     `merge_base`): the base was rewritten under the same name, so commits that were base content when that review
     ran, or when a carried base merge took them in, are PR content nobody read;
  5. `review.NewPartRun` (2) reviews that ran already follow the newest whole review: every third review is whole. A
     fix diff, also a delta review told to read only the diff since a not-ready head, counts like a new part and does
     not reset the count; carried and skipped reviews read nothing and
     neither count nor break it;
  6. `git merge-base --is-ancestor <since> <head>`, or `git merge-base --is-ancestor <whole> <since>` for the head
     `<whole>` of the newest whole review, exits 1: the branch was rewritten;
  7. `git rev-list --first-parent --parents <whole>..<head>` is no chain of commits and two-way merges from the head
     down to `<whole>` that passes `Since`, or a merge's second parent is not an ancestor of `origin/<base>` (a merge
     of another branch). The merges are checked from the newest whole review, not only since `Since`: a fix diff or
     a carry between them read no merge's content as PR content either;
  8. a merge X from `<whole>` to the head, with PR side P (first parent) and base side B (second parent), is not
     clean. It is read from trees and blob ids only (`git diff-tree --no-renames --ignore-submodules=none -r -z`,
     a rename counts with both names), so no setting, attribute or merge driver of the clone counts:
     a. `git merge-base --all P B` names more than one merge base M (`review.FallbackMergeBases`);
     b. a path changed in both M..P and M..B (`review.FallbackConflict`), wherever in the file: a file such as
        `docs/dev/SCENARIOS.md` that the base and the PR both changed reads the whole PR, also when a `merge=union`
        or other driver merged it;
     c. X differs from P in anything but the paths M..B changed, each with B's mode and blob (`diff-tree P X` equals
        `diff-tree M B`, `review.FallbackMergeEdit`): a hand edit in the merge, or a path git moved, such as a base
        file added to a directory the PR renamed;
     an octopus merge is item 7 and an unreadable answer item 12;
  9. the new part (`git log --first-parent --diff-merges=off --no-renames --numstat -z`) is empty, holds a binary file
     (a `-` record: an unknown size is no zero, `review.FallbackBinary`), or touches a guarded
     path: `pathglob.ProtectedPaths` (forge, workflow, agent, build, lint and secret config), the CI guard and verify
     scripts, `quality.guard_paths`, any path below a directory named `migrations`, or a path the owner-path list
     (`gate.owner_paths_file`, read with `git show origin/<base>:<file>`) names, or that list itself;
  10. the new part has more than `review.NewPartMaxLines` (400) changed lines, or more than half
     (`review.NewPartMaxShare`) of the PR's own diff (`git diff --numstat origin/<base>...<head>`);
  11. any of these git calls fails or answers unreadably (`review.FallbackGit`, logged as `review.NewPartGitLog`). An
     unreadable forge status is still an error that posts nothing.

  Such a run is not told to read only the diff since the last review: the ledger's delta note leaves that sentence out.
  After a skipped or carried `Since` it builds on no finished review either (OC-85 above).
  Every diff and log call of the new part runs with `--no-replace-objects`, `--ignore-submodules=none`,
  `--no-textconv` and `--no-ext-diff`, so no config hides a submodule bump or rewrites a file's lines.
- **The record** (`Result.Kind`, OC-88): every result names what it read, `whole`, `fix_diff`, `new_part`, `carried`
  or `skipped` (`model.ReviewKind`), with the earlier head (`Result.Since`, or `Result.ReviewedHead` of a carry), the
  decisions key, the PR's base branch, the merge base it read the PR from (`Result.MergeBase`, the one the instruction
  step reads with `git merge-base origin/<base> <head>`; unreadable is an error) and the fallback. The scheduler stores
  them as the `review_result` attrs `review_kind`, `earlier_head`, `decisions_key`, `base_branch`, `merge_base` and
  `fallback` and in the restart file; fanind reads the task's `review_result`
  events, oldest first, as `Request.History`. The token usage row of a run names the kind in its label
  (`review of <repo>#<n> (<kind>)`), so the statistics can compare the kinds.

## A base merge carries the review (SCENARIOS OC-3, ADR-0002)

A head that only merges the base into a ready head needs no run of its own. All checks run in `<dir>`:

1. `git rev-list --parents -n 1 <head>`: exactly two parents, else a run. An answer that does not start with the
   head is `review.ErrUnreadable`.
2. The newest `fanin/review` on the first parent (`forge.CommitChecks`) is a success and not `gate.Unmarked`, else a run.
3. `git fetch -q origin <base>`, then `git merge-base --is-ancestor <second parent> origin/<base>`: exit 1 is a
   run.
4. `git merge-tree --write-tree <first> <second>`: exit 1 (conflicts) is a run; the tree it prints must equal
   `git rev-parse <head>^{tree}`, else the merge carries changes of its own and gets a run.

Then fanin posts `fanin/review` `success` on the head with the description
`ready: only merges the base into head <12-char sha>, whose own review run was ready` and no target URL. `Result.ReviewedHead` names
the first parent; no token usage is recorded. Any other git exit or an unreadable forge answer is an error and
posts nothing, as for a run.

## Evidence and claims (SCENARIOS OC-9)

The prompt keeps what fanind read itself apart from what the worker says:

- **Evidence collected by fanind (verified)**: every check on the head from `forge.PR` except `fanin/review`,
  with its state; one that fanind's own CI cancel left reads as pending
  ([gate](gate.md#ci-fanind-stopped-scenarios-gh-121-to-gh-124)). When a check failed or was cancelled, the failed-step logs of the head's CI runs
  (`forge.CILogs`, `gh run view <id> --log-failed`): at most `review.MaxLogs` runs, each cut to its last
  `review.LogMax` bytes on a character boundary. Then the render files (below). Then, only for a project with
  `verify_run`, the **feature map upkeep** list (VF-41): `featuremap.TouchedWithoutUpdate` over the PR's files and the
  skill's `features/*.md` on the head, so the features whose `paths` changed while no feature file of the skill did.
  fanind computes it, not the model. The prompt tells the review to name those features as a minor
  finding (OC-73) unless the change is clearly internal. No list is added when it is empty; a project without `verify_run` gets the
  prompt as before (VF-42).
- **Commits, oldest first** (OC-60): first,
  `git log --reverse --first-parent --diff-merges=off --name-only origin/<base>..<head>`, so the PR's own commits in
  parent-chain order (a merge from the base lists no files and hides the base's commits), each with
  its files (at most 100 commits and 30 files each in the prompt). fanind computes the **test-first order** itself
  from all of them: the first commit that changes a source file against the first that changes a test file (`_test.go`,
  `*.test.*`, `*.spec.*`, a name starting with `test_` or `test-` or ending in `_test` or `-test` before its extension
  (so shell test scripts such as `scripts/test-x.sh` count, OC-61), `*.bats`, and anything below `testdata/`, `test/`,
  `tests/`, `fixtures/`, `__tests__/` or `e2e/`;
  Markdown, `docs/`, `vendor/`, lock and sum files count as neither; every other path is source). `test first` needs the
  first test commit strictly before the first source commit; a test and source in the same commit, source first, or
  source without any test commit is `broken`; no source change is `not applicable`. The prompt states the result as a
  fact the reviewer may not overrule: no blocker against `test first`, a minor finding for `broken` unless a waiver
  covers it (OC-73). One function, `review.TestFirst`, computes the fact for the review and for `fanin_verify`'s check before the
  push (VF-63), so the two never disagree. The paths are built in, not per project (decision of task fanin-831; task fanin-1043 widened the names
  instead of adding a per-project glob key, since no repo declares one). Every review computes the order afresh from the
  head it reviews, so its reason names only commits of that head (OC-61). A test-only
  helper package is test code too (OC-70): a `.go` file the paths class as source counts as test for a commit when its
  package or directory name ends in `test` or `testutil`, a `_test.go` file of another directory imports it at that
  commit, and no non-test Go file imports it at that commit or at the PR head (import path from the nearest `go.mod`;
  `testdata/` is test by its path already). A package no test imports, or production code imports, stays source.
  fanind reads this with `git grep` on the commit, only when the path verdict is `broken`; an unreadable import graph
  keeps that verdict and is logged. A change of comments only is no source change (OC-71): a source file of a commit
  counts as neither when its diff in that commit (`git show --first-parent --unified=0 <sha> -- <file>`) has added or
  removed lines and each is blank or a whole-line comment: `//` for `.go`, `.ts`, `.tsx`, `.js`, `.jsx`, `.mjs` and
  `.cjs`, `#` for `.sh`, `.py`, `.yaml`, `.yml` and `.toml`. Each line is judged on its own. Code with a trailing
  comment, block comments, docstrings and every other extension stay source, and so do an added, deleted, renamed or
  binary file and a mode change. A directive is code: a comment whose text starts, in any case, with `go:`, `+build`,
  `nolint`, `eslint`, `@ts-`, `prettier-`, `shellcheck`, `noqa`, `type:`, `!`, `fanin`, `exempt`, `istanbul`, `v8`,
  `c8` or `biome`. Test files count as before. fanind reads diffs only when the order is `broken` after the helper
  packages, commit by commit up to the first source file with a real change; a diff it cannot read is an error and
  posts nothing. **Test-First trailer** (OC-74, OC-75, OC-81): a `broken` order becomes `exempt` (the fact passes) only when
  fanind proves the line `Test-First: none (pure move)` in column 0 of the message of a first-parent non-merge commit
  of the PR (`git log --reverse --first-parent --no-merges origin/<base>..<head>`, read only for a broken order). The
  proof is part of `review.TestFirst`, so `fanin_verify`'s check before the push (VF-63) passes the same exempt order. An
  indented line is no trailer, and the PR body does not count. `pure move` is the only reason, in lower case; when
  several commits carry a trailer, the oldest `pure move` one is proved. Any other reason (`config only` too) stays
  `broken` with `reason "<text>" is not accepted; use pure move, or commit the failing test first`, and a line not of
  the form `none (<reason>)` with `the trailer "Test-First: ..." is not accepted`. The proof reads only git: the merge
  base (`git merge-base`), the diff of the head against it (`git diff --find-renames --unified=0` with the options that
  pin every `diff.*` key of the git config: no external diff, textconv, prefix, algorithm, relative path, submodule
  format or inter-hunk context, so a config key never changes what is read; a hunk line that is no change, such as a
  context line, is refused) and the touched
  `.go` files at both revisions (`git cat-file`); a failed read is an error and posts nothing. It is one closed list,
  checked in full before it answers proved; anything else, and anything the parser cannot decide, is refused:
  - Every changed source file is a `.go` file and no test: a test file that changes in any way, a renamed one too,
    fails with `test file <file> changes`, any other source file with `<file> changes, and a pure move changes Go
    files only` (`package.json`, `.github/actions/*/action.yml`, a migration). Files that are no source (docs) do
    not count. A file git quotes fails (`a file with a path git quotes changes`), and so does a mode or binary
    change, a new or deleted file whose mode is not `100644` or `100755` (a symlink, a gitlink) included. Every git
    read of the proof runs with `--no-replace-objects`, so a local replace ref of a blob, tree or commit changes
    nothing it reads.
  - All changed `.go` files lie in one directory (`the move spans more than one directory: ...`) and declare the same
    package at both revisions (`<file> declares package t, not x`). A rename goes to the same directory (`<old> is
    renamed to <new>, another directory`) and keeps the build of its name: the `_GOOS`/`_GOARCH` suffix and the
    `_`, `.` and `testdata` rules of `go/build` (`... which changes its build`); a rename to `_test.go` is a test.
  - Every touched `.go` file, at the merge base and at the head, parses, an added one without changed lines and an
    empty one included (`<file> does not parse`; `go/parser`, positions read physically with
    `PositionFor(pos, false)`), and holds no directive (`//go:`, `//line`, `/*line`, `//export`, `+build`: `<file>
    holds the directive "..."`), no cgo preamble (`<file> imports "C", whose preamble is code`) and no `func init`
    (`<file> holds func init`). A renamed file holds no package var and no blank or dot import.
  - Each changed line is a blank line between declarations, an import line, the package clause of a file that only
    one side has, or a line of a whole func, method, type or const declaration with its doc comment. A changed
    package clause of a kept file (`package main` to `package t`), a changed package var (added, removed, moved or
    changed), a changed comment outside those declarations, a blank or dot import that is added, removed or moved,
    and a line two units share each fail and name the file.
  - A declaration that is changed at all is changed whole, blank lines included (`<file> changes part of "<first
    line>"`), and the removed declarations equal the added ones byte for byte, per build suffix (`<file> removes
    "<first line>", which is not added byte for byte in a file of the same build`, or `adds ...`). An identifier
    rename, a changed signature, one extra line or a changed raw string fails.
  - An import moves only with its code: a kept file that removes an import and adds another fails (`<file> replaces
    the import "crypto/rand" by "example.com/m/weak"`); the declarations a package gains come out of one file (`<dir>
    moves declarations out of more than one file: ...`); and every file that gains a declaration or an import holds
    at the head only imports, alias and path, that this source file imported at the merge base (`<file> imports
    "os", which no file its code moves from imports`).
  - An import changes only when a declaration moves (`<file> changes imports while no declaration moves`), and never
    when its name is a Go built-in (`<file> changes the import "m/error", whose name error is a Go built-in`; the name
    is the alias, or the path's last element, also without a `/vN`, `.vN` or `go-` part).
  - The path need not show the declared package name (package `error` in `m/errs`), so a file that changes an import
    may hold no selector on a Go built-in at either revision, in a declaration that moves or not (`<file> changes an
    import and holds a selector on error, a Go built-in that an imported package may be named like`, OC-81). An
    identifier the file declares itself, such as a parameter `len`, does not count; one declared in another file of
    the package does. An import changes when its line is in the diff, so also when it only moves within the file or
    its file is added or deleted. A file that changes no import is not held to this rule.
  - A file that receives a declaration holds every import, alias and path, that the declaration may use in its source:
    each import whose name is the base of a selector the source file does not resolve (`<file> lacks the import
    "m/rand" that "func A() int { return rand.N() }" uses`).

  The prompt then says `exempt` is a fact and the order is not to be reported; the reason names the commit and the
  merge base. A trailer fanind cannot prove stays `broken` with `the trailer of <sha> says pure move, but <what
  failed>`. A docs-only PR needs no trailer: it is `not applicable`. `scripts/check-test-first.sh` accepts the same
  line, in column 0, without proving it, names a refused reason (or says a line is not of the form `Test-First: none
  (<reason>)`) and still checks the order; the push guard proves each commit with a trailer
  on its own ([guard](guard.md), GD-16). An unreadable or empty history is
  `ErrUnreadable`/an error and posts nothing. The review returns the order as a computed fact (`Result.Facts`,
  `model.FactTestFirst`, pass unless `broken`, so also for `exempt`), and `Reviewer.Facts` recomputes it on the PR's current head without a
  run (OC-63). The push guard checks the same order at a worker's push and refuses a broken one ([guard](guard.md),
  GD-13).
- **Owner decisions (waivers)**: the questions the owner answered on the task (`Request.Waivers`; fanind reads the
  task's answered questions, owner or pane, not fanin's own closes), before the worker's report; absent without one.
  A finding they waived is no blocker and no reason for not ready, so a waiver sticks across re-reviews (OC-20).
- **Known rule keys of this project; reuse one when it fits, write a new key only for a new rule**
  (`Request.KnownKeys`, LR-21): after the waivers, one line `- <key> (<layer>)` per key. The keys are the 40 with the
  most distinct tasks among the project's `review_finding` events of the last 28 days, ties by key; the layer is that
  of the key's newest finding. Archived tasks are not read, so with the default `archive_after` (14 days) the block
  covers about 14 days. The block is at most 2000 bytes, cut by dropping whole lines from the end; without a finding
  there is no block. It is a hint and no verdict input: an unreadable store gives no block, logs a warning and the
  review runs (LR-22).
- **Worker's report (unverified claims)**: the kind, PR or branch and text of the run's last `fanin_report`
  (`Request.Claim`), or `none`. The prompt says to check every claim against the diff and the evidence and to
  name a claim the evidence contradicts as a finding.

A forge without `forge.CILogs` while a check failed, or an unreadable log answer, is an error and posts nothing. So
is a feature map that cannot be read (`ErrEvidence` wrapping `featuremap.ErrUnreadable`), one that does not parse or
is invalid (`featuremap.ErrInvalid`, `featuremap.ErrDuplicate`) while the PR changes no file of it, or an unreadable PR
file list: never an empty list (VF-43). With an invalid map the file list decides the case, so an unreadable list
there is `ErrEvidence` too.

### An invalid feature map the PR changes (SCENARIOS VF-67)

The mistake belongs to that one PR, so it goes back to its worker instead of failing the review (which would break
the gate and set a stop hold on the whole project). When the map on the head is invalid and the PR's files include
any file below the skill's `features/` directory (the map is one unit: a duplicate spans two files):

- The verify run, which comes before the review in the gate (owner answer of task fanin-1769), ends `fail` without
  an agent: its reason is the load error plus "fix the feature file this PR changes", its status failure with the
  description `fail: invalid feature map` (`verify.DescriptionFeatureMap`), recorded in `verify_runs`. The worker is
  nudged with that reason as for any failed verify; no attempt is counted and no broken gate stops the project. An
  unreadable map, an invalid one the PR does not change, or an unreadable file list beside an invalid map stays a
  verify error. The review steps below cover a head that `required_for` exempts from verify.

- The prompt gets the part **Invalid feature map (computed by fanind, verified)** with the changed files and the load
  error, and the order to name it as the open must-fix blocker with fanind's ID (below) and the impact
  `wrong-behaviour` and mark the PR not ready; the review of the rest runs as usual. The upkeep list is left out.
- Whatever the comment says, fanind adds its own open must-fix blocker (`review.FeatureMapBlocker`) and makes the
  verdict not ready. Its ID is `fanind-feature-map-` and the first 12 hex digits of `review.FeatureMapDigest`, the
  SHA-256 over the name and content of every file in `features/`, so the same map keeps one ID across heads and rounds,
  and any change to it gets a new ID, also when the load error reads the same. A file that cannot be read for the
  digest is `ErrEvidence`. It replaces a blocker of
  that ID the reviewer wrote, so its text is always fanind's: the summary is the load error, which names the file, the
  reason and the limit (for example `22 entries; give at most 20 paths or globs`). The reviewer's other blockers
  stay. A ready comment never overrides it, so nothing merges with an invalid feature map. It is no unreadable review
  and opens no broken-gate hold; the gate sends it to the worker like any red verdict. A held review (OC-85) raises it
  too, in place of the reviewer's entry of its ID and in that entry's class when it is stronger. Its ID follows the held
  rule: where the ledger holds the ID as accepted or in a weaker class, it gets a `fanind-held-` ID, as no earlier
  acceptance covers a held review.
- fanind's own blockers are never demoted to a follow-up. They carry a `RuleQuote` that quotes fanind's rule (VF-67
  here, OC-52 for `fanind-decision-spec`), so the ledger admits them as late blockers in any round (OC-26). Without
  it, a blocker first raised in round 2 would become a follow-up, and an owner decision accepted earlier would then pass
  the PR (OC-50); `ledger.Pinned` admits them too, also an entry of `fanind-decision-spec` the reviewer wrote because
  the prompt asked for it. An owner's or arbiter's acceptance
  stays on the ID it was given, so it covers only the state of the map it saw. A different invalid map on a later
  head is a new open blocker and blocks again.
- Only fanind gives IDs that start with `fanind-` (`ledger.OwnPrefix`). A review that lists a blocker under such an
  ID which fanind never raised for this PR, one neither in the ledger nor raised or asked for by fanind on this review
  (`fanind-decision-spec` while decisions lack their spec, this review's `fanind-feature-map-<digest>`, a
  `fanind-held-` ID of the answer the retry builds on), is unreadable (`review.strangeOwn`, on the reviewer's entries
  before fanind adds its own): none of its entries enters the ledger, no blocker is dropped, open ones stay open, and
  the review is asked again through the correction retry like any unreadable answer. When the retry fails too, the
  review ends as any unreadable one: a not ready answer is held (OC-85), otherwise the review fails (GH-20); nothing
  merges on it. A blocker of fanind's ID that the review names twice is
  already unreadable as a doubled ID. An ID fanind did raise is read as any ledger blocker: the review sets it done or
  open, and an owner's acceptance stays. So the ledger holds only fanind's own `fanind-` entries.
- The unreadable round never closes or downgrades anything. Its retry builds on the first answer's blockers as for
  every unreadable answer (the correction retry can only add, OC-73), without the entries of the strange IDs, which
  no answer enters: a blocker of the first answer the retry leaves out, sets done or weakens stays open and as strong
  as first given. When a strange entry blocked, the retry also cannot be ready: a ready retry is unreadable, as after
  an answer whose blocker block does not parse, so leaving the finding out never passes the PR; a held not ready
  stands for it with the must-fix "names no readable open blocker". The retry is told to
  list it under an ID of its own. A strange entry that did not block (a follow-up) only costs the retry.
- The arbiter treats fanind's own blockers like critical ones (`ledger.Pinned`: critical, or an ID with
  `ledger.OwnPrefix` `fanind-`): its prompt forbids downgrading them, `arbiter.Check` refuses a ruling that does
  (`ErrCriticalDowngrade`), `arbiter.Apply` never downgrades them under `arbiter: decide`, and the split rung never
  moves them into a follow-up task. Only a fixed head or the owner's acceptance ends them.
- fanind's own blockers of one review (this one and `fanind-decision-spec`, OC-52) travel together in `Result.Own`:
  one follow-up comment carries them and the review's other open blockers except follow-ups, so the worker's nudge,
  which reads the newest review comment, has all of them. The status names their summaries joined, cut to 140
  characters. The follow-up is posted whenever fanind raised a blocker, also on a comment that was already not ready.
- A skipped review (`review_skip_paths`) and a carried one (a base merge into a ready head) run before the
  evidence, as before. A head with fanind's open blocker is not ready and is never carried. A head whose blocker the
  owner accepted has a green review (OC-50), so a clean base merge into it carries that review as for any ready head;
  the merge adds only the base's own changes, which passed their own gate.

## The render check (SCENARIOS OC-10)

`review_checks` in a project file lists extra evidence; the one kind is `render`. The project's CI renders
screenshots and uploads them as an artifact; fanind never runs PR code to render them.

Owner decision (2026-11-28): the screenshots come from the PR head's CI run artifact. The worker never makes
them, and no PR code runs on the control host, so a worker cannot hand the review pictures of a page it did not
build.

| Key | Default | Use |
|---|---|---|
| `kind` | required | `render` |
| `artifact` | `fanin-render` | name of the CI artifact on the head |
| `widths` | `[1280, 390]` | viewport widths in px; each needs at least one file |
| `max_files` | `20` | most files the artifact may hold |
| `max_bytes` | `20971520` | most bytes, of the artifact and of its files in sum |

Per render check, before the run:

1. `forge.Artifacts.Artifact` finds the newest unexpired artifact of that name from a run on the head SHA
   (`gh api repos/<repo>/actions/artifacts?name=<artifact>`); none is `forge.ErrNotFound`.
2. An artifact larger than `max_bytes` is `review.ErrEvidence` before the download.
3. It is downloaded (`gh run download <run> --name <artifact> --dir <dir>`) into
   `<worktree>/.fanin-render/<artifact>`. `.fanin-render` must not exist before the first download (a path the PR
   tracks is `review.ErrEvidence`), nor may two checks name one artifact.
4. Every entry must be a regular file named `<name>-<width>.png` with a configured width and the PNG signature;
   a directory, a symlink, another name, more than `max_files` files, more than `max_bytes` in sum or a width
   without a file is `review.ErrEvidence`. A file name in two artifacts is `review.ErrEvidence` too. A forge
   without `forge.Artifacts` is `review.ErrEvidence` before any download.
5. Each file is SHA-256 hashed. The prompt lists its path, width, size and hash, and tells the review to open
   each with `Read` and name all of them on a line `Inspected: <file>, <file>`.

After the run, a comment that does not name every attached file on its `Inspected:` lines is unreadable. The label
counts anywhere in a line (any case, emphasis and backticks ignored) and the names after it up to the end of that
line are read; the correction asks for the list on a line of its own. One retry
with the correction note naming the missing files, then `review.ErrUnreadable`. `Result.Files` lists the files
with their hashes, by width, then name. Any failure here posts nothing; the next gate tick tries again. A project with a render check
gets no carried review: a base merge can change what renders, so its head is reviewed.

## The PR body's screenshots (SCENARIOS OC-51)

The review sandbox has no network, so it cannot open a screenshot URL in the PR body. fanind, which has, fetches
them before the run and hands the review local files.

- The section: every heading `Screenshot` or `Screenshots` (any level, any case) up to the next heading of the same or
  a higher level. Its URLs are those of `![alt](url)`, `<img src="url">` and bare URLs whose path ends in an image
  extension or whose host is allowed, in order, each once.
- The bounds: https only; host, or host and path prefix, on the project's `review_screenshot_hosts` (default
  `raw.githubusercontent.com` and `github.com/user-attachments/`); at most `review.MaxScreenshots` (10) fetches of
  at most `review.MaxScreenshotBytes` (10 MiB) each; `review.ScreenshotTimeout` per fetch; at most three
  redirects, https only. Content types `image/png`, `image/jpeg`, `image/gif` and `image/webp`, and the sniffed
  bytes must match the declared type.
- The files: `<worktree>/.fanin-screenshots/pr-screenshot-<n>.<ext>`, `<n>` the URL's place in the section, plus
  `manifest.json` (URL, HTTP status, content type, bytes, SHA-256, path, problem). `.fanin-screenshots` must not
  exist before (a path the PR tracks is `review.ErrEvidence`).
- The prompt lists each fetched file with bytes, hash and source URL, says to open these, never the URLs, and that
  none is unverifiable, and asks for each on an `Inspected:` line, checked like the render files.
- A URL that gave no image is a finding `screenshot <url>: <problem>` (`not https`, `host <host> not in
  review_screenshot_hosts`, `over the limit of 10 screenshots`, `HTTP <code>`, `content type <type>, not an image`,
  `more than <n> bytes`, `body is <type>, not the <type> it claims`). The prompt asks for each as a minor finding
  (OC-73); a comment that does not carry each line is unreadable: one retry naming them, then
  `review.ErrUnreadable`.
- A transport failure, a 5xx or a 429 is `forge.ErrNetwork`: nothing is posted, the next gate tick tries again.
- The fetch is unauthenticated: an image of a private repo answers 404 and becomes a finding.
- The screenshot check (SCENARIOS OC-53): a project may name a CI check in `review_screenshot_check` that fetches every
  linked image. When that check's latest state on the reviewed head is `success`, a URL fanind skipped by policy
  (`not https`, host off the allow-list, over the limit) is marked `ci_verified` in the manifest and is no finding; the
  prompt states "CI check <name> is success on head <sha>", that its URLs count as verified (200, image type) and that
  "could not fetch" alone is never a blocker. A red, pending or missing check changes nothing: the findings stay.
  A URL fanind fetched and found bad (`HTTP 404`, not an image) stays a finding either way.

The opencode review (below) gets neither evidence nor claims yet.

## Decisions reach the spec (SCENARIOS OC-52)

Every decision about a project's behaviour, UX or architecture lives in the spec or concept document of the affected
feature; there is no separate decision log. A worker that decides with `fanin_decide`, or gets an owner answer that
decides behaviour, writes the chosen behaviour into that document in the same PR as normal spec text, and an
architecture decision that needs a rationale gets an ADR in the repo's ADR folder that the spec links (see
[worker contract](worker-contract.md#decide)). The PR description's `## Decisions (self)` section only names each
decision and links the spec section it changed.

- The section: the heading `Decisions (self)` (any level, any case) up to the next heading of the same or a higher
  level; each list item (`-`, `*`, `+`, `1.` or `1)`) is one decision, indented lines continue it.
- A spec or concept document is a Markdown file below a directory one of whose words (split at `-`, `_` and `.`) is `docs`, `doc`, `spec` or `specs` (`dev-docs`, `ui-spec`; not `mydocs`, `inspect`), or one whose
  name contains `spec`, `concept` or `requirements`.
- Each decision on the list names the Markdown paths it links that were not accepted and why (`not changed in this PR`, asking for the full
  repo path, or
  `not a spec document`; the reason follows from the path alone); a decision without a link is listed as is.
- An item that says `no spec impact: <reason>` (any case, a non-empty reason) is a decision that changes nothing a spec
  states; it passes without a spec change, and whether the reason holds is the reviewer's judgement (OC-68).
- The run's recorded decisions (SCENARIOS OC-68): fanind reads the task's `fanin_decide` decisions that are not
  overturned or void (`store.TaskDecisions`), keeps the worker's (a row with `decided_by` `fanind`, such as a scope
  widening, is not one) and counts records with the same question and choice (the chosen option's label) once, so a record repeated per head adds
  nothing and one question with two choices stays two. Their questions go into `Request.Decisions` and the prompt under
  `Decisions recorded with fanin_decide`, for the reviewer to check each against the PR's spec change. When the section
  has fewer items than that (also no section at all), fanind adds one entry "N decisions recorded with fanin_decide, M
  named under Decisions (self); not found there (candidates): <questions>" to the missing list, so the same
  `fanind-decision-spec` blocker turns a ready verdict into not ready, and its comment and the worker's nudge carry the
  candidates. The candidates are the questions no item quotes (case and spacing ignored, one question per item): help
  for the worker only. The count alone decides; fanind does not match item text against questions for the verdict.
- Files outside the expected area (SCENARIOS SC-62): where `allowed_paths` is only a hint, `Request.Scope` carries the files
  outside, read by fanind from the forge, and the task text; the prompt lists the names quoted, as data, before the owner's
  waivers and the worker's claims. A file is a blocker only when it clearly has nothing to do with the task. The opencode review
  gets the same part ([gate](gate.md#scope-as-a-hint-scenarios-sc-57-to-sc-64)).
- The missing list is `review.MissingDecisions`, which the answer of a worker's `done_pr` report, the answer of
  `fanin_push` and the check before a review starts use too, so none of them disagrees with the review (SCENARIOS
  AW-66, AW-73, AW-74; a head sent back for it is still reviewed afterwards, and OC-52 stays the backstop, [worker contract](worker-contract.md#report-fields)).
- A decision is reflected when its text names the repo path of a spec document the PR changes (a relative link or a
  forge URL both do). fanind reads the PR's files only when the section has decisions; an unreadable file list is an
  error and posts nothing.
- The decisions that are not reflected go into the prompt under `Decisions without a spec change`, with the order to
  name them as the open must-fix blocker `fanind-decision-spec` and mark the PR not ready. This is fanind's own
  requirement, apart from the blocking rule; any other gap between a decision and its spec is minor (OC-73). A comment that is ready anyway is not unreadable: fanind turns
  the verdict into not ready and adds an open must-fix blocker `fanind-decision-spec` naming the computed list (same
  text as the prompt section), replacing an earlier blocker of that ID. The gate treats it like any red verdict and
  sends it to the worker, who links a spec document the PR changes or moves a non-decision out of `Decisions (self)`;
  it never counts as an unreadable review and never opens a broken-gate hold. A decision whose only link is a spec
  section the PR does not change, stating that the spec already says so, stays a blocker (the rule is strict): the
  worker moves it out of the section as a note; the worker prompt says so. Whether a linked spec change really states the chosen behaviour is the
  reviewer's judgement.
- A decision that says "same spec", "same section", "same doc" or "same document" right after a decision that links a
  changed spec document counts as linked to it (a continuation, chains included); after an unlinked decision it stays
  a blocker. Workers need not repeat the path in every item.
- fanind's own blocker is visible where the worker and owner look, not only in the verdict text: fanind posts a
  follow-up comment headed `## PR quality review: fanind blocker` with the blocker's ID, class, summary, evidence and
  acceptance (with the feature map blocker of VF-67 and the review's other open blockers, when there are any), the
  decisions it names and `Merge readiness: Not ready`. fanind keeps this text as the PR's newest review, so the
  worker's review nudge carries it (blockers first, verbatim). The `fanin/review` status describes the blocker summary
  (`not ready: <summary>`, cut to 140 characters) and links the follow-up. A forge that cannot post the comment, or a
  failed post, is logged: the status still names the blocker and links the original comment, the gate stays red with
  that reason, and it is no unreadable review and no hold. The result text ends with the blocker's line, so it is
  never cut off. A follow-up comment names no files, so the next review of that PR is a full one, not incremental.

## The verdict (SCENARIOS OC-5)

The comment's first line is `## PR quality review`, its verdict a line `Merge readiness: Ready` or
`Merge readiness: Not ready`. The parser accepts a preamble before the header, code fences, bold or other casing,
a verdict on the line after the label, and reworded verdicts (`Ready to merge.`, `NOT READY`). The last verdict
wins; a line naming both (`ready / not ready`) is Not ready.

A comment without the header or without a verdict gets one retry with a correction note naming what was missing.
A second failure is `review.ErrUnreadable`. A run with no text is `runtime.ErrOddAnswer`; a run that stopped at a
sudo password prompt is `review.ErrSudoPassword`, whose message names the fix.

## The blocker ledger and the progress budget (SCENARIOS OC-23 to OC-29; the arbiter OC-31 to OC-37)

Besides `fanin-findings`, a fanin review comment carries one `fanin-blockers` block: a JSON list of blockers, each
`{id, class, impact, summary, evidence, acceptance, status}` (`model.Blocker`). `review.ParseBlockers` reads it; the block is
required for a Not ready verdict and for a delta review, and a wrong one is `ErrUnreadable` with the one correction
attempt as for the findings. Both blocks are first checked against the embedded `internal/review/review.schema.json`
(OC-49); the retry's correction note carries the schema error, and a second failure is `review_failed` with it.
From the third posted review of a task the prompt asks for blockers only (`BlockersOnlyRound`, OC-48; a held one of OC-85 does not count): a minor
finding is left out, except a line the prompt asks for by name (such as an unfetched screenshot) and a real defect
outside the PR, a `follow-up` with its impact.

- Classes: `must-fix`, `follow-up`, `owner-decision`, `critical`, `description`. A Not ready verdict needs an open
  blocker of a class other than `follow-up`; a Ready one has none. `description` marks a blocker that rests only on
  the PR title or body (OC-30).
- **Impact.** A blocking blocker names its kind of the [blocking rule](#the-blocking-rule-scenarios-oc-73) as its
  `impact`. A `follow-up` names `wrong-behaviour`, `data-loss` or `security` (`model.AllBlockerImpacts`). A missing or
  other impact on a follow-up is no error and does not change the verdict; `Tx.SaveBlockers` then keeps it in the
  ledger and queues no task (OC-28). A ledger stored without the field stays readable.
- A new blocker after round 1 may carry `in_fix_diff` or `rule_quote`; the late-findings rule admits a new blocker
  only if it lies in the fix diff, is critical or quotes a project rule, else it becomes a follow-up and keeps its impact.
  fanind's own blockers (`fanind-decision-spec`, `fanind-feature-map-*`) always carry fanind's `rule_quote`, so the
  rule never demotes them (VF-67).
- **Delta review.** `Request.Ledger` (the ledger fanind stored for the PR) makes the prompt a delta review: the
  ledger, the worker's report with its per-blocker answers and `git diff <since>..<head>`; the reviewer sets each
  open blocker `done` or `open` and must name all of them, keeping ID, class, summary and acceptance but giving the
  evidence as it stands on the current head.
- **Ledger.** `ledger.Apply` merges a round into the stored ledger and decides the budget. A known blocker takes the
  round's status and evidence; the rest stays, and an owner-accepted blocker or one the round leaves out keeps its
  evidence, so the worker's checklist never quotes a commit an earlier head had (OC-62). fanind stamps each reported
  blocker with the head of the review (`head`, kept with the evidence), and the checklist quotes evidence of the
  current head only; any other reads `given on an earlier head, check it on head <sha>` (OC-66). A round counts when
  open must-fix, critical and description blockers stand and their number did not shrink (round 1 never counts). Two counted rounds
  in a row (`ledger.MaxStalled`) or the sixth round (`ledger.MaxRounds`) with a blocker open escalate.
- **Policy** (`sched.reviewPosted`). In the transaction that records the review, fanind stores the ledger and
  progress per PR and queues a task for each follow-up blocker with an impact, unless an open task of the project has
  the same title (both kinds of dropped follow-up are logged with their count), an owner task that spawns with its own prompt and
  never runs the todo picker (OC-45). An owner-decision blocker pauses the task (a parked
  PR, its run kept) and asks one `blocker` question with the options `Fix it in this PR` and `Accept as it is` (a
  follow-up is a free-text answer to queue by hand); the project keeps running. The answer ends the park
  (`sched.blockerAnswered`, OC-50): `Accept as it is` marks the parked blockers `accepted` (sticky; `ledger.Apply`
  never reopens one and the delta review's ledger leaves them out), and any answer gates the same PR again; with the worker gone, an accept that leaves no blocker but follow-up ones open
  gates the kept run instead of queueing a new worker (OC-69). On an
  unchanged head fanind posts `fanin/review` success through `PRReviewer.Accept` instead of a second review; a new
  head is reviewed with the answer as a waiver. A failed post goes to `needs_owner` as a gate error. An
  escalation moves the task to `needs_owner`. Pausing wins when both apply.
  The review reads the live PR title and body (`review.Fingerprint` of them is stored with every not-ready verdict and survives a restart). Once the live title or body differs from the
  one a not-ready review saw, the gate reviews the same head again instead of nudging or pausing, whatever the
  blockers were (OC-30); an unchanged description starts no review, and an unreadable PR is no change. When every open
  blocker is a `description` one, the nudge also adds the hint to fix it with `gh pr edit` or `fanin_push` (RH-46). Both the fingerprint (kept in an empty ledger
  row when the verdict carried no blockers) and the hint (read from the stored ledger and fingerprint) survive a restart.

## A fresh review of an unchanged head (SCENARIOS OC-63 to OC-67)

A review's verdict may rest on a fact fanind computed for it (today the test-first order). When that computation was
wrong and a fixed fanind is deployed, the head does not change, so nothing would review it again. fanind therefore
records with each `review_result` the computed facts it saw failing (attr `failed_facts`, comma-separated, `none` when
all passed) and asks for a fresh review of the same head in three cases, each recorded as `review_requested` (attrs
`head`, `reason`):

- **Gate** (`fact`, OC-63). Before the gate nudges the worker on a not-ready review, it recomputes the failing facts on
  the PR's current head through `FactChecker.Facts`, once per review and fanind process. A fact that passes now on that
  head runs a fresh review instead of the nudge. An unreadable fact or a moved head keeps the review (fail closed). A
  review recorded before `failed_facts` existed counts the facts its open blockers name (`test-first`, `commit order`).
- **Owner resume** (`resume`, OC-64). A resumed task whose newest review is not ready, with no fresh review of that head
  yet, is held from dispatch while fanind reviews that head again. A ready verdict starts the next run with the note to
  report the PR unchanged, so the gate merges it; the old findings are not sent. A failed fresh review starts the worker
  as before. A worker is still needed for the merge: the gate only acts on a live run.
- **Start** (`restart`, OC-65). Once per fanind start, each paused task of that kind whose failing fact passes now on the
  unchanged head is queued, its stuck question closed, and reviewed again as on a resume.

At most one fresh review runs per head: a fresh review that is still not ready pauses the task once with its open
blocker IDs and nudges nobody (OC-67); a later owner resume on that head starts a worker with the current findings.

A task held for its fresh review never holds up the dispatch (OC-72). Every pick of a fill (ordinary, fix lane, paused
lane, ci hold fix, start now) reads its tasks through `Admission.startable`, which leaves out a task held this way, one
a picker holds and one that waits on the quota. `begin` says whether a worker, picker or planner started; a pick that
started nothing is passed over until the fill of that project ends, so the next ready task gets its chance, and
`fix_admitted` is appended only after a start.

## The arbiter and the escalation ladder (SCENARIOS OC-31 to OC-37)

`internal/arbiter` is a fresh headless agent on `arbiter_model` (default `opus`), read-only, with no worker slot: it
runs in a review lease. It reads the task, `git diff origin/<base>...<branch>`, the ledger and the worker's report, and
answers one `fanin-arbiter` block: per open blocker `confirmed` (with a precise acceptance test), `downgraded`
(a follow-up) or `owner-decision`, plus `independent` for the parts. `arbiter.Check` rejects an answer that skips a
blocker, names an unknown one, downgrades a critical one or confirms without a test; a bad answer is an error.

- **When.** On a ledger escalation (two rounds without progress, or the round cap) and when a worker's report has a
  line `<id>: disputed: <reason>` for an open blocking blocker (at most three rulings per task for disputes).
  Without an arbiter wired, an escalation goes to `needs_owner` as before.
- **Authority.** `arbiter: recommend` (default) changes no class: a downgrade and an owner-decision go to the owner
  question as a recommendation. `decide` downgrades non-critical blockers itself, queues a follow-up task for each that has an impact and logs it
  in the `arbiter_ruled` event. The owner picks `decide` before it is enabled. The arbiter never sets a blocker
  done and never sets ready; only a review does.
- **Ladder** (`arbiter.Next`, by the task's count of `arbiter_ruled` events): 1st ruling a fresh worker with a ledger
  handover (rollover reason `arbiter`, the upgrade model where it fits, within `max_runs_per_task`); 2nd ruling a
  split when `independent` and two or more blockers stand (all but the first that have an impact become follow-up tasks; one without keeps blocking, and with none to
  move there is no split), then a fresh worker; otherwise the PR parks (`TaskPaused`) and the owner gets a `blocker` question with the confirmed points,
  the acceptance tests and a recommendation. Each ruling resets the stall count. The owner's answer to that question
  is handled as for an owner-decision blocker (OC-50); an accepted blocker never reaches the arbiter again.
- **Fail closed.** An arbiter that fails or answers unreadably is no verdict: on an escalation the stall detail gets
  the error and the task goes to `needs_owner`; on a dispute the task stays gating and the gate reads again at once.
- **The gate goes on.** A ruling that neither hands over, parks nor asks only stores the ledger and arms a
  `gate_retry` due at once, so a head that waited for the arbiter's lease gets its review (OC-80).

## The opencode review (SCENARIOS OC-4)

`review.Opencode` reviews an opencode PR read-only in the sandbox; opencode answers, fanin posts. fanind runs it
for a project with `review_kind: opencode`, in the sandbox clone named after the project, as `aiagent` with
`/usr/local/bin/oc-sandbox` (OC-12).

1. The model is `OpencodeConfig.Model`, else `classes["cloud-fallback"].model` of the LLM policy file; an
   unreadable policy is an error before anything runs.
2. Read the PR as above, then `git -C <dir> fetch -q origin <base> <branch>` and
   `git -C <dir> diff origin/<base>...<head sha>`, without the changed instruction files.
3. `sudo -n -u aiagent oc-sandbox <label> --script` with `git rev-parse HEAD && git status --porcelain` on stdin:
   the clone must stand at the PR head with no changes, else `review.ErrCloneState` and nothing is posted. Then the
   merge base's [instruction files](#instructions-come-from-the-base-scenarios-oc-76-to-oc-79) are placed in it.
4. `timeout 1800 sudo -n -u aiagent oc-sandbox <label> --run --model <m> --title "review PR <n>"` with the prompt
   on stdin: fanin's rules (the comment contract, change nothing) and the diff, cut at 60000 bytes
   (`review.DiffMax`) on a character boundary with the note `only the first 60000 of <n> bytes`.
5. The output is opencode's JSON event lines; the `text` parts are the review. A line that is not JSON, or no
   text, is `review.ErrUnreadable`. The clone state is checked again after every run.
6. Parse as in The verdict, one retry with the correction note. Post the canonical text plus the model footer
   (`review.OCFooter`) with `gh pr comment --body-file -`, then the `fanin/review` status linking that comment.
   A failed comment post posts no status.

The review prompt says that fanind checks the PR description's migration, ADR and scenario numbers against the diff before the review (gate spec, PH-18, PH-19), so the reviewer files no follow-up for such a mismatch (PH-20).
