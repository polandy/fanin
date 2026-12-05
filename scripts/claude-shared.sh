#!/usr/bin/env bash
# Renders the shared skills and worker settings from one source plus a per-project overlay.
# usage: claude-shared.sh write|check <source-dir> <overlay-dir> <out-dir>
#   <source>/<name>.base.md      -> <out>/skills/<name>/SKILL.md, filled from <overlay>/<name>.md
#   <source>/settings.base.json  -> <out>/settings.json, merged with <overlay>/settings.json (only when it exists)
# env: CLAUDE_SHARED_UPSTREAM   canonical source directory; check fails when <source> differs from it
# Format and workflow: docs/dev/claude-shared.md. Exit 1 on drift or a bad overlay, 2 on usage.
set -uo pipefail
export LC_ALL=C

die() { echo "claude-shared: $*" >&2; exit 2; }
[ $# -eq 4 ] || die "usage: claude-shared.sh write|check <source-dir> <overlay-dir> <out-dir>"
mode=$1 src=$2 overlay=$3 out=$4
case $mode in write | check) ;; *) die "unknown mode $mode: use write or check" ;; esac
[ -d "$src" ] || die "no such source directory: $src"
[ -d "$overlay" ] || die "no such overlay directory: $overlay"
command -v jq >/dev/null || die "jq is required"

# Fills the slots of a base file from an overlay: slots are "<!-- slot:NAME -->" blocks (or one-liners) with a default.
render_skill() { # render_skill <base> <overlay>
  awk '
    function slot_open(line) { return match(line, /<!-- slot:[a-z0-9-]+ -->/) }
    function slot_name(line) { return substr(line, RSTART + 11, RLENGTH - 15) }
    FNR == NR {
      if (name == "" && $0 ~ /^[a-z_]+=/) { k = substr($0, 1, index($0, "=") - 1); vars[k] = substr($0, index($0, "=") + 1); next }
      if (name != "") {
        if ($0 ~ /^<!-- \/slot -->$/) { name = ""; next }
        fill[name] = fill[name] (fill[name] == "" ? "" : "\n") $0; next
      }
      if (slot_open($0)) {
        n = slot_name($0); rest = substr($0, RSTART + RLENGTH)
        if (sub(/<!-- \/slot -->$/, "", rest)) { fill[n] = rest; have[n] = 1; next }
        name = n; have[n] = 1; fill[n] = ""; next
      }
      next
    }
    {
      line = $0
      if (!block && slot_open(line)) {
        n = slot_name(line); pre = substr(line, 1, RSTART - 1); rest = substr(line, RSTART + RLENGTH)
        used[n] = 1
        if (sub(/<!-- \/slot -->$/, "", rest)) { print pre ((n in have) ? fill[n] : rest); next }
        block = 1; cur = n; next
      }
      if (block) {
        if (line ~ /^<!-- \/slot -->$/) { block = 0; if (cur in have) print fill[cur]; else printf "%s", dflt; dflt = ""; next }
        dflt = dflt line "\n"; next
      }
      for (k in vars) gsub("{{" k "}}", vars[k], line)
      print line
    }
    END {
      for (n in have) if (!(n in used)) { print "claude-shared: overlay slot " n " does not exist in the source" > "/dev/stderr"; bad = 1 }
      exit bad
    }' "$2" "$1"
}

# Deep merge: objects merge by key, arrays concatenate without duplicates, scalars take the overlay.
merge_settings() { # merge_settings <base> <overlay>
  jq -s 'def m($a; $b):
      if ($a | type) == "object" and ($b | type) == "object" then
        reduce ($b | keys_unsorted[]) as $k ($a; .[$k] = (if has($k) then m(.[$k]; $b[$k]) else $b[$k] end))
      elif ($a | type) == "array" and ($b | type) == "array" then $a + ($b - $a)
      else $b end;
    m(.[0]; .[1])' "$1" "$2"
}

# render_all <dir>: writes the full rendered tree into <dir>.
render_all() {
  local base name ov
  for base in "$src"/*.base.md; do
    [ -f "$base" ] || continue
    name=$(basename "$base" .base.md)
    ov=$overlay/$name.md
    [ -f "$ov" ] || { echo "claude-shared: no overlay for $name: add $ov" >&2; return 1; }
    mkdir -p "$1/skills/$name"
    render_skill "$base" "$ov" > "$1/skills/$name/SKILL.md" || return 1
  done
  if [ -f "$src/settings.base.json" ] && [ -f "$overlay/settings.json" ]; then
    merge_settings "$src/settings.base.json" "$overlay/settings.json" > "$1/settings.json" || { echo "claude-shared: settings do not merge" >&2; return 1; }
  fi
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
render_all "$tmp" || exit 1

if [ "$mode" = write ]; then
  (cd "$tmp" && find . -type f) | while read -r f; do
    mkdir -p "$out/$(dirname "$f")" && cp "$tmp/$f" "$out/$f" || exit 1
  done
  exit $?
fi

fail=0
while read -r f; do
  if [ ! -f "$out/$f" ]; then echo "claude-shared: $out/$f is missing: run scripts/claude-shared.sh write" >&2; fail=1
  elif ! cmp -s "$tmp/$f" "$out/$f"; then echo "claude-shared: $out/$f drifted from the source: edit the source or overlay, then run scripts/claude-shared.sh write" >&2; fail=1; fi
done < <(cd "$tmp" && find . -type f | sort)
if [ -n "${CLAUDE_SHARED_UPSTREAM:-}" ]; then
  [ -d "$CLAUDE_SHARED_UPSTREAM" ] || die "no such upstream directory: $CLAUDE_SHARED_UPSTREAM"
  if ! diff -rq "$src" "$CLAUDE_SHARED_UPSTREAM" >&2; then echo "claude-shared: $src differs from the upstream source: copy it from $CLAUDE_SHARED_UPSTREAM" >&2; fail=1; fi
fi
exit $fail
