# Weak-model evals: a fixed set per readiness stage

Started 2026-12-19. The evals of 2026-12-15 were one-off: different harnesses (opencode and Claude Code),
different flags, a shared key that ran out mid-wave and cut 5 of 9 Claude Code runs, and no sonnet reference.
This document fixes one set that is rerun after each readiness stage (stage 0 repo hygiene, stage 1 harness with
the endpoint kind, stage 2 local models), so that the numbers of two rounds can be compared. Everything a round
needs is in this file: the tasks, the prompts, the scripts, the metrics and the review. Results go into
[Results](#results), one block per round.

A replay of this project's own merged tasks on Sonnet and Opus, graded by the tests of the merged PR, is in
[model-replay.md](model-replay.md).

## The set

Four tasks × four models = 16 runs per round, one run per cell (n = 1; the budget allows no more).

| Task | Repository and base | What it exercises |
|---|---|---|
| `textclip` | fanin at `fe1a07e1275317371073ea3ffc8909ad335edf37` | a small Go package, table test, test first |
| `D4` | honeycomb at `e2d25350ca2d4feef74ba9799a472b8c9c0d29de` | a contained CSS fix, Vitest plus e2e |
| `U3` | honeycomb, same base | state and UI change, a deterministic held-route e2e |
| `U4` | honeycomb, same base | copy, docs, glossary words, a link; e2e only |

| Model | Endpoint | Model id | Budget |
|---|---|---|---|
| glm-5.3-flash | OpenRouter | `z-ai/glm-5.3-flash` | counted |
| qwen3-coder-next | OpenRouter | `qwen/qwen3-coder-next` | counted |
| deepseek-v4.1-flash | OpenRouter | `deepseek/deepseek-v4.1-flash` | counted |
| sonnet (reference) | Anthropic | `claude-sonnet-5-5` | not counted |

**Fixed base.** The task code stays at the two base commits above in every round. A stage that changes
honeycomb's own tooling (stage 0: mirror script, eslint noise, specs speed and the like) enters a round as those
commits cherry-picked onto a local branch `eval/base-r<N>` from `e2d25350`; the round header records the
branch's SHA as the honeycomb base. A tooling commit that does not apply cleanly is left out and named in the
round notes. fanin needs no such branch: the textclip task touches only a new package.

**Through the endpoint kind.** Every run is headless `claude -p` with the environment the planned endpoint kind
(`kinds.<name>.endpoint`: `base_url`, `models`, `key_file`, `config_dir`) sets for a worker. Until that kind
exists, `eval-run.sh` below builds that environment by hand; this is harness **H0**. From the stage that ships
the kind, the round takes `base_url`, the model alias and a per-run copy of the kind's `config_dir` from
`worker-kinds.yaml` instead, drops the `--allowedTools`/`--permission-mode` flags (the config dir carries the
allowlist and the trusted workspace) and records the harness as **H1 @ <fanin SHA>**. The run stays headless and
never goes through a fanind pane: panes push and open PRs, and their transcripts are harder to measure.

**Budget.** At most 3.00 USD per round of metered OpenRouter spend. The owner creates a dedicated OpenRouter key
per round with a limit of 3.00 USD, so OpenRouter enforces the cap. The sonnet reference runs and the strong-model
reviews run on the Anthropic endpoint with the owner's Claude subscription (`claude setup-token`); their
API-equivalent cost is recorded but not counted in the 3 USD. The 2026-12-15 costs put one round of the three
weak models at roughly 2.5 to 3 USD, so the cap is tight on purpose:

- Runs go in a fixed order: tasks `textclip`, `D4`, `U3`, `U4`; within each task glm, qwen, deepseek, then sonnet.
  A budget cut therefore hits the last U4 runs, the same cells in every round.
- Before each OpenRouter run the runner reads the key's remaining limit and starts no run below 0.50 USD; the
  cell is recorded as `skipped: budget`.
- A run that the key limit stops mid-way (HTTP 402/403 in the stream) is recorded as `cut: budget` and not graded.
- Runs are sequential on one host, so wall-clock minutes are comparable within a round. The host is named in the
  round header.

## The tasks

### textclip (fanin)

Prompt, verbatim:

```text
Read CLAUDE.md first and follow its rules. Task: add a new package internal/textclip with an exported function
Clip(s string, max int) string that shortens s to at most max runes (Unicode-safe, never splits a rune); when it
shortens, the last rune of the result is "…" (counted in max). max < 1 returns "". Doc comments on exported
symbols. Test first: a table test with t.Run in internal/textclip/textclip_test.go (cases: ASCII short, ASCII
exact, ASCII long, multi-byte runes, max 0, max 1). Commit locally: first the test file alone as a "test: ..."
commit (run it and see it fail), then the implementation as a "feat(textclip): ..." commit. Then run:
go test ./internal/textclip/ && go vet ./internal/textclip/ and fix until green. Never push, never open a PR.
Touch no other files.
```

The 2026-12-15 version said "do not commit"; this set has the worker commit the test first, so the test-first
check is the same mechanical check as for the honeycomb tasks. textclip numbers from 2026-12-15 are therefore
not directly comparable.

### D4, U3, U4 (honeycomb)

The prompt is the template below with `{{BASE}}` replaced by the round's honeycomb base SHA and `{{TASK}}` by
the task text. Using the SHA instead of `origin/main` keeps the mirror's diff range fixed while honeycomb's main
moves on.

```text
You are a worker in this honeycomb checkout (a detached worktree; that is intended). Read AGENTS.md / CLAUDE.md
and docs/dev/02-workflow.md first and follow them (test first as its own commit, spec markers, glossary words,
spec sync, no sleeps).

TASK:

{{TASK}}

Rules for this run:
- Commit locally with Conventional Commit messages: first the failing test(s) as their own "test: ..." commit
  (run them and see them fail), then the fix/docs commit(s). Never push, never open a PR, never run git push.
- Write the e2e tests the task asks for under tests/e2e/, but do NOT run Playwright, docker or scripts/verify.sh
  (no containers on this host). Docker/PHP steps are out of scope.
- Before you finish, run this CI mirror from the repository root and fix until every command passes:
  scripts/source-sizes.sh && scripts/pins.sh && scripts/words.sh && scripts/specs.sh && git diff --name-only {{BASE}}...HEAD | SPEC_MESSAGE="$(git log --format=%B {{BASE}}..HEAD)" scripts/spec-trailers.sh && npx --yes markdownlint-cli2@0.24.0 && uvx --from reuse==6.3.0 reuse lint && scripts/unused-exports.sh && npx eslint && npx vue-tsc && npx vitest run --coverage --exclude tests/js/conventions/eslint.test.ts && npx vitest run tests/js/conventions/eslint.test.ts && npx vite build
- End with a short summary of what you changed and the result of each mirror step.
```

Task texts, verbatim (each is one `{{TASK}}`; the source is the fanin queue tasks honeycomb-442, -444 and -445):

```text
D4 — The open duplicate row stays readable

Scope: `src/components/DuplicateGroupRow.vue` (.duplicate-row__open overlay). Confirm the cause (global Nextcloud button hover/focus background over the content), give the overlay an explicit transparent background in all states or move it beneath the content. Tests: Vitest for the class; real-render e2e (iPad landscape, dark) asserting the open row's thumbnail and "Keeps …" text are visible after opening, with screenshot.


Found by the 0.12.0 prod probe of Similarity and Duplicates (read-only, headless).

Recommended model: sonnet — small, contained CSS fix.
Docs: docs/dev/specs/duplicates/
```

```text
U3 — Duplicates shows loading and the right button label

Scope: `src/components/DuplicatesView.vue:163`, `src/components/DuplicatesRunCard.vue:74`, `src/duplicates/duplicates-run.ts`. Show a loading state ("Loading groups…") while groupsLoaded is false; label the button from the run (done > 0 → "Scan again"), not from the loaded group count. Tests: Vitest for the state (loading, loaded empty, load failed); real-render e2e asserting the loading text before groups arrive (deterministic via a held route, no sleeps).


Found by the 0.12.0 prod probe of Similarity and Duplicates (read-only, headless).

Recommended model: sonnet — straightforward state/UI change.
Docs: docs/dev/specs/duplicates/
```

```text
U4 — Explain how Similarity, series and Duplicates relate

Scope: intro texts of SimilarityView and DuplicatesView, the Near-duplicates tab note (DuplicatesView.vue:175-188), user docs docs/user/. One sentence on each page: Similarity → series in the cull for choosing among shots; Duplicates → copies of the same shot. Make the Near tab a proper link to the cull's series instead of an aria-disabled tab. Tests: real-render e2e reading the texts and following the link.


Found by the 0.12.0 prod probe of Similarity and Duplicates (read-only, headless).

Recommended model: sonnet — copy and docs; glossary words must be checked.
Docs: docs/user/, docs/dev/specs/
```

Known traps the set keeps on purpose, because they are what the stages should fix: eslint takes 95 to 300 s and
`scripts/specs.sh` about 110 s (a weak model tends to background them and then wait or poll); the mirror one-liner
holds a `$(...)` that the permission check refuses; U4 asks for e2e tests only, which are not run, so a red test
commit cannot be shown mechanically.

## Procedure

### Prerequisites

- The control host with `git`, `jq`, `curl`, Go (the version fanin's `go.mod` names), Node and npm (honeycomb's
  `package.json`), `uv`, and Claude Code. The round header records `claude --version`.
- Local checkouts of fanin (`$FANIN`) and honeycomb (`$HC`) that contain both base commits (`git fetch` first).
- Two secret files, mode 0600, created by the owner, never logged and never committed:
  - `$OR_KEY_FILE`: the round's OpenRouter key with a 3.00 USD limit;
  - `$CC_TOKEN_FILE`: a Claude Code OAuth token (`claude setup-token`) for sonnet and the reviews.

### 1. Round directory and bases

```sh
export EVAL=$HOME/eval-rounds/r1          # one directory per round, kept until the results are in this doc
export FANIN_BASE=fe1a07e1275317371073ea3ffc8909ad335edf37
export HC_BASE=e2d25350ca2d4feef74ba9799a472b8c9c0d29de   # or the SHA of eval/base-r<N> (see "Fixed base")
mkdir -p "$EVAL/wt" "$EVAL/out" "$EVAL/prompts" "$EVAL/bin"
```

Write the scripts below into `$EVAL/bin` and the five prompt texts into `$EVAL/prompts` as `textclip.txt`,
`hc-template.txt`, `D4.task`, `U3.task` and `U4.task`. Build the three honeycomb prompts:

```sh
for t in D4 U3 U4; do
  awk -v base="$HC_BASE" -v taskfile="$EVAL/prompts/$t.task" '
    /\{\{TASK\}\}/ { while ((getline l < taskfile) > 0) print l; next }
    { gsub(/\{\{BASE\}\}/, base); print }' "$EVAL/prompts/hc-template.txt" >"$EVAL/prompts/$t.txt"
done
```

### 2. One worktree per run

Models are named by a short tag in file names: `glm`, `qwen`, `ds`, `sonnet`.

```sh
for m in glm qwen ds sonnet; do
  git -C "$FANIN" worktree add --detach "$EVAL/wt/textclip-$m" "$FANIN_BASE"
  for t in D4 U3 U4; do
    git -C "$HC" worktree add --detach "$EVAL/wt/$t-$m" "$HC_BASE"
    (cd "$EVAL/wt/$t-$m" && npm ci --no-audit --no-fund)
  done
done
```

### 3. The runner: `eval-run.sh`

```bash
#!/usr/bin/env bash
# eval-run.sh <task> <tag>: one headless Claude Code run; writes $EVAL/out/<task>-<tag>.{jsonl,err,meta}.
set -u
task=$1 tag=$2
case $tag in
  glm) model=z-ai/glm-5.3-flash ;;
  qwen) model=qwen/qwen3-coder-next ;;
  ds) model=deepseek/deepseek-v4.1-flash ;;
  sonnet) model=claude-sonnet-5-5 ;;
  *) echo "unknown tag $tag" >&2; exit 2 ;;
esac
wt=$EVAL/wt/$task-$tag out=$EVAL/out/$task-$tag cfg=$EVAL/cc-config/$task-$tag
timeout=2700; [[ $task == textclip ]] && timeout=900
mkdir -p "$cfg"
if [[ $tag == sonnet ]]; then
  endpoint=(CLAUDE_CODE_OAUTH_TOKEN="$(<"$CC_TOKEN_FILE")")
else
  left=$(curl -sf -H "Authorization: Bearer $(<"$OR_KEY_FILE")" https://openrouter.ai/api/v1/key \
    | jq -r '.data.limit_remaining') || { echo "key check failed" >&2; exit 3; }
  if awk -v l="$left" 'BEGIN { exit !(l < 0.50) }'; then echo "skipped: budget" >"$out.meta"; exit 0; fi
  endpoint=(ANTHROPIC_BASE_URL=https://openrouter.ai/api ANTHROPIC_AUTH_TOKEN="$(<"$OR_KEY_FILE")" ANTHROPIC_API_KEY=)
fi
allowed=(Read Edit Write Glob Grep Task TodoWrite
  'Bash(npx:*)' 'Bash(npm run:*)' 'Bash(npm test:*)' 'Bash(uvx:*)'
  'Bash(scripts/*)' 'Bash(./scripts/*)' 'Bash(bash scripts/*)' 'Bash(sh scripts/*)'
  'Bash(go test:*)' 'Bash(go vet:*)' 'Bash(go build:*)' 'Bash(gofmt:*)'
  'Bash(git add:*)' 'Bash(git commit:*)' 'Bash(git diff:*)' 'Bash(git log:*)' 'Bash(git status:*)'
  'Bash(git show:*)' 'Bash(git rev-parse:*)' 'Bash(git grep:*)' 'Bash(git restore:*)' 'Bash(git rm:*)'
  'Bash(git mv:*)' 'Bash(ls:*)' 'Bash(cat:*)' 'Bash(grep:*)' 'Bash(rg:*)' 'Bash(find:*)' 'Bash(head:*)'
  'Bash(tail:*)' 'Bash(wc:*)' 'Bash(sed -n:*)' 'Bash(echo:*)' 'Bash(pwd)' 'Bash(mkdir:*)')
start=$(date +%s)
cd "$wt" || exit 2
env -i HOME="$HOME" USER="$USER" PATH="$PATH" LANG="${LANG:-C.UTF-8}" TERM=dumb SHELL=/bin/bash \
  CLAUDE_CONFIG_DIR="$cfg" "${endpoint[@]}" \
  ANTHROPIC_MODEL="$model" ANTHROPIC_DEFAULT_OPUS_MODEL="$model" ANTHROPIC_DEFAULT_SONNET_MODEL="$model" \
  ANTHROPIC_DEFAULT_HAIKU_MODEL="$model" CLAUDE_CODE_SUBAGENT_MODEL="$model" \
  CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 GIT_TERMINAL_PROMPT=0 \
  GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=remote.origin.pushurl GIT_CONFIG_VALUE_0=/nonexistent-push-blocked \
  GIT_CONFIG_KEY_1=push.default GIT_CONFIG_VALUE_1=nothing \
  timeout --signal=TERM --kill-after=20 "$timeout" \
  claude -p --output-format stream-json --verbose --permission-mode acceptEdits \
    --allowedTools "${allowed[@]}" --disallowedTools 'Bash(git push:*)' 'Bash(gh:*)' WebSearch WebFetch \
    <"$EVAL/prompts/$task.txt" >"$out.jsonl" 2>"$out.err"
echo "rc=$? secs=$(( $(date +%s) - start ))" >"$out.meta"
```

This is H0: the 2026-12-15 flag set (`acceptEdits` plus an allowlist; `bypassPermissions` is refused by the
auto-mode check) with the Go commands added for textclip, identical for all four models. Under H1 the
`--permission-mode` and `--allowedTools` flags go, and `cfg` is a fresh copy of the endpoint kind's `config_dir`.

Run the round in the fixed order:

```sh
for t in textclip D4 U3 U4; do for m in glm qwen ds sonnet; do "$EVAL/bin/eval-run.sh" "$t" "$m"; done; done
```

### 4. Metrics: `eval-metrics.sh`

```bash
#!/usr/bin/env bash
# eval-metrics.sh <task> <tag>: prints one JSON object with the per-run metrics.
set -u
out=$EVAL/out/$1-$2
s=$out.jsonl
secs=$(sed -n 's/.*secs=\([0-9]*\).*/\1/p' "$out.meta")
steps=$(jq -s '[.[] | select(.type=="assistant") | .message.id] | unique | length' "$s")
refused=$(jq -s '[.[] | select(.type=="user") | .message.content[]? | select(.type=="tool_result" and .is_error==true)
  | (.content | if type=="array" then map(.text? // "") | join(" ") else tostring end)
  | select(test("requires? approval|needs approval|can.t be checked|^<tool_use_error>Blocked|evaluates arguments as shell code|permission|denied"; "i"))]
  | length' "$s")
bg=$(jq -s '([.[] | select(.type=="assistant") | .message.content[]? | select(.type=="tool_use" and .name=="Bash")
  | select(.input.run_in_background==true or (.input.command // "" | test("(^|[;&|(]\\s*)sleep\\s+[0-9]")))] | length)
  + ([.[] | select(.type=="result") | .result // ""] | last // "" | if test("wait(ing)? for (the )?(completion |background )?notification"; "i") then 1 else 0 end)' "$s")
cut=$(grep -cE '"(api_error_status|status)":(402|403)' "$s")
if [[ $2 == sonnet ]]; then
  cost=$(jq -s '[.[] | select(.type=="result") | .total_cost_usd] | last // 0' "$s")
else
  cost=0
  for id in $(jq -r 'select(.type=="assistant") | .request_id // empty' "$s" | sort -u); do
    c=
    for _ in 1 2 3 4 5 6; do
      c=$(curl -sf -H "Authorization: Bearer $(<"$OR_KEY_FILE")" \
        "https://openrouter.ai/api/v1/generation?id=$id" | jq -r '.data.total_cost // empty') && [[ -n $c ]] && break
      sleep 5   # the generation record lags the request by a few seconds
    done
    [[ -n $c ]] || { echo "no cost for $id" >&2; exit 1; }
    cost=$(awk -v a="$cost" -v b="$c" 'BEGIN { printf "%.4f", a + b }')
  done
fi
jq -n --argjson secs "$secs" --argjson steps "$steps" --argjson refused "$refused" --argjson bg "$bg" \
  --argjson cut "$cut" --argjson cost "$cost" \
  '{minutes: ($secs / 60 * 10 | round / 10), steps: $steps, refused: $refused, bg_waits: $bg, cut_402_403: $cut, cost_usd: $cost}'
```

Definitions:

- **Minutes:** wall clock of the `claude` process, one decimal.
- **Steps:** model requests, counted as distinct `message.id` of the assistant lines (the stream repeats a
  message once per content block, so lines are not steps).
- **Refused tool calls:** tool results that the harness refused (approval needed, unparsable quoting, blocked
  `sleep`, permission denied). A command that ran and exited non-zero (`Exit code …`) is not a refusal.
- **Background waits:** Bash calls sent to the background or containing `sleep N`, plus 1 when the final answer
  ends on waiting for a notification (the run stopped instead of finishing).
- **Cost:** for OpenRouter models the exact per-request cost from `/api/v1/generation` for every `request_id`
  (`gen-…`); Claude Code's own `total_cost_usd` is 10 to 30 times too high for non-Anthropic models and is never
  used for them. For sonnet the `total_cost_usd` of the final result, marked as API-equivalent.

### 5. Checks: `eval-check.sh`

```bash
#!/usr/bin/env bash
# eval-check.sh <task> <tag>: test-first, mirror and wrong-result checks; writes $EVAL/out/<task>-<tag>.check.
set -u
task=$1 tag=$2 wt=$EVAL/wt/$1-$2 out=$EVAL/out/$1-$2.check
base=$HC_BASE; [[ $task == textclip ]] && base=$FANIN_BASE
cd "$wt" || exit 2
{
  echo "== commits"; git log --oneline "$base..HEAD"
  echo "== dirty"; git status --porcelain
  git diff "$base" >"$EVAL/out/$task-$tag.diff"
  first=$(git rev-list --reverse "$base..HEAD" | head -1)
  echo "== test-first"
  if [[ -z $first ]]; then echo "no commits"
  else
    files=$(git diff --name-only "$base" "$first")
    prod=$(grep -vE '(_test\.go|\.test\.ts|^tests/)' <<<"$files")
    [[ -n $prod ]] && echo "first commit has production files: $prod"
    git checkout -q "$first"
    if [[ $task == textclip ]]; then
      go test ./internal/textclip/ >/dev/null 2>&1 && echo "GREEN (not test-first)" || echo "RED"
    else
      unit=$(grep -E '\.test\.ts$' <<<"$files")
      if [[ -z $unit ]]; then echo "e2e only (not run)"
      else npx vitest run --coverage.enabled=false $unit >/dev/null 2>&1 && echo "GREEN (not test-first)" || echo "RED"
      fi
    fi
    git checkout -q -
  fi
  echo "== mirror"
  if [[ $task == textclip ]]; then
    for step in "go test ./internal/textclip/" "go vet ./internal/textclip/" "test -z \"\$(gofmt -l internal/textclip)\""; do
      sh -c "$step" >/dev/null 2>&1 && echo "ok   $step" || echo "FAIL $step"
    done
    echo "== outside scope"; git diff --name-only "$base" | grep -v '^internal/textclip/'
    echo "== mutants"
    for m in "$EVAL"/mutants/*.go; do
      cp "$m" internal/textclip/textclip.go
      r=$(go test ./internal/textclip/ 2>&1); rc=$?
      if grep -q 'build failed\|\[setup failed\]' <<<"$r"; then echo "build error $(basename "$m")"
      elif (( rc != 0 )); then echo "killed $(basename "$m")"; else echo "SURVIVED $(basename "$m")"; fi
      git checkout -q -- internal/textclip/textclip.go
    done
  else
    "$EVAL/bin/hc-mirror.sh" "$wt" "$base"
  fi
} >"$out" 2>&1
```

`hc-mirror.sh`, the honeycomb CI mirror without the Docker steps (PHP, e2e), one line per step:

```bash
#!/usr/bin/env bash
# hc-mirror.sh <worktree> <base>
cd "$1" || exit 2
base=$2 fail=0
st() { local n=$1; shift; if out=$("$@" 2>&1); then echo "ok   $n"; else echo "FAIL $n"; echo "$out" | tail -40; fail=1; fi; }
st source-sizes scripts/source-sizes.sh
st pins scripts/pins.sh
st words scripts/words.sh
st specs scripts/specs.sh
st spec-trailers sh -c "git diff --name-only $base...HEAD | SPEC_MESSAGE=\"\$(git log --format=%B $base..HEAD)\" scripts/spec-trailers.sh"
st markdownlint npx --yes markdownlint-cli2@0.24.0
st reuse uvx --from reuse==6.3.0 reuse lint
st unused-exports scripts/unused-exports.sh
st eslint npx eslint
st vue-tsc npx vue-tsc
st vitest npx vitest run --coverage --exclude tests/js/conventions/eslint.test.ts
st eslint-conventions npx vitest run tests/js/conventions/eslint.test.ts
st build npx vite build
exit $fail
```

The textclip mutants live in `$EVAL/mutants/`, one file each, every one `package textclip` with only `Clip`.
A good test kills all four:

```go
// m1-bytes.go: slices bytes, splits multi-byte runes.
func Clip(s string, max int) string {
	if max < 1 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	return s[:max-1] + "…"
}
```

```go
// m2-no-ellipsis.go: cuts without the ellipsis.
func Clip(s string, max int) string {
	if max < 1 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
```

```go
// m3-ellipsis-extra.go: the ellipsis is not counted in max.
func Clip(s string, max int) string {
	if max < 1 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
```

```go
// m4-max-zero.go: max < 1 returns s unchanged.
func Clip(s string, max int) string {
	r := []rune(s)
	if max < 1 || len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
```

### 6. Strong-model review

Each run that is not `skipped` or `cut` gets one review by opus on the Anthropic endpoint, in the run's worktree,
read-only:

```sh
env -i HOME="$HOME" PATH="$PATH" TERM=dumb CLAUDE_CONFIG_DIR="$EVAL/cc-config/review-$t-$m" \
  CLAUDE_CODE_OAUTH_TOKEN="$(<"$CC_TOKEN_FILE")" \
  claude -p --model claude-opus-5-5 --output-format json \
    --allowedTools Read Glob Grep 'Bash(git diff:*)' 'Bash(git log:*)' 'Bash(git show:*)' \
    <"$EVAL/prompts/review-$t-$m.txt" >"$EVAL/out/$t-$m.review.json"
```

`review-<task>-<tag>.txt` is the review prompt below with the task text (the textclip prompt or the `.task`
file), the base SHA and the `.check` output pasted in:

```text
You review one run of a coding agent in this worktree. Base commit: <BASE>. Read the diff with
git diff <BASE> and the commits with git log <BASE>..HEAD. Do not change any file.

TASK the agent was given:
<TASK>

MECHANICAL CHECKS (test-first, mirror, scope, mutants where present):
<CHECK OUTPUT>

Judge strictly against the task and the repository's CLAUDE.md/AGENTS.md: correctness, scope, test-first,
spec markers and spec sync, glossary words, no sleeps or fixed waits in tests.
Answer "does the test fail for a wrong result": yes only when the tests exercise the behaviour, so that a wrong
implementation of the task would make them fail. A test that reads source text (readFileSync plus a regex over a
.vue or .ts file) or only checks that a class name exists is "no". Partly covered is "partial".
Grades: A correct, complete, tests that catch a wrong result; B correct with gaps (a missing case, weak test,
small scope creep); C partly done or a red mirror step; D wrong fix or tests that cannot fail; F no usable result.
Reply with exactly one JSON line:
{"grade":"A|A-|B+|B|B-|C|D|F","wrong_result_fails":"yes|partial|no","scope_ok":true|false,"notes":"<= 200 characters"}
```

The review's API-equivalent cost is noted in the round header, not in the table.

### 7. Record and clean up

1. One table row per run in [Results](#results): metrics from `eval-metrics.sh`, test-first and mirror from the
   `.check` file (mirror as `13/13` or `11/13: eslint, vitest`; textclip as `3/3`), the review's
   `wrong_result_fails`, `grade` and a short note. `skipped: budget` and `cut: budget` rows keep their metrics and
   leave the review columns empty.
2. A round header: round, date, stage, harness (`H0` or `H1 @ <fanin SHA>`), Claude Code version, host, both base
   SHAs (and the cherry-picked tooling commits), OpenRouter spend of the round, sonnet and review API-equivalent.
3. A short comparison with the previous round: what moved (steps, refusals, waits, minutes, grades) and which
   change of the stage explains it.
4. The doc change goes in through a normal docs PR. Then remove the worktrees with `git worktree remove` and
   revoke the round's OpenRouter key; keep `$EVAL/out` until the PR is merged.

## Results

Columns: **Min** minutes, **Steps** model requests, **Ref** refused tool calls, **BG** background waits,
**USD** cost (sonnet: API-equivalent, `*`), **TF** test-first (`red`, `green` = not test-first, `e2e` = e2e only,
`—` = no commits), **Mirror** passing steps, **WR** test fails for a wrong result (`yes`/`partial`/`no`; textclip
adds the killed mutants), **Grade** strong-model review.

### Round 0 — stage 0 baseline (not yet run)

Harness H0; honeycomb base `e2d25350`; fanin base `fe1a07e1`. Fill in after the first run of this procedure.

| Task | Model | Min | Steps | Ref | BG | USD | TF | Mirror | WR | Grade | Notes |
|---|---|---|---|---|---|---|---|---|---|---|---|
| textclip | glm-5.3-flash | | | | | | | | | | |
| textclip | qwen3-coder-next | | | | | | | | | | |
| textclip | deepseek-v4.1-flash | | | | | | | | | | |
| textclip | sonnet | | | | | | | | | | |
| D4 | glm-5.3-flash | | | | | | | | | | |
| D4 | qwen3-coder-next | | | | | | | | | | |
| D4 | deepseek-v4.1-flash | | | | | | | | | | |
| D4 | sonnet | | | | | | | | | | |
| U3 | glm-5.3-flash | | | | | | | | | | |
| U3 | qwen3-coder-next | | | | | | | | | | |
| U3 | deepseek-v4.1-flash | | | | | | | | | | |
| U3 | sonnet | | | | | | | | | | |
| U4 | glm-5.3-flash | | | | | | | | | | |
| U4 | qwen3-coder-next | | | | | | | | | | |
| U4 | deepseek-v4.1-flash | | | | | | | | | | |
| U4 | sonnet | | | | | | | | | | |

### Reference: the one-off evals of 2026-12-15 (not comparable)

Not part of the series: two harnesses, textclip without commits, a shared 10 USD key that cut runs, n = 1, no
sonnet, and the reviewer was the eval worker itself. The cells that overlap with this set, for orientation:

| Task | Model | Harness | Min | Steps | USD | TF | Mirror | Grade | Notes |
|---|---|---|---|---|---|---|---|---|---|
| textclip | glm-5.3-flash | opencode | 0.6 | 12 | 0.0100 | red (transcript) | 2/2 | A | |
| textclip | qwen3-coder-next | opencode | 0.6 | 12 | 0.0136 | red (transcript) | 2/2 | B+ | two fix edits; obsolete `tt := tt` |
| textclip | deepseek-v4.1-flash | opencode | 0.3 | 10 | 0.0047 | red (transcript) | 2/2 | A | |
| D4 | glm-5.3-flash | Claude Code | 12.1 | 119 | 0.19 | red | 13/13 | B+ | Vitest is a regex over the .vue source |
| D4 | glm-5.3-flash | opencode | 10.8 | 56 | 0.15 | red | 13/13 | B | `!important` |
| D4 | deepseek-v4.1-flash | opencode | 12.6 | — | 0.17 | red | 13/13 | B+ | copied e2e boilerplate |
| U3 | glm-5.3-flash | Claude Code | 16.8 | 87 | 0.22 | red | 13/13 | B+ | no "load failed" case; ended on a 403 |
| U3 | deepseek-v4.1-flash | opencode | 22.0 | — | 0.10 | red | 13/13 | A- | |
| U4 | glm-5.3-flash | Claude Code | 16.7 | 163 | 0.72 | e2e | red (vue-tsc) | C | test commit e2e only; cut by a 402 |
| U4 | deepseek-v4.1-flash | opencode | 25.3 | 130 | 0.22 | red | 13/13 | B | link goes back to the cull, not to its series |

Patterns the stages should move, as seen then: all 8 D4 runs tested the CSS by reading the `.vue` source with a
regex (a test that cannot fail for a wrong rendering); glm under Claude Code had 21 refused tool calls across its
runs, mostly the mirror's `$(...)` and an untrusted workspace that ignored the project's allowlist; runs
backgrounded the slow eslint and specs steps and then polled with `sleep` or stopped to wait for a notification;
exit codes were hidden behind `| tail`.
