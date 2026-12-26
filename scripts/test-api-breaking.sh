#!/usr/bin/env bash
# Negative tests of check-api-breaking.sh (AC-3); test-checks.sh runs them too.
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 2
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# shellcheck source=scripts/expect.sh
. scripts/expect.sh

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
# check-api-breaking default base: the merge base with origin/main, not its moving tip (AC-3).
mb="$tmp/mb"
mkdir -p "$mb"
git -C "$mb" init -q -b main
gitmb() { git -C "$mb" -c user.name=t -c user.email=t@t "$@"; }
spec_with "" out > "$mb/openapi.yaml"
gitmb add openapi.yaml
gitmb commit -qm base
gitmb checkout -q -b feature
gitmb checkout -q main
spec_with '  /api/v1/b:\n    get:\n      responses:\n        "200": {description: ok}\n' out > "$mb/openapi.yaml"
gitmb commit -qam "main adds a path"
gitmb update-ref refs/remotes/origin/main main
gitmb checkout -q feature
mb_check() { (cd "$mb" && "$root/scripts/check-api-breaking.sh" "$@"); }
expect pass "AC-3 api-breaking ignores a path main gained after the branch point" mb_check "" openapi.yaml
expect fail "AC-3 api-breaking against the tip of main flags the path the branch lacks" mb_check origin/main openapi.yaml
printf 'openapi: 3.0.3\ninfo: {title: t, version: v1}\npaths:\n  /api/v1/other:\n    get:\n      responses:\n        "200": {description: ok}\n' > "$mb/openapi.yaml"
expect fail "AC-3 api-breaking rejects a path the branch removed from the merge base" mb_check "" openapi.yaml
git clone -q --depth 1 --no-single-branch "file://$mb" "$tmp/mb-shallow"
git -C "$tmp/mb-shallow" fetch -q --depth 1 origin main
git -C "$tmp/mb-shallow" update-ref refs/remotes/origin/main FETCH_HEAD
cp "$mb/openapi.yaml" "$tmp/mb-shallow/openapi.yaml"
shallow_check() { (cd "$tmp/mb-shallow" && "$root/scripts/check-api-breaking.sh" "" openapi.yaml); }
expect error "AC-3 api-breaking exits 2 when the merge base is missing in a shallow clone" shallow_check
shallow_msg() { [[ $(shallow_check 2>&1) == *"fetch more history"* ]]; }
expect pass "AC-3 api-breaking names the fix for a shallow clone" shallow_msg

[ "$failures" -eq 0 ]
