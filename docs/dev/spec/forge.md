# Forge spec

`internal/forge` is the seam to a code forge ([ADR-0014](../adr/0014-fanin-merges-green-prs-itself.md)): fanin opens PRs, posts commit
statuses and watches; the forge's branch protection is a gate, and fanin merges through `Deps.Merger`. `internal/forge/github`
implements it over `gh` and `gh api`, called through `runtime.Runner`. `gh` owns the authentication, so fanin
never reads or stores a GitHub token. `internal/forge/gitea` implements it for Gitea and Forgejo over the REST API
with `net/http` (see Gitea below).

## Interface

`forge.Forge` takes the repo as `owner/name`:

| Method | GitHub call |
|---|---|
| `PR(repo, n)` | `gh pr view n --repo R --json number,title,body,url,state,mergeable,isDraft,headRefName,headRefOid,baseRefName,statusCheckRollup,headRepository,headRepositoryOwner`; the last two are `PR.HeadRepo` (`owner/name`), empty for a deleted fork (MG-57); for an open PR with a commit status also `gh api graphql` with the `status` of its head commit, see [status descriptions](#status-descriptions-of-a-github-pull-request-scenarios-oc-84) |
| `Files(repo, n)` | `gh api repos/R/compare/base...head` with the base branch and head commit of `PR(repo, n)`: [changed files](#changed-files-of-a-github-pull-request-scenarios-sc-55) |
| `AddedFiles(repo, n)` | the same list, entries whose `status` is `added`: the paths a PR adds (CH-30) |
| `ListOpen(repo)` | `gh pr list --repo R --state open --limit 1000 --json …` (no checks, no mergeable); `isCrossRepository` is `PR.Fork` (RH-45) |
| `Open(req)` | `gh pr create --repo R --head H --base B --title T --body-file -`, body on stdin; returns the PR number |
| `SetText(repo, n, title, body)` | `gh pr edit n --repo R --body-file - [--title T]`, body on stdin. Interface `forge.PRText`, for `fanin_push` (RH-43) |
| `EnableAutoMerge(req)` | `gh pr merge n --repo R --squash --auto --subject S --body B --match-head-commit SHA` |
| `BotPRs(repo)` | `gh pr list --repo R --state open --limit 1000 --json number,author,baseRefName,autoMergeRequest`, the entries with `author.is_bot`. GitHub only, with the next two: optional interface `forge.AutoMerges`, for the bot hold (MG-38) |
| `DisableAutoMerge(repo, n)` | `gh pr merge n --repo R --disable-auto` |
| `RestoreAutoMerge(repo, n, am)` | `gh pr merge n --repo R --squash\|--merge\|--rebase --auto [--subject S] [--body B]`; no head is bound, as in the setting it restores, and gh merges at once when the requirements are met |
| `Comments(repo, n)` | `gh api --paginate repos/R/issues/n/comments --jq '.[] \| {id, body, html_url} \| @json'`, one JSON object per line; GitHub only, for the review |
| `PostStatus(st)` | `gh api --method POST repos/R/statuses/SHA -f state= -f context= -f description= [-f target_url=]` |
| `SquashMerge(req)` | view, then `gh pr merge n --repo R --squash --subject S --body B --match-head-commit SHA` |
| `DeleteBranch(repo, b)` | `gh api --method DELETE repos/R/git/refs/heads/b` |
| `CommitChecks(repo, sha)` | `gh api graphql` with the `statusCheckRollup` of the commit `object(oid: sha)` (at most 100 checks; an unknown commit is `ErrNotFound`). GitHub only; optional interface `forge.CommitChecks`, for the base-merge review carry (OC-3) |
| `RefChecks(repo, sha)` | every check of one commit with the branch its run was for: `gh api graphql` with `statusCheckRollup` and `checkSuite.branch`, all pages. GitHub only; optional interface `forge.PushedRefs`, with the next one: [CI on a ref fanind pushes](#ci-on-a-ref-fanind-pushes-scenarios-mg-57-mg-59) |
| `CommitTree(repo, sha)` | `gh api repos/R/git/commits/SHA`, the `tree.sha` of that commit |
| `BranchChecks(repo, b)` | the head SHA and checks of branch b: `gh api graphql` with the `oid` and `statusCheckRollup` of `refs/heads/b` (at most 100 checks, more is unreadable; a missing branch is `ErrNotFound`); Gitea reads `commits/b/status` and its `sha`. Optional interface `forge.BranchChecks`, for the CI hold (MG-8) |
| `RunWorkflow(repo, id)` | `gh api repos/R/actions/runs/ID --jq .path`, without an `@ref` suffix; an empty path is unreadable. GitHub only; optional interface `runWorkflows` of `cmd/fanind`, for the fix a ci hold adopts (MG-8) |
| `HeadRuns(repo, sha)` | the workflow runs of a commit with id, attempt, event, branch and end: `gh run list --repo R --commit SHA --limit 100 --json …`; a full page or a run without id, attempt, event or status, or an ended one without a conclusion, is unreadable. GitHub only; optional interface `forge.RunLister` (GH-121) |
| `RunEnd(repo, run, stop)` | `gh run view ID --repo R --json attempt,conclusion,updatedAt,jobs`: whether only a cancel sent at `stop` ended a cancelled or failed run (its newest attempt is the one of `run`, no job failed, or ended cancelled, by itself, see [sched](sched-merge.md#the-ci-of-a-sent-back-head-gh-121-to-gh-123)), whether the run or one of its jobs ended cancelled at all, and when it ended; a run without `updatedAt` is unreadable. GitHub only; part of `forge.RunLister` (GH-123) |
| `CancelRun(repo, id)` | `gh run cancel ID --repo R` and whether the forge accepted it; a run that has already ended is no error and not accepted (GH-124). GitHub only; optional interface `forge.RunCanceler` (GH-121) |

Checks are normalised to `pending`, `success`, `failure`, `cancelled` and `skipped`. A check run that is not
`COMPLETED` is pending; `NEUTRAL` counts as success; `TIMED_OUT`, `ACTION_REQUIRED`, `STARTUP_FAILURE` and
`STALE` count as failure. A commit status (`StatusContext`, such as the review verdict of D5) maps `EXPECTED` and
`PENDING` to pending and `ERROR` to failure. `Check.UpdatedAt` is the completion time, the start time while a run
is pending, and the post time of a status. `Check.Description` is a status's description, such as the review's
reasons; a check run has none.

A PR number a worker reports goes through `forge.ParseNumber` (`42` or `#42`); anything else is
`ErrInvalidRequest` before any forge call (SCENARIOS GT-6).

## CI on a ref fanind pushes (SCENARIOS MG-57, MG-59)

[ADR-0039](../adr/0039-full-ci-at-the-merge-turn-and-merge-train.md) lets fanind start a project's full CI by a push to a branch of its own. The forge seam holds what this needs;
nothing calls it yet, so no project changes its behaviour. The push itself runs in git
([sched-merge](sched-merge.md#faninds-own-refs-and-the-predicted-tree-mg-57-mg-58)).

- **Refs.** `forge.OwnRef` is `fanin/full` (`RefFull`) or `fanin/train` (`RefTrain`). `OwnRef.Check` refuses every other
  name, and one that is the project's base.
- **Forks.** `PR.HeadRepo` names the head's repository; only `PR` of the GitHub client fills it. `forge.OwnHead` answers `ErrForkHead` unless it is the PR's own
  repository; a head whose repository the forge does not name counts as a fork's.
- **Checks.** `RefChecks` returns each check with its `Ref`, the branch its run was for. The newest run of a check wins per
  ref (`LatestPerRef`), not per commit as in `CommitChecks`: a job skipped on `fanin/full` must not hide a red one of
  the PR's own run. A commit status and a run without a branch have an empty `Ref`. It reads at most 10 pages of 100
  checks. More, an answer for another commit, and a number of checks other than `totalCount` are `ErrUnreadable`.
- **Full ids.** `RefChecks` and `CommitTree` take a full commit id; a short one or a name is `ErrInvalidRequest` before `gh`.
- **Capability.** Only the GitHub client implements `forge.PushedRefs`. For any other forge, such as Gitea, the push, the
  checks and the tree all answer `ErrNoPushedRefs` before any forge call. So a project there gets no proof and cannot use
  `gate.full_checks`; the config refuses the key there at load (rule `full-checks`, GH-118).

Checks are read by commit, never through the PRs a run names: the run of a pushed ref shows on the PR with the same head, but its
own `pull_requests` list is empty ([proof on a real PR](../adr/0039-full-ci-at-the-merge-turn-and-merge-train.md#what-the-spike-found)).

## Resolver (SCENARIOS GT-2)

`forge.NewResolver(forges, projects)` takes the configured forges by name (kind `github` or `gitea`, Forgejo uses
`gitea`, plus the client) and the forge name of each project. A forge without a client or with an unknown kind,
and a project that names a missing forge, is `ErrInvalidRequest`. `For(project)` returns the client and kind;
`Require(project, kind)` refuses a project of another kind with `ErrWrongForge`, such as
`beta is not a gitea project`. An unknown project is `ErrUnknownProject`.

## Unreadable answers (SCENARIOS GH-5, GH-14)

An answer that cannot be read is an error wrapping `forge.ErrUnreadable`, never a PR or a verdict: empty or broken
JSON, trailing data, another PR number, an unknown state, mergeable, check type, conclusion or status state, a
missing head branch, head SHA or base branch, a completed check without a readable completion time, and a status
without a readable post time (the review time). `Files` rejects an empty path line.

## Errors

`gh` exits 1 for every failure, so the client sorts by stderr: transport failures (`error connecting to`,
`dial tcp`, `i/o timeout`, `HTTP 502/503/504`, …) wrap `forge.ErrNetwork`; `HTTP 404`, `Could not resolve to a`,
`no pull requests found` and `Reference does not exist` wrap `forge.ErrNotFound`; a primary or secondary rate limit
(`API rate limit`, `secondary rate limit`, `HTTP 429`, checked before the 403 of auth) is a `*forge.RateLimitedError`
wrapping `forge.ErrRateLimited` (GH-34); anything else is a plain error
that points at `gh auth status`. A request fanin must not send (a merge without head SHA, a PR without a head) is
`forge.ErrInvalidRequest` before `gh` runs. A shutdown returns the context error.

## Rate limits (SCENARIOS GH-34 to GH-37, GH-103)

A rate limit is never an auth failure and never a question for the owner. The error carries the reset and whether
it is known (`Known`, the reset of a primary limit as the forge names it).

- A known reset: a primary limit takes `x-ratelimit-reset` from gh's answer when it lies after now. gh prints none for
  most primary limits, so the client then runs the free `gh api rate_limit` once and takes the latest reset after now
  of the used-up (`remaining` 0) resources `core` and `graphql`. A known reset is cut to `forge.PrimaryResetMaxWait`
  (1 h 5 s), so a wrong clock on the forge side holds no call longer.
- A guessed wait: `retry-after`, else (for a secondary limit) `x-ratelimit-reset`, else
  `forge.RateLimitDefaultWait` (1 min), cut to `forge.RateLimitMaxWait` (15 min). A secondary limit is never known,
  and neither is a primary one with `retry-after`. A failed or unreadable `rate_limit` read, one without a used-up
  resource or with a reset not after now logs `forge: rate limit reset not read, waiting the default`.

The GitHub client keeps one `forge.Backoff` per account: while it runs, every `gh` call of the client returns the
rate limit, with the same `Known`, without starting `gh`.

The scheduler defers every step that fails this way, also while it only builds the gate target (the verify statuses
and required checks are read then), through one helper (`deferForge`, SCENARIOS GH-106): the task keeps its state, no
try is counted, no question opens, and a `forge_rate_limited` event names the reset. Which timer starts the step
again is in [PR tasks](sched-gate.md). The gate's spent resets (`gate unreachable`) and every other error ask as
before.

A gate read that fails this way (PR statuses, the files read of `verify_run.required_for` or a guard) is handled by the
gate watcher (SCENARIOS GH-94): the task stays `gating`, a `gate_retry` timer comes at the reset plus the margin, and
the gate reading says `forge: rate limited until HH:MM UTC`. The wait counts no read error and no wait. A wait for a
known reset is not counted either, but known limits that last `gate.KnownRateLimitMax` (6 h) without a good read end
the gate `gate unreachable` with one owner question; a guessed limit that
persists past `gate.rate_limit_resets` consecutive resets (default 3) ends the gate `gate unreachable` with the count,
and the owner is asked once. The first limit also starts one hold per forge account (the project's `forge` name) in the scheduler (GH-95): until the reset
plus the margin no task of a project on that account reads the forge in its gate or head read, each arms its retry at the end of the hold. A
`forge_hold_started` event opens the hold, a `forge_hold_lifted` event closes it. `Snapshot.forge_limits` lists the waiting
accounts for `fanin status` and `fanin overview`. With `WithBudgetWatch` (set by fanind) the client logs
`forge: API budget low` for `core` or `graphql` below `forge.BudgetLowThreshold` remaining points, read from the
free `gh api rate_limit` at most once per `forge.BudgetCheckInterval`. The same report logs `forge: API calls` at
info: the points left and the reset of `core` and `graphql`, and the `gh` calls per operation since the last
report, REST paths as templates (`gh api repos/{repo}/pulls/{n}/files`).

## Call limits and secondary rate limits (SCENARIOS GH-96 to GH-99, [ADR-0026](../adr/0026-forge-call-limiter-and-secondary-limits.md))

fanind keeps one `forge.Limiter` for every GitHub client of the process (`github.WithLimiter`). A `gh` call takes a
slot: at most `forge_calls.max_concurrent` calls at once (default `forge.DefaultMaxConcurrent`, 4). Starts lie at
least `forge_calls.min_spacing` apart (default `forge.DefaultMinSpacing`, 250 ms). Both wait on the injected clock
and end with the context. Gitea clients are not limited.

A secondary limit is gh's `secondary rate limit`, or an `HTTP 429` or `retry-after` without the primary wording
(`API rate limit exceeded`) and without `x-ratelimit-remaining: 0`. It is transient. The client retries the call
after `retry-after`, else after `forge.SecondaryBaseWait` (1 min) doubled per try plus a random jitter of up to a
fifth (`forge.SecondaryJitterDiv`), capped at `forge.SecondaryMaxWait` (2 min). While the wait runs, the account's
secondary pause makes every other call of the client wait as well instead of starting `gh`. After
`forge_calls.secondary_retries` retries (default `forge.DefaultSecondaryRetries`, 3), or at once for an advised wait
above `forge.SecondaryMaxWait`, the limit surfaces as a `*forge.RateLimitedError` (`Secondary` set) and extends the
account backoff. From there it takes the path of a primary limit above, so the scheduler and the gate keep one
rate-limit path and no owner question opens. A primary limit is never retried in the client.

With `github.WithReadCache` (fanind sets it to `forge_calls.pr_view_ttl`, default `forge.DefaultPRViewTTL`, 10 s),
the client reuses a PR view for that long. It notes the PR's head from each view and each `gh pr list` row. The
head-bound reads `Files`, `AddedFiles`, `Commits` and `Patches` are kept for the noted head and read again once the
head moves. Without a noted head they always run, and a failed read is never kept. A listed head that moved drops
that PR's view. Any write of the client (PR create, edit, comment, merge, auto-merge, status, branch update or
delete, rerun, asset push) drops every kept view. Each map holds at most 1024 entries and starts over when full.

## Status descriptions of a GitHub pull request (SCENARIOS OC-84)

`gh pr view` gives no description of a commit status, but the gate needs it: it tells a ready `fanin/review` from before
OC-82 from a new one, an adopted review, and the reason of a red status. So `PR` of an open PR with at least one posted
status reads the `status` of its head commit, one GraphQL call more (one point, no pages), and takes each posted status
whole from there: a status posted between the two reads counts with its own state, time and description. A failed read, an
answer without the commit's statuses, or a status of the PR that is missing there makes `PR` an error, never a status
without its description. A closed or merged PR needs none.

## Changed files of a GitHub pull request (SCENARIOS SC-55)

`Files` and `AddedFiles` compare `base...head`. The three dots make GitHub diff from the merge base of the current
base branch and the head, so a file only the base changed is never listed, also right after the branch was rebased or
force-pushed. `repos/R/pulls/n/files` is not the source: it can still answer for the old base commit. The head commit
id is part of the call, so an answer kept for an older head is never served for a new one. A renamed file counts with
its new name. A PR without base branch or head is `forge.ErrInvalidRequest`; an answer without `files` or
`merge_base_commit`, with an empty path, or one that cannot be decoded is `forge.ErrUnreadable`.

The compare answer holds at most 300 files. With 300 or more the list may be cut, so the client logs a warning with
repo and number and reads `gh api --paginate repos/R/pulls/n/files` instead, which can be too long but never too
short. A failed compare is an error and reads no fallback.

A PR merged by a merge commit has its head in the base, so its list is empty; fanind merges by squash, which keeps
the list.

## A diff that is too large (SCENARIOS QL-64)

`Patches` answers `forge.ErrTooLarge` when `gh pr diff` fails with HTTP 406 (GitHub refuses a diff over 300 files or
20,000 lines) or a Gitea answer exceeds `gitea.MaxBody` (8 MiB). `CompleteFiles` then lists every changed file with the
old path of a renamed one, from `repos/R/pulls/n/files` on both forges. It also reads the PR's own `changed_files`: a
list shorter than that count (GitHub stops at 3000 files), a PR without the count, an entry without a path and a rename
without its old path are `forge.ErrUnreadable`.

`forge.SplitDiff` reads a path git quotes (one with a quote, a control byte or bytes outside ASCII) unquoted in every
header line; a broken quoted path is `forge.ErrUnreadable` (QL-62).

## Squash merge (SCENARIOS MG-6)

- `forge.NewSquash(pr, trailers)` builds the request: subject `<title> (#n)`, a body of `forge.SquashSummary` of
  the PR description and then the `Key: Value` trailers, and the head SHA. A PR without title, head branch or head
  SHA, or with a title without a type of `forge.CommitTypes`, is `ErrInvalidRequest`. An empty description is not
  an error. `forge.ParseTrailer` reads a configured `Key: Value` line. `NewSquash` also takes the trailer block
  at the end of the PR description (cut from the summary) and drops a trailer whose key (any case) and value
  an earlier one has. `Forge.Commits` reads the commit messages of the PR; `forge.CommitTrailers` takes the
  trailers of each message's last paragraph (a subject alone has none). `Merge` passes the configured trailers,
  then those of the commits.
- A merge request without a head SHA is `forge.ErrNoHead` (also `ErrInvalidRequest`) before any forge call; the
  daemon's `Merge` with an empty head is `forge.ErrNoHead` before it reads the PR (MG-20). A merge is always bound
  to the head a green gate passed.
- `SquashMerge` reads the PR first. An unreadable view (such as one without a head branch) stops before the merge;
  a merged PR is success; a closed one is `forge.ErrNotOpen`; an open PR whose head is not the request's head SHA
  is `forge.ErrHeadMoved` and is not merged.
- On GitHub, `gh` failing with `Head branch was modified` (the `--match-head-commit` refusal) is
  `forge.ErrHeadMoved` and is not retried. Gitea reads the PR again after a refused merge (other than a network
  failure); a head other than the request's is `forge.ErrHeadMoved`, else the refusal is returned.
- A merge that fails with `ErrNetwork` is retried after 10, 30 and 60 s on the injected `Clock`. Before every
  retry the PR is read again, and a PR merged meanwhile ends the loop without a second merge. After the last retry
  the network error is returned; any other error is returned at once.

## Gitea and Forgejo

`gitea.New(httpClient, url, token, log)` talks to `<url>/api/v1`. The token is a `forge.Secret`, read from the
variable that `token_env` names (`forge.SecretFromEnv`), and goes only into `Authorization: token …`. A URL with
credentials, query or fragment and an empty token are refused.

| Method | Gitea call |
|---|---|
| `PR(repo, n)` | `GET repos/R/pulls/n`, then `GET repos/R/commits/SHA/status` (paged) |
| `Files(repo, n)` | `GET repos/R/pulls/n/files` (paged) |
| `AddedFiles(repo, n)` | the same list, files whose `status` is `added` (CH-30) |
| `ListOpen(repo)` | `GET repos/R/pulls?state=open` (paged); `PR.Fork` is a `head.repo_id` other than `base.repo_id` (RH-45) |
| `Open(req)` | `POST repos/R/pulls {head, base, title, body}` |
| `SetText(repo, n, title, body)` | `PATCH repos/R/pulls/n {body[, title]}` (RH-43) |
| `EnableAutoMerge(req)` | `POST repos/R/pulls/n/merge {do: squash, …, head_commit_id, merge_when_checks_succeed: true, delete_branch_after_merge: true}` |
| `PostStatus(st)` | `POST repos/R/statuses/SHA {state, context, description[, target_url]}` |
| `SquashMerge(req)` | `GET repos/R/pulls/n`, then the merge call without `merge_when_checks_succeed`; after a refusal `GET repos/R/pulls/n` again |
| `DeleteBranch(repo, b)` | `DELETE repos/R/branches/b` |

- Every list is read in pages of 50; more than 20 pages is `ErrUnreadable`, never a truncated list.
- State `open` is open, `closed` with `merged` is merged, `closed` alone is closed. `mergeable: false` counts as
  conflicting, as in `gitea-gate.sh`; a missing `mergeable`, head branch, head SHA or base branch is unreadable.
- Status states: `pending` and `running` are pending, `success` success, `skipped` skipped; `failure`, `error`
  and `warning` count as failure. A status needs a context and a readable `updated_at` (or `created_at`).
- `PR` fails with the plain error when the PR is unreadable. When only the statuses are unreadable it wraps
  `forge.ErrChecksUnreadable`; the gate reads that, and an error from `Files`, as pending, never green
  (SCENARIOS GT-6).
- HTTP 404 wraps `ErrNotFound`; transport failures and HTTP 429, 502, 503 and 504 wrap `ErrNetwork`; 401 and
  403 point at the token. Gitea merges are not retried (MG-6 retries on GitHub only); the merge always sets
  `delete_branch_after_merge`.

The Gitea client does not implement `forge.AutoMerges` (MG-38): the API can cancel a scheduled merge but does not show
its style or message, so it could not be restored exactly. fanind answers `forge.ErrNoAutoMerges` for such a project.
Bot PRs on Gitea are therefore not held: one with a scheduled merge still merges during a `ci` or `release` hold. The
deps module of [ADR-0011](../adr/0011-input-modules.md), which is to gate bot PRs, is designed but not built.

`OpenBranch(repo, base, branch)` handles a `PUSHED <branch>` (SCENARIOS GT-1): a branch outside
`[A-Za-z0-9._/-]`, with `..`, a leading `-` or `/`, a trailing `/`, or the base itself is refused before any call.
An open PR whose head is the branch is reused. If the open PRs cannot be listed, it is an error and no PR is
opened. Otherwise the commits come from `GET repos/R/compare/base...branch` (Gitea 1.22 or later; it lists them
newest first); the title is the oldest commit's subject, the body lists every subject with its body below, and
ends with `Opened by fanin.`. No commits beyond the base is `ErrInvalidRequest`.

## Tokens (SCENARIOS GT-10)

`forge.Redact` replaces GitHub tokens (`gh?_…`, `github_pat_…`), `Authorization` header values, `token=` style
parameters and URL credentials with `[REDACTED]`. The GitHub client redacts the `gh` stderr it puts into errors
and never wraps the `runtime.ExitError` (its argv and stderr would reach callers raw); other runner errors are
wrapped by `forge.RedactError`, which redacts the text and keeps the chain for `errors.Is`. Retry log lines carry
only the redacted error.

## Redaction of posted text (SCENARIOS FG-1)

`forge.Scrubber` filters what fanin posts: the PR title and body of `Open`, the body of `PostComment` and the
description of `PostStatus`, in both clients. It replaces absolute paths with two segments or more (`<path>`),
`~/` paths (`<home>`), `file://` URLs (`<file-url>`), private IPv4 addresses (`<private-ip>`) and the configured
host names (`<host>`, case-insensitive, also inside links); then the configured patterns run in order. http(s)
links, relative paths and one-segment words such as `/pr-review` stay. A path is recognised after the start of
the text, whitespace or one of `"'`(\[<=,;:`, so the path part of a link is never one. The operator sets hosts and
patterns under `redaction:` in `fanin.yaml`; `fanind` builds one `Scrubber` for every forge client. A client
built without one uses `forge.DefaultScrubber`, so no client posts unfiltered text. This is separate from
`forge.Redact`, which removes secrets.

`forge.Secret` prints, logs and marshals (JSON, text, YAML) as `[REDACTED]`, and an unexported `Secret` field
prints as a pointer, so neither logs nor config dumps carry the Gitea token. The Gitea client scrubs the literal
token and every `Redact` pattern from answer bodies and transport errors before they enter an error or a log
line.

## Closing the PR of an ended task (SCENARIOS PC-1 to PC-5)

`forge.PRCloser.ClosePR` posts a comment and closes the PR without merging; the branch stays (`gh pr close` without
`--delete-branch`; on Gitea a comment, then `state: closed`). `internal/prclose` decides which PRs to close: an open
PR belongs to a task when its number is the task's `pr`, or its head branch is the task's `branch` or the branch of one of
its runs. It is closed when every task that owns it is cancelled, done or superseded and none is live; a failed task
without replacement may be retried and keeps its PR. A replacement (the end of the `superseded_by` chain) that owns
the same PR or branch is live, so the PR stays open. The comment reads `Closed by fanin: task <id> ended as <state>
without a merge (<reason>). Replaced by task <id>. The branch <branch> is kept.`

The owner service runs the sweep for the task's project right after a cancel; fanind also sweeps every
`loop: fanin` project at start and every 10 minutes, which closes the PRs of tasks that ended before, or that fanind
superseded itself. A sweep of a project without an ended task reads nothing from the forge. A failed close is logged and retried at the next sweep. Decision: the sweep closes by default;
`Sweep` with `closeThem` false only reports.
