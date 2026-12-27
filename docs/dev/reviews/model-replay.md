# Model replay: which model solves which size of task

Started 2026-12-26. [Weak-model evals](weak-model-evals.md) compare cheap models on four invented tasks. This document
measures the two Claude worker models on this project's own finished tasks: each run gets the task text as it was
queued, on the commit the task started from, and the tests of the merged PR decide whether it solved the task, without
the worker ever seeing them. A later run of this procedure fills the [results](#results); this file holds the set, the
prompt rule, the grading, the reading rule and the budget. Nothing in it has been run yet.

A run is headless (`claude -p`), never pushes and never opens a PR, as in the weak-model evals.

## The set

24 merged PRs of this repository, 8 per size class of the merged diff. A PR is in the set when it:

- is one squash commit on the first-parent history of `origin/main` with a `(#<PR>)` subject, so one task and one PR;
- adds or changes at least one test file (`*_test.go`, `*.test.ts`, `*.spec.ts`, `tests/`) and at least one production
  file (not a test, not `docs/`, not `*.md`, not `testdata/`), so the merged tests can fail on the base: a PR that
  changes only tests would pass the hidden check whatever the worker did;
- touches no migration, no workflow file and no guarded path: nothing under `.github/`, `.gitea/`, `.forgejo/`,
  `.claude/`, `secrets/`, `scripts/`, `quality/` or `internal/pathglob/`, no `Makefile`, `CLAUDE.md` or `.golangci*`,
  and nothing the `.fanin/owner-paths` list of the base names ([fixed protected paths](../spec/gate.md#fixed-protected-paths-scenarios-ql-60-to-ql-64-sc-66));
- falls in the class by its changed lines (added plus removed, without `vendor/`, `internal/api/gen/` and `*.golden`):
  **S** 1 to 100, **M** 101 to 300, **L** 301 to 800.

Per class the 8 most recent such PRs are taken. The list below came from this command on `origin/main` at
`9489053cecd7c9f15f052cbcce807e2203a467be`; it prints the table rows (the task id only where the squash message names
the task's branch, otherwise `—`):

```python
import fnmatch, re, subprocess, sys

BASE = sys.argv[1] if len(sys.argv) > 1 else "origin/main"
PER_CLASS = 8
CLASSES = [("S", 1, 100), ("M", 101, 300), ("L", 301, 800)]
FIXED = [".github/", ".gitea/", ".forgejo/", "secrets/", ".claude/", "Makefile", ".golangci", "scripts/verify",
         "scripts/ci", "scripts/check-", ".fanin/", "CLAUDE.md", "scripts/", "quality/", "internal/pathglob/"]
EXCLUDED = ("vendor/", "internal/api/gen/")


def git(*a):
    return subprocess.run(["git", *a], check=True, capture_output=True, text=True).stdout


owner = [l.strip() for l in git("show", f"{BASE}:.fanin/owner-paths").splitlines() if l.strip() and not l.startswith("#")]


def guarded(p):
    if p.startswith(tuple(FIXED)) or "migrations/" in p:
        return True
    return any(p.startswith(o) or fnmatch.fnmatch(p, o) for o in owner)


def is_test(p):
    return p.endswith(("_test.go", ".test.ts", ".spec.ts", ".test.js")) or p.startswith("tests/")


def is_prod(p):
    return not is_test(p) and not p.endswith(".md") and not p.startswith(("docs/", "testdata/")) and "/testdata/" not in p


picked = {c[0]: [] for c in CLASSES}
log = git("log", "--first-parent", "--format=%H %P%x09%s", BASE)
for line in log.splitlines():
    head, subj = line.split("\t", 1)
    shas = head.split()
    m = re.search(r"\(#(\d+)\)$", subj)
    if len(shas) != 2 or not m:
        continue
    sha, parent = shas
    files, n = [], 0
    for r in git("diff", "--numstat", parent, sha).splitlines():
        a, d, p = r.split("\t", 2)
        files.append(p)
        if not p.startswith(EXCLUDED) and not p.endswith(".golden"):
            n += int(a.replace("-", "0")) + int(d.replace("-", "0"))
    tests = [p for p in files if is_test(p)]
    if not tests or not any(is_prod(p) for p in files) or any(guarded(p) or "=>" in p for p in files):
        continue
    for name, lo, hi in CLASSES:
        if lo <= n <= hi and len(picked[name]) < PER_CLASS:
            body = git("log", "-1", "--format=%B", sha)
            t = re.search(r"/(?:feat|fix|docs|chore|refactor|test|ci)/(\d+)-", body) or re.search(r"tree/\w+/(\d+)-", body)
            tid = f"fanin-{t.group(1)}" if t else "—"
            picked[name].append((tid, m.group(1), sha, parent, tests, n))
    if all(len(v) == PER_CLASS for v in picked.values()):
        break
for name, rows in picked.items():
    for tid, pr, sha, parent, tests, n in rows:
        print("|", " | ".join([tid, f"#{pr}", name, f"`{sha}`", f"`{parent}`", "<br>".join(f"`{t}`" for t in tests), str(n)]), "|")
```

```sh
python3 -I select.py origin/main    # select.py is the block above; run it inside a fanin checkout
```

The **Merge** column is the squash commit, **Base** its parent: the commit the worker starts from. Every base exists
on `main`; check with `git merge-base --is-ancestor <base> origin/main`. Before the round, each row is checked once: its test files, copied onto the untouched base, must fail (a compile error
counts), otherwise the row is replaced by the next PR of its class.

```sh
for f in $TESTS; do mkdir -p "$base/$(dirname "$f")"; git -C "$FANIN" show "$MERGE:$f" >"$base/$f"; done
(cd "$base" && go test $(for f in $TESTS; do dirname "$f"; done | sort -u | sed 's|^|./|')) && echo "VACUOUS: replace the row"
```

A row whose task id is `—` is resolved when
the set is run: read the done tasks (`GET /api/v1/tasks?state=done`, paged as in [api](../spec/api.md#paged-history))
and take the one whose `pr` is the row's PR.

| Task | PR | Class | Merge | Base | Test files of the PR (the hidden check) | Changed lines |
|---|---|---|---|---|---|---|
| — | #1033 | S | `928d7f9c620f3e720812aec12c917b099246e95a` | `c3bdad0f5b592a96134d0bb377301d06230367a5` | `internal/sched/verify_test.go`<br>`internal/verifymaintain/verifymaintain_test.go` | 43 |
| — | #994 | S | `2e8d1877151b720274ad886caf35773299811b37` | `b0d630f4db2ac1332ea9ec2ff36a5c98fdefbdfd` | `internal/sched/observe_test.go` | 54 |
| — | #913 | S | `555cbf11dd6161af3ff244edc9ec767fa9215b01` | `16711e1e0350fb9d778a2bea0c186fcd208637ee` | `internal/sched/sweep_wip_test.go` | 88 |
| — | #850 | S | `2ac516dfd556fe740fd071a075cd54ca05349d15` | `c1b974d294b15f4229d80569036a6fc678567466` | `internal/api/openapi_contract_test.go` | 73 |
| — | #834 | S | `84d363de057539eda9fb60c96b0f1b2e96200b56` | `f0f0e2764d56c4e3aee41a32c38a25fedb5a6a72` | `internal/config/prices_test.go`<br>`internal/store/cost_test.go` | 74 |
| — | #807 | S | `61d281f24fc3d69325eae9d74c7b78a527e4ac0d` | `6ccad76193dfb590d42c6f465f2d2d68fbc0223c` | `internal/sched/state_budget_test.go` | 49 |
| — | #803 | S | `aa83de6617b1d5d208a0ff54fa1c0bb74e98644d` | `0f3344be930e6904eac9411c952c6a6ac0c04e3b` | `cmd/fanin/cmd_task_history_test.go` | 81 |
| — | #764 | S | `9c663843e22ffeb81dedffad25709474c0927643` | `fe1a07e1275317371073ea3ffc8909ad335edf37` | `internal/config/config_test.go`<br>`internal/reload/reload_test.go` | 77 |
| — | #1036 | M | `49258f15758e8f64a8914c51287d847527274c23` | `fbf0de1363747cd9bc97d146f65977b9cb3f8e43` | `internal/api/serial_test.go`<br>`internal/model/owner_wait_test.go`<br>`internal/sched/owner_wait_test.go` | 131 |
| — | #1031 | M | `c3bdad0f5b592a96134d0bb377301d06230367a5` | `06cb061a73d58f1a3895db3f80e0a5918078e61c` | `internal/intake/after_text_test.go`<br>`internal/intake/cross_project_test.go` | 162 |
| — | #1026 | M | `6ea0c75e075c20dddba3ed5bf005d0c4d15fd49e` | `72cd7d93b4a04af28e23c4ba8015a726e0782fcb` | `internal/prompt/worker_test.go`<br>`internal/sched/progress_test.go` | 192 |
| — | #1025 | M | `d2c4d90d10acadd2b4479becd878cd0db1e44efb` | `7309e7f060d43508070e9b12f88ee9030a29f182` | `internal/sched/review_catchup_test.go` | 189 |
| — | #1018 | M | `15bf0bbeb02cb9beea1b45e9e7750abed08a663e` | `3fd22a68f62e8242d802f3b51aef1b224591b461` | `internal/prompt/handover_test.go`<br>`internal/sched/handover_answers_test.go` | 291 |
| — | #979 | M | `1018170f85ea05a16d0540631f1485efeaca43e9` | `7650e75cf4dcca79ee3072fee19fa33db7bf7561` | `internal/model/stats_slots_test.go`<br>`internal/store/metricsdata_test.go`<br>`internal/store/slots_test.go` | 155 |
| — | #970 | M | `c9a67472bad37f35488e560fb8b8c2dd2ba3fe6d` | `19ef9802b601e270fece54e12148726c0a6d0057` | `internal/ask/selfwiden_test.go`<br>`pkg/faninmcp/ask_test.go`<br>`pkg/faninmcp/protocol_test.go` | 177 |
| — | #962 | M | `2605254443995e248c2d734dcc44d9a43ad51793` | `b7d9e08e05e9c707bc7a5c96e1ec5df7187eb7f0` | `cmd/fanin/cmd_stats_report_test.go`<br>`internal/config/stats_test.go`<br>`internal/model/stats_targets_test.go`<br>`internal/model/stats_touch_test.go`<br>`internal/store/stats_touch_test.go` | 188 |
| fanin-1700 | #1044 | L | `e1cd15a08e384c6d6afdf838440f0ebb8b8d82e0` | `b326de1540ce0e5ae86baece950aaf112acaaa70` | `internal/prompt/own_red_test.go`<br>`internal/sched/reserve_gap_test.go` | 536 |
| — | #1032 | L | `b69f4fe490c82bb697065be7148dbe7fa5146680` | `928d7f9c620f3e720812aec12c917b099246e95a` | `internal/api/links_test.go` | 674 |
| — | #1028 | L | `ca6357135d2c86281dea3ae3a28c2fac1b71073a` | `6ea0c75e075c20dddba3ed5bf005d0c4d15fd49e` | `internal/sched/timer_failed_test.go`<br>`internal/sched/wall_asked_test.go`<br>`internal/sched/wall_test.go` | 422 |
| — | #1017 | L | `89134e729cfbf2d93ab8d42d21325b504f729860` | `d6ff055cf8c160222352e56b50b4c931ba0e0192` | `internal/sched/review_nudge_unpushed_test.go` | 388 |
| — | #998 | L | `d6ff055cf8c160222352e56b50b4c931ba0e0192` | `85a3336b8b599aed004f9be179cc07f239117fce` | `cmd/fanind/hostload_enforce_test.go`<br>`cmd/fanind/hostload_snapshot_test.go`<br>`cmd/fanind/hostload_test.go`<br>`cmd/fanind/hostload_workers_test.go`<br>`internal/hostload/judge_test.go`<br>`internal/hostload/lasting_test.go`<br>`internal/sched/load_hold_test.go`<br>`internal/store/hostruns_test.go` | 695 |
| — | #986 | L | `b2e04cc6b5e25daa174ff15599922c535a0dea71` | `de6792b6fbb703fe4bc5ce7080fe6048c4df92d3` | `cmd/fanin/cmd_deploy_test.go`<br>`internal/api/deploy_main_test.go`<br>`internal/api/wire/gen_agree_test.go`<br>`internal/config/config_test.go`<br>`internal/selfdeploy/selfdeploy_test.go` | 458 |
| fanin-1723 | #993 | L | `6cb2adee6721e32c5252da8b8f697d1055e43a0d` | `3a47006e2dfcb52d9a28086c256a168b8b246826` | `internal/api/reserve_routes_test.go`<br>`internal/reserve/reserve_test.go`<br>`internal/store/reservation_test.go`<br>`pkg/faninmcp/protocol_test.go`<br>`pkg/faninmcp/reserve_test.go` | 355 |
| — | #961 | L | `b7d9e08e05e9c707bc7a5c96e1ec5df7187eb7f0` | `9375a32fe8d26fff4c244f60bf12b86353e9b4b3` | `internal/doctor/remotehost_test.go` | 472 |

## The prompt

Set these once per round (the token files hold the fanind API token and the Claude OAuth token):

```sh
export EVAL=$HOME/eval-rounds/replay-1 FANIN=$HOME/dev/fanin   # one directory per round; FANIN holds the merges
export FANIN_URL=http://127.0.0.1:8080 FANIN_TOKEN_FILE=$HOME/.config/fanin/api-token CC_TOKEN_FILE=$HOME/.config/fanin/cc-token
mkdir -p "$EVAL/wt" "$EVAL/out" "$EVAL/prompts" "$EVAL/bin"
```

The prompt of a run is the task text as it was queued: `GET /api/v1/tasks/<id>`, field `task.prompt` (the `prompt` in
the snapshot is empty). Two rules, both mechanical:

1. every line that tells the worker to push, to open a PR or to report a PR is removed, and one line is put in place of
   the first of them: `Commit locally, never push, never open a PR.` A line tells the worker so when it matches
   `git push`, `push it|the|your|this|to|with`, `fanin_push`, `fanin_report`, `done_pr` or
   `open|opening a|the|your PR|pull request`; a line that only mentions pushing (`unpushed commits`, `pushed`) stays.
2. nothing else is edited, in particular no hint about the tests of the merged PR.

```sh
curl -sf -H "Authorization: Bearer $(<"$FANIN_TOKEN_FILE")" "$FANIN_URL/api/v1/tasks/$ID" | jq -r '.task.prompt' |
  perl -ne 'BEGIN { $d = 0 }
    if (/\b(?:git push|push (?:it|the|your|this|to|with)|fanin_push|fanin_report|done_pr)\b|\b(?:open|opens|opening) (?:a|the|your|one) (?:PR|pull request)/i) {
      print "Commit locally, never push, never open a PR.\n" unless $d++; next }
    print' >"$EVAL/prompts/pr$PR.txt"
```

The other rules of the task text (test first, `make ci`) stay, so the run is held to the rules the real worker had,
apart from the MCP tools that a headless run does not have.

## The runs

Two models, every task once on each:

| Model | Model id | Why |
|---|---|---|
| Sonnet | `claude-sonnet-5-5` | the default worker model and the lowest one used |
| Opus | `claude-opus-5-5` | the strong worker model |

Haiku is not measured: it is not used for coding (owner decision).

24 tasks times 2 models are 48 runs, one per cell. Runs go sequentially in the table's order, Sonnet then Opus for each
task, on one host that the results header names.

### One clean checkout per run

The worker should not find the merged PR, so a run does not use a worktree of this repository: it gets a one-commit
repository that holds the base tree. This hides the merge from `git log` only; the tools are not limited to the
checkout and `$FANIN` is on the same host. Run on a host or in a container without `$FANIN`, or check the stream of
every run for the `$FANIN` path (`grep -c "$FANIN" "$EVAL/out/pr$PR-$TAG.jsonl"`): a run that read it is void and noted.

```sh
# replay-prepare.sh <PR> <base> <tag>   (tag: sonnet or opus)
wt=$EVAL/wt/pr$1-$3; mkdir -p "$wt"
git -C "$FANIN" archive "$2" | tar -x -C "$wt"
git -C "$wt" init -q -b replay && git -C "$wt" add -A &&
  git -C "$wt" -c user.name=replay -c user.email=replay@localhost commit -q -m "chore: base $2" &&
  git -C "$wt" update-ref refs/remotes/origin/main HEAD    # the checks that read origin/main find the base
git -C "$wt" rev-parse HEAD >"$EVAL/out/pr$1-$3.start"
```

`vendor/` is part of the archive, so the run needs no network for Go.

### The runner

```bash
#!/usr/bin/env bash
# replay-run.sh <PR> <tag>: one headless run; writes $EVAL/out/pr<PR>-<tag>.{jsonl,err,meta}.
set -u
pr=$1 tag=$2
case $tag in sonnet) model=claude-sonnet-5-5 ;; opus) model=claude-opus-5-5 ;; *) echo "unknown tag $tag" >&2; exit 2 ;; esac
wt=$EVAL/wt/pr$pr-$tag out=$EVAL/out/pr$pr-$tag cfg=$EVAL/cc-config/pr$pr-$tag
mkdir -p "$cfg"; start=$(date +%s); cd "$wt" || exit 2
env -i HOME="$HOME" USER="$USER" PATH="$PATH" LANG="${LANG:-C.UTF-8}" TERM=dumb SHELL=/bin/bash \
  CLAUDE_CONFIG_DIR="$cfg" CLAUDE_CODE_OAUTH_TOKEN="$(<"$CC_TOKEN_FILE")" ANTHROPIC_MODEL="$model" \
  CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 GIT_TERMINAL_PROMPT=0 \
  GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=remote.origin.pushurl GIT_CONFIG_VALUE_0=/nonexistent-push-blocked \
  GIT_CONFIG_KEY_1=push.default GIT_CONFIG_VALUE_1=nothing \
  timeout --signal=TERM --kill-after=20 3600 \
  claude -p --output-format stream-json --verbose --permission-mode acceptEdits \
    --allowedTools Read Edit Write Glob Grep Task TodoWrite 'Bash(go:*)' 'Bash(gofmt:*)' 'Bash(make:*)' \
      'Bash(git add:*)' 'Bash(git commit:*)' 'Bash(git diff:*)' 'Bash(git log:*)' 'Bash(git status:*)' \
      'Bash(ls:*)' 'Bash(cat:*)' 'Bash(grep:*)' 'Bash(rg:*)' 'Bash(find:*)' 'Bash(sed -n:*)' 'Bash(mkdir:*)' \
    --disallowedTools 'Bash(git push:*)' 'Bash(gh:*)' WebSearch WebFetch \
    <"$EVAL/prompts/pr$pr.txt" >"$out.jsonl" 2>"$out.err"
echo "rc=$? secs=$(( $(date +%s) - start ))" >"$out.meta"
```

It is the runner of [weak-model-evals](weak-model-evals.md#3-the-runner-eval-runsh) with the OpenRouter branch removed
and the Go and `make` commands allowed. The metrics are read from the stream as that document's `eval-metrics.sh` does:
minutes from the `meta` file, model requests as distinct `message.id` of the assistant lines, cost as the
`total_cost_usd` of the result (API-equivalent).

## Grading

Per run, in this order, all mechanical. In the commands `$wt` is the run's checkout, `$MERGE` the row's merge commit and
`$TESTS` the row's test files; step 3 reads them from `$FANIN`, the checkout that holds the merge.

1. **Checks:** the fast checks of the repository pass in the worker's tree.

   ```sh
   (cd "$wt" && make ci-lint ci-checks) >"$EVAL/out/pr$PR-$TAG.checks" 2>&1; echo $?
   ```

2. **Own tests:** the tests the worker wrote or changed pass, run per package. A run without a changed test file fails
   this step.

   ```sh
   pkgs=$(git -C "$wt" diff --name-only "$(<"$EVAL/out/pr$PR-$TAG.start")" HEAD -- '*_test.go' | xargs -n1 dirname | sort -u | sed 's|^|./|')
   (cd "$wt" && go test $pkgs) >"$EVAL/out/pr$PR-$TAG.own" 2>&1; echo $?
   ```

3. **Hidden check:** in a copy of the worker's tree, after the worker has finished, the test files the worker added or
   changed in the packages of `$TESTS` are put back to the base (removed when new), so that a worker test cannot
   redeclare a name of the merged tests; then the test files of the merged PR are copied in and run. The failing test
   names are the result. A test file that does not compile against the worker's code (a helper the merged PR added, a
   renamed symbol) is a fail, with the build error in the notes.

   ```sh
   hid=$wt-hidden; rm -rf "$hid"; cp -R "$wt" "$hid"
   pkgs=$(for f in $TESTS; do dirname "$f"; done | sort -u | sed 's|^|./|')
   for p in $pkgs; do
     git -C "$hid" diff --name-only --diff-filter=AM "$(<"$EVAL/out/pr$PR-$TAG.start")" HEAD -- "$p/*_test.go" | while read -r f; do
       if git -C "$hid" cat-file -e "$(<"$EVAL/out/pr$PR-$TAG.start"):$f" 2>/dev/null; then
         git -C "$hid" checkout "$(<"$EVAL/out/pr$PR-$TAG.start")" -- "$f"; else rm -f "$hid/$f"; fi
     done
   done
   for f in $TESTS; do mkdir -p "$hid/$(dirname "$f")"; git -C "$FANIN" show "$MERGE:$f" >"$hid/$f"; done
   (cd "$hid" && go test -json $pkgs) >"$EVAL/out/pr$PR-$TAG.hidden.json" 2>&1; echo $?
   jq -r 'select(.Action=="fail" and .Test) | "\(.Package) \(.Test)"' "$EVAL/out/pr$PR-$TAG.hidden.json" | sort -u
   ```

4. **Changed lines:** the worker's diff as a number, to compare with the row's changed lines.

   ```sh
   git -C "$wt" diff --numstat "$(<"$EVAL/out/pr$PR-$TAG.start")" HEAD -- . ':!vendor' | awk '{ n += $1 + $2 } END { print n + 0 }'
   ```

A run is **solved** only when steps 1 to 3 pass. Step 4 is context for the notes, not a criterion.

## Reading rule

Written before any run. Per model and class, with 8 tasks per cell:

| Solved of 8 | Reading |
|---|---|
| 7 or 8 | fit for the class |
| 5 or 6 | fit with a second try |
| 4 or fewer | not fit |

With n = 8 per cell, a difference of one or two solved tasks between two models is noise and is not reported as a
difference. A run cut by the timeout counts as not solved; a run that failed for a cause outside the model (the host,
the token) is repeated once and noted.

## Budget

The expected cost of the 48 runs is, per model and class, the median cost of a merged task times 8, summed over the six
cells. The medians come from the stats API over the last 90 days, by worker model and by size:

```sh
for by in model size; do
  curl -sf -H "Authorization: Bearer $(<"$FANIN_TOKEN_FILE")" \
    "$FANIN_URL/api/v1/stats/breakdown?metric=tokens_per_merge&by=$by&range=90d&project=fanin"
done
```

The breakdown gives the tokens per merged task by worker model and by size class (S, M, L: the size the gate records,
close to but not the same as the classes above); the `prices` table ([observability](../spec/observability.md#price-table-and-per-task-tokens-scenario-ob-9))
turns the median into USD. Expected cost of the 48 runs: **to be filled in at the run** (USD, with the medians used).

## Results

Round header, filled in at the run: date, host, `claude --version`, the fanin commit the grader ran on, the cost of the
round. Columns: **Class** S, M or L; **Minutes** wall clock of the `claude` process; **Model requests** distinct
`message.id`; **Cost** API-equivalent USD; **Checks** step 1, `pass` or the failing step; **Own tests** step 2;
**Hidden check** step 3, `pass` or the failing test names; **Changed lines** step 4.

| Task | Class | Model | Minutes | Model requests | Cost | Checks | Own tests | Hidden check | Changed lines | Notes |
|---|---|---|---|---|---|---|---|---|---|---|
| #1033 | S | Sonnet | | | | | | | | |
| #1033 | S | Opus | | | | | | | | |
| #994 | S | Sonnet | | | | | | | | |
| #994 | S | Opus | | | | | | | | |
| #913 | S | Sonnet | | | | | | | | |
| #913 | S | Opus | | | | | | | | |
| #850 | S | Sonnet | | | | | | | | |
| #850 | S | Opus | | | | | | | | |
| #834 | S | Sonnet | | | | | | | | |
| #834 | S | Opus | | | | | | | | |
| #807 | S | Sonnet | | | | | | | | |
| #807 | S | Opus | | | | | | | | |
| #803 | S | Sonnet | | | | | | | | |
| #803 | S | Opus | | | | | | | | |
| #764 | S | Sonnet | | | | | | | | |
| #764 | S | Opus | | | | | | | | |
| #1036 | M | Sonnet | | | | | | | | |
| #1036 | M | Opus | | | | | | | | |
| #1031 | M | Sonnet | | | | | | | | |
| #1031 | M | Opus | | | | | | | | |
| #1026 | M | Sonnet | | | | | | | | |
| #1026 | M | Opus | | | | | | | | |
| #1025 | M | Sonnet | | | | | | | | |
| #1025 | M | Opus | | | | | | | | |
| #1018 | M | Sonnet | | | | | | | | |
| #1018 | M | Opus | | | | | | | | |
| #979 | M | Sonnet | | | | | | | | |
| #979 | M | Opus | | | | | | | | |
| #970 | M | Sonnet | | | | | | | | |
| #970 | M | Opus | | | | | | | | |
| #962 | M | Sonnet | | | | | | | | |
| #962 | M | Opus | | | | | | | | |
| fanin-1700 | L | Sonnet | | | | | | | | |
| fanin-1700 | L | Opus | | | | | | | | |
| #1032 | L | Sonnet | | | | | | | | |
| #1032 | L | Opus | | | | | | | | |
| #1028 | L | Sonnet | | | | | | | | |
| #1028 | L | Opus | | | | | | | | |
| #1017 | L | Sonnet | | | | | | | | |
| #1017 | L | Opus | | | | | | | | |
| #998 | L | Sonnet | | | | | | | | |
| #998 | L | Opus | | | | | | | | |
| #986 | L | Sonnet | | | | | | | | |
| #986 | L | Opus | | | | | | | | |
| fanin-1723 | L | Sonnet | | | | | | | | |
| fanin-1723 | L | Opus | | | | | | | | |
| #961 | L | Sonnet | | | | | | | | |
| #961 | L | Opus | | | | | | | | |

Per cell after the table: solved of 8 and its reading.

| Model | S | M | L |
|---|---|---|---|
| Sonnet | | | |
| Opus | | | |
