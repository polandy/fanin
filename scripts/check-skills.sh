#!/usr/bin/env bash
# Fails when a skill file under .claude/skills contains an IP address or an absolute home path.
set -uo pipefail

dir=${1:-.claude/skills}
[[ -d $dir ]] || { echo "check-skills: no such directory: $dir" >&2; exit 2; }

bad=$(grep -rnE '([0-9]{1,3}\.){3}[0-9]{1,3}|/home/[A-Za-z0-9_]|/Users/[A-Za-z0-9_]|(^|[^A-Za-z0-9_])~/|[A-Za-z]:[\\/]Users[\\/]' "$dir")
case $? in
  0) echo "check-skills: skill files must name no IP address or home path; take the setting from \$FANIN_URL or the config:" >&2
     echo "$bad" >&2
     exit 1 ;;
  1) exit 0 ;;
  *) echo "check-skills: grep failed on $dir" >&2; exit 2 ;;
esac
