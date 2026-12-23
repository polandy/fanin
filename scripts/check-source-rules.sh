#!/usr/bin/env bash
# Runs the listed source-rule tests, one go test per package and tag, in list order.
# usage: check-source-rules.sh [list]   lines are "<package> <TestName> [integration]"
# Exits 1 on a red group (a red first group stops the run), 2 on an unusable list.
set -uo pipefail

list=${1:-scripts/source-rules.txt}
die() { echo "check-source-rules: $*" >&2; exit 2; }
[ -f "$list" ] && [ -r "$list" ] || die "cannot read the list $list"

groups=()
declare -A tests
n=0
while read -r pkg name tag rest || [ -n "$pkg" ]; do
  n=$((n + 1))
  [[ -z $pkg || $pkg == \#* ]] && continue
  [[ $pkg == ./* && $name =~ ^Test[A-Za-z0-9_]*$ && $tag =~ ^(integration)?$ && -z $rest ]] ||
    die "$list:$n: malformed line; write \"<package> <TestName> [integration]\""
  key="$pkg $tag"
  [ -n "${tests[$key]:-}" ] || groups+=("$key")
  tests[$key]+="${tests[$key]:+ }$name"
done < "$list"
[ ${#groups[@]} -gt 0 ] || die "$list lists no test"

status=0
for i in "${!groups[@]}"; do
  read -r pkg tag <<< "${groups[i]}"
  read -ra names <<< "${tests[${groups[i]}]}"
  tags=()
  [ -z "$tag" ] || tags=(-tags "$tag")
  regex="^($(IFS='|'; echo "${names[*]}"))\$"
  out=$(go test -count=1 -v "${tags[@]}" -run "$regex" "$pkg" 2>&1)
  rc=$?
  red=()
  for t in "${names[@]}"; do
    grep -q -- "^--- PASS: $t " <<< "$out" || red+=("$t")
  done
  if [ "$rc" -eq 0 ] && [ ${#red[@]} -eq 0 ]; then
    echo "ok $pkg"
    continue
  fi
  status=1
  printf '%s\n' "$out"
  for t in "${red[@]}"; do
    echo "check-source-rules: $pkg $t failed or did not run; rerun: go test -count=1 ${tag:+-tags $tag }-run '^$t\$' $pkg" >&2
  done
  [ ${#red[@]} -gt 0 ] ||
    echo "check-source-rules: $pkg failed outside its listed tests; rerun: go test -count=1 ${tag:+-tags $tag }-run '$regex' $pkg" >&2
  [ "$i" -gt 0 ] || break
done
exit "$status"
