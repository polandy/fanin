#!/usr/bin/env bash
# Fails when a merge=union list file holds a duplicated entry line (union merges can duplicate lines).
# Usage: check-union-lists.sh [file...]; without arguments the files named merge=union in .gitattributes.
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 2
files=("$@")
if [ ${#files[@]} -eq 0 ]; then
  while read -r path attr; do
    [ "$attr" = "merge=union" ] && files+=("$path")
  done < <(grep -v '^#' .gitattributes)
fi

status=0
for f in "${files[@]}"; do
  [ -f "$f" ] || { echo "check-union-lists: $f not found" >&2; exit 2; }
  # An entry is a non-blank, non-comment line; in markdown only list items count.
  case $f in
    *.md) pattern='^- ' ;;
    *) pattern='^[^#]' ;;
  esac
  dups=$(grep -E "$pattern" "$f" | sort | uniq -d)
  if [ -n "$dups" ]; then
    echo "check-union-lists: $f has duplicated lines (remove the extra copy):" >&2
    echo "$dups" >&2
    status=1
  fi
done
exit $status
