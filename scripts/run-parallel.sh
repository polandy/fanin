#!/usr/bin/env bash
# Runs labelled commands side by side, at most <jobs> at once, and prints each one's output whole, in input order.
# usage: run-parallel.sh <jobs> < lines of "<label><TAB><bash command>"
# Every command runs to its end; exits 1 when any failed, 2 on bad input. INT, TERM and HUP end the running commands.
set -uo pipefail

if [ $# -ne 1 ] || ! [[ $1 =~ ^[1-9][0-9]*$ ]]; then
  echo "usage: run-parallel.sh <jobs, at least 1> < lines of '<label><TAB><command>'" >&2
  exit 2
fi
jobs=$1
labels=() cmds=()
while IFS= read -r line || [ -n "$line" ]; do
  [[ $line == ?*$'\t'?* ]] || { echo "run-parallel: want '<label><TAB><command>', got '$line'" >&2; exit 2; }
  labels+=("${line%%$'\t'*}")
  cmds+=("${line#*$'\t'}")
done
total=${#cmds[@]}
[ "$total" -gt 0 ] || { echo "run-parallel: no commands on stdin" >&2; exit 2; }

dir=$(mktemp -d) || exit 2
trap 'rm -rf "$dir"' EXIT

show() { # show <index>
  echo "${labels[$1]}"
  cat "$dir/$1"
}

# shellcheck disable=SC2329 # called by stop
descendants() {
  ps -A -o pid=,ppid= | awk -v root=$$ '
    { kids[$2] = kids[$2] " " $1 }
    function walk(p, a, n, i) { n = split(kids[p], a, " "); for (i = 1; i <= n; i++) { print a[i]; walk(a[i]) } }
    END { walk(root) }'
}

# The commands stay in the caller's process group, so a KILL to that group ends them too; hence the walk by parent.
# shellcheck disable=SC2329 # called by the traps
stop() { # stop <exit status>
  trap '' INT TERM HUP
  local pids i
  mapfile -t pids < <(descendants)
  kill -TERM "${pids[@]}" 2>/dev/null
  for ((i = 0; i < 20; i++)); do
    kill -0 "${pids[@]}" 2>/dev/null || break
    sleep 0.1
  done
  kill -KILL "${pids[@]}" 2>/dev/null
  wait
  for ((i = printed; i < next; i++)); do show "$i"; done
  echo "run-parallel: interrupted" >&2
  exit "$1"
}

declare -A index=()
status=() failed=()
next=0 printed=0 running=0
trap 'stop 130' INT
trap 'stop 143' TERM
trap 'stop 129' HUP

while [ "$printed" -lt "$total" ]; do
  while [ "$running" -lt "$jobs" ] && [ "$next" -lt "$total" ]; do
    bash -c "${cmds[next]}" > "$dir/$next" 2>&1 < /dev/null &
    index[$!]=$next
    next=$((next + 1)) running=$((running + 1))
  done
  wait -n -p pid
  code=$?
  done_index=${index[$pid]}
  status[done_index]=$code
  running=$((running - 1))
  while [ -n "${status[printed]:-}" ]; do
    show "$printed"
    [ "${status[printed]}" -eq 0 ] || failed+=("${labels[printed]} (exit ${status[printed]})")
    printed=$((printed + 1))
  done
done

[ ${#failed[@]} -eq 0 ] && exit 0
printf 'run-parallel: failed: %s\n' "${failed[@]}" >&2
exit 1
