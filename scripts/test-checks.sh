#!/usr/bin/env bash
# Negative tests: each check script must fail on a bad input and pass on a good one.
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 2
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
failures=0

expect() { # expect <pass|fail> <name> <command...>
  local want=$1 name=$2
  shift 2
  "$@" >/dev/null 2>&1
  case $? in 0) got=pass ;; 1) got=fail ;; *) got=error ;; esac
  if [ "$got" = "$want" ]; then echo "ok   $name"; else echo "FAIL $name: wanted $want, got $got" >&2; failures=$((failures + 1)); fi
}

# check-no-sleeps
expect fail "no-sleeps rejects time.Sleep in a test" scripts/check-no-sleeps.sh scripts/testdata/sleeps
mkdir -p "$tmp/clock/internal/clock"
printf 'package clock\n\nimport "time"\n\nfunc Wait() { <-time.After(time.Second) }\n' > "$tmp/clock/internal/clock/clock.go"
expect pass "no-sleeps allows time.After in internal/clock" scripts/check-no-sleeps.sh "$tmp/clock"
expect pass "no-sleeps passes on the repo tree" scripts/check-no-sleeps.sh

# check-file-size
mkdir -p "$tmp/size"
for n in 400 401; do
  { echo "package big"; for ((i = 2; i <= n; i++)); do echo "// line $i"; done; } > "$tmp/size/f$n.go"
done
: > "$tmp/none.txt"
expect fail "file-size rejects 401 lines" scripts/check-file-size.sh 400 "$tmp/none.txt" "$tmp/size/f401.go"
mkdir -p "$tmp/size400"
mv "$tmp/size/f400.go" "$tmp/size400/"
expect pass "file-size accepts 400 lines" scripts/check-file-size.sh 400 "$tmp/none.txt" "$tmp/size400"
mkdir -p "$tmp/size401"
mv "$tmp/size/f401.go" "$tmp/size401/"
echo "$tmp/size401/f401.go" > "$tmp/allow.txt"
expect pass "file-size honours the exception list" scripts/check-file-size.sh 400 "$tmp/allow.txt" "$tmp/size401"
expect fail "file-size rejects 401 lines in a directory" scripts/check-file-size.sh 400 "$tmp/none.txt" "$tmp/size401"

# check-ratchet
base='{"lint":{"revive":2},"nolint":3,"skipped_tests":1,"file_size_exceptions":0,"scenario_exceptions":4}'
echo "$base" > "$tmp/base.json"
echo "$base" > "$tmp/same.json"
echo '{"lint":{"revive":3},"nolint":3,"skipped_tests":1,"file_size_exceptions":0,"scenario_exceptions":4}' > "$tmp/worse.json"
echo '{"lint":{"revive":2,"gocritic":1},"nolint":3,"skipped_tests":1,"file_size_exceptions":0,"scenario_exceptions":4}' > "$tmp/worse-rule.json"
echo '{"lint":{"revive":2},"nolint":2,"skipped_tests":1,"file_size_exceptions":0,"scenario_exceptions":4}' > "$tmp/better.json"
echo '{"lint":{},"nolint":3,"skipped_tests":1,"file_size_exceptions":0,"scenario_exceptions":4}' > "$tmp/better-rule.json"
expect pass "ratchet accepts equal numbers" scripts/check-ratchet.sh "$tmp/base.json" "$tmp/same.json"
expect fail "ratchet rejects a worse number" scripts/check-ratchet.sh "$tmp/base.json" "$tmp/worse.json"
expect fail "ratchet rejects a new lint rule" scripts/check-ratchet.sh "$tmp/base.json" "$tmp/worse-rule.json"
expect fail "ratchet rejects a better number with the baseline not lowered" scripts/check-ratchet.sh "$tmp/base.json" "$tmp/better.json"
expect fail "ratchet rejects a vanished lint rule left in the baseline" scripts/check-ratchet.sh "$tmp/base.json" "$tmp/better-rule.json"
expect pass "ratchet accepts the lowered baseline" scripts/check-ratchet.sh "$tmp/better.json" "$tmp/better.json"
echo 'not json' > "$tmp/bad.json"
expect error "ratchet errors on unreadable numbers" scripts/check-ratchet.sh "$tmp/base.json" "$tmp/bad.json"
expect error "ratchet errors on a missing baseline" scripts/check-ratchet.sh "$tmp/nope.json" "$tmp/same.json"

