#!/usr/bin/env bash
# Fails when a `docker run` that mounts the checkout has no --user: a container running as root leaves root-owned files
# that the reaper cannot delete. usage: check-docker-user.sh [file...]   (default: scripts/*.sh, .claude/**/*.sh, Makefile)
set -uo pipefail

files=("$@")
if [ ${#files[@]} -eq 0 ]; then
  mapfile -t files < <(git ls-files 'scripts/*.sh' '.claude/*.sh' Makefile ':!:scripts/testdata')
fi
[ ${#files[@]} -eq 0 ] && exit 0

bad=$(awk '
  { line = line $0; if (sub(/\\$/, "", line)) { next } }
  line ~ /docker run/ && line ~ /(-v|--volume|--mount)[ =]/ && line !~ /--user/ { print FILENAME ": " line }
  { line = "" }
' "${files[@]}")
if [ -n "$bad" ]; then
  echo "check-docker-user: add --user \"\$(id -u):\$(id -g)\" (and -e HOME=<writable dir>) to each docker run that mounts the checkout:" >&2
  echo "$bad" >&2
  exit 1
fi
