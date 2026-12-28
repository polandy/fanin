#!/usr/bin/env bash
# Prints the current quality numbers as JSON (the shape of quality/baseline.json).
# usage: ratchet-measure.sh   (run from the repo root; needs golangci-lint and jq)
set -uo pipefail

dirs=(cmd internal pkg)
count_lines() { grep -cvE '^[[:space:]]*(#|$)' "$1"; }

report=$(mktemp)
trap 'rm -f "$report"' EXIT
golangci-lint run --allow-serial-runners --output.json.path "$report" --output.text.path /dev/null >/dev/null 2>&1
[ -s "$report" ] || { echo "ratchet-measure: golangci-lint wrote no report" >&2; exit 2; }
# gocognit is counted over the whole tree below; the diff-limited run holds every other linter.
lint_json=$(jq -S '[.Issues[].FromLinter | select(. != "gocognit")] | group_by(.) | map({key: .[0], value: length}) | from_entries' "$report") || exit 2
cog_report=$(mktemp)
trap 'rm -f "$report" "$cog_report"' EXIT
golangci-lint run --allow-serial-runners --default=none --enable=gocognit --new-from-merge-base= --max-issues-per-linter=0 --max-same-issues=0 --output.json.path "$cog_report" --output.text.path /dev/null >/dev/null 2>&1
[ -s "$cog_report" ] || { echo "ratchet-measure: golangci-lint wrote no gocognit report" >&2; exit 2; }
cog=$(jq '[.Issues[] | select(.FromLinter == "gocognit")] | length' "$cog_report") || exit 2
lint_json=$(jq -S --argjson cog "$cog" '. + {gocognit: $cog}' <<<"$lint_json") || exit 2
nolint=$(grep -rE '//nolint' --include='*.go' "${dirs[@]}" | grep -c '')
skips=$(grep -rE '\bt\.Skip(f|Now)?\(' --include='*_test.go' "${dirs[@]}" | grep -c '')

jq -n -S --argjson lint "$lint_json" --argjson nolint "$nolint" --argjson skips "$skips" \
  --argjson size "$(count_lines scripts/file-size-exceptions.txt)" \
  --argjson scen "$(count_lines scripts/scenario-exceptions.txt)" \
  --argjson open "$(count_lines scripts/scenario-open.txt)" \
  '{lint: $lint, nolint: $nolint, skipped_tests: $skips, file_size_exceptions: $size, scenario_exceptions: $scen, scenario_open: $open}'