# check-coverage
cat > "$tmp/cover.out" <<'PROFILE'
mode: atomic
example.com/m/internal/gate/a.go:1.1,2.2 8 1
example.com/m/internal/gate/a.go:3.1,4.2 2 0
example.com/m/internal/sched/b.go:1.1,2.2 5 0
PROFILE
expect pass "coverage accepts 80% at threshold 80" scripts/check-coverage.sh "$tmp/cover.out" 80 internal/gate
expect fail "coverage rejects 80% at threshold 90" scripts/check-coverage.sh "$tmp/cover.out" 90 internal/gate
expect fail "coverage rejects an uncovered package" scripts/check-coverage.sh "$tmp/cover.out" 90 internal/sched
mkdir -p "$tmp/w/internal/store"
echo "package store" > "$tmp/w/internal/store/s.go"
expect pass "coverage skips a package without code" bash -c "cd '$tmp/w' && '$PWD/scripts/check-coverage.sh' '$tmp/cover.out' 90 internal/hook"
expect fail "coverage rejects a package with code but no tests" bash -c "cd '$tmp/w' && '$PWD/scripts/check-coverage.sh' '$tmp/cover.out' 90 internal/store"

# check-docs-links
expect pass "docs-links accepts links outside docs/dev" scripts/check-docs-links.sh scripts/testdata/docs-good
expect fail "docs-links rejects a link into docs/dev" scripts/check-docs-links.sh scripts/testdata/docs-bad
expect error "docs-links rejects a missing directory" scripts/check-docs-links.sh scripts/testdata/nope
expect pass "docs-links passes on the repo tree" scripts/check-docs-links.sh

# check-skills
expect pass "skills accepts files without setting data" scripts/check-skills.sh scripts/testdata/skills-good
mkdir -p "$tmp/skills-ip" "$tmp/skills-home"
printf 'curl http://%s/api/v1/snapshot\n' 127.0.0.1:7420 > "$tmp/skills-ip/SKILL.md"
printf 'cd %s/someone/dev\n' /home > "$tmp/skills-home/SKILL.md"
expect fail "skills rejects an IP address" scripts/check-skills.sh "$tmp/skills-ip"
expect fail "skills rejects an absolute home path" scripts/check-skills.sh "$tmp/skills-home"
expect error "skills rejects a missing directory" scripts/check-skills.sh scripts/testdata/nope
expect pass "skills passes on the repo tree" scripts/check-skills.sh
# check-api-breaking: a throwaway repo whose base commit holds the spec; each case rewrites it in the work tree.
root=$PWD
api="$tmp/api"
spec_with() { # spec_with <extra path block> <response property>
  printf 'openapi: 3.0.3\ninfo: {title: t, version: v1}\npaths:\n  /api/v1/a:\n    post:\n      requestBody:\n        content:\n          application/json:\n            schema:\n              type: object\n              properties:\n                in: {type: string}\n      responses:\n        "200":\n          description: ok\n          content:\n            application/json:\n              schema:\n                type: object\n                properties:\n                  %s: {type: string}\n%b' "$2" "$1"
}
mkdir -p "$api"
git -C "$api" init -q
spec_with "" out > "$api/openapi.yaml"
git -C "$api" add openapi.yaml
git -C "$api" -c user.name=t -c user.email=t@t commit -qm base
api_check() { (cd "$api" && "$root/scripts/check-api-breaking.sh" "$@"); }
expect pass "api-breaking accepts an unchanged spec" api_check HEAD openapi.yaml
spec_with '  /api/v1/b:\n    get:\n      responses:\n        "200": {description: ok}\n' out > "$api/openapi.yaml"
expect pass "api-breaking accepts an added route" api_check HEAD openapi.yaml
spec_with "" renamed > "$api/openapi.yaml"
expect fail "api-breaking rejects a renamed response property" api_check HEAD openapi.yaml
printf 'openapi: 3.0.3\ninfo: {title: t, version: v1}\npaths:\n  /api/v1/other:\n    get:\n      responses:\n        "200": {description: ok}\n' > "$api/openapi.yaml"
expect fail "api-breaking rejects a removed route" api_check HEAD openapi.yaml
sed 's/in: {type: string}/renamed: {type: string}/' < <(spec_with "" out) > "$api/openapi.yaml"
expect fail "api-breaking rejects a removed request property" api_check HEAD openapi.yaml
expect error "api-breaking rejects a missing base ref" api_check no-such-ref openapi.yaml
rm "$api/openapi.yaml"
expect fail "api-breaking rejects a missing spec" api_check HEAD openapi.yaml
spec_with "" out > "$api/openapi.yaml"
mkdir -p "$tmp/api2"
git -C "$tmp/api2" init -q
git -C "$tmp/api2" -c user.name=t -c user.email=t@t commit -q --allow-empty -m base
cp "$api/openapi.yaml" "$tmp/api2/openapi.yaml"
expect pass "api-breaking passes when the base has no spec yet" bash -c "cd '$tmp/api2' && '$root/scripts/check-api-breaking.sh' HEAD openapi.yaml"
expect error "api-breaking fails without oasdiff" env OASDIFF=no-such-oasdiff bash -c "cd '$api' && '$root/scripts/check-api-breaking.sh' HEAD openapi.yaml"

[ "$failures" -eq 0 ]
