#!/usr/bin/env bash
# Usage: upgrade.sh [flags] REF
# Builds REF in a throwaway worktree, validates the installed config with the new binary, installs fanin and
# fanind atomically (previous ones stay as NAME.prev), restarts the unit and waits for the health endpoint to
# report the new version; on a miss it restores the previous binaries. The daemon need not be idle.
# Flags (each falls back to the environment variable, then to the default):
#   --repo DIR      $FANIN_REPO         git repository to build from (default: the one holding this script)
#   --bin-dir DIR   $FANIN_BIN_DIR      where fanin and fanind are installed (required)
#   --config DIR    $FANIN_CONFIG       config directory to validate (required)
#   --url URL       $FANIN_URL          base URL of fanind, e.g. http://127.0.0.1:8080 (required)
#   --unit NAME     $FANIN_UNIT         systemd unit (default fanind)
#   --systemctl CMD $FANIN_SYSTEMCTL    systemctl command, e.g. "sudo systemctl" (default systemctl)
#   --timeout SECS  $FANIN_HEALTH_TIMEOUT   wait for the new version (default 60)
#   --smoke EXE     $FANIN_SMOKE        optional spawn smoke check (one executable), run with the new build's bin dir in
#                                       FANIN_NEW_BIN_DIR before anything is installed; non-zero stops the upgrade
#   --interval SECS $FANIN_HEALTH_INTERVAL  pause between health polls (default 1)
set -euo pipefail

BINARIES=(fanin fanind)

die() { echo "upgrade: $*" >&2; exit 1; }

repo=${FANIN_REPO:-$(cd "$(dirname "$0")/.." && pwd)}
bin_dir=${FANIN_BIN_DIR:-}
config=${FANIN_CONFIG:-}
url=${FANIN_URL:-}
unit=${FANIN_UNIT:-fanind}
systemctl_cmd=${FANIN_SYSTEMCTL:-systemctl}
timeout=${FANIN_HEALTH_TIMEOUT:-60}
interval=${FANIN_HEALTH_INTERVAL:-1}
smoke=${FANIN_SMOKE:-}
ref=

while [ $# -gt 0 ]; do
  case $1 in
    --repo | --bin-dir | --config | --url | --unit | --systemctl | --timeout | --interval | --smoke)
      [ $# -ge 2 ] || die "$1 needs a value"
      case $1 in
        --repo) repo=$2 ;; --bin-dir) bin_dir=$2 ;; --config) config=$2 ;; --url) url=$2 ;;
        --unit) unit=$2 ;; --systemctl) systemctl_cmd=$2 ;; --timeout) timeout=$2 ;; --interval) interval=$2 ;; --smoke) smoke=$2 ;;
      esac
      shift 2 ;;
    -*) die "unknown flag $1; see the header of this script" ;;
    *) [ -z "$ref" ] || die "one REF only, got $ref and $1"; ref=$1; shift ;;
  esac
done

[ -n "$ref" ] || die "give the git ref to build, e.g. upgrade.sh origin/main"
[ -n "$bin_dir" ] || die "the install directory is not set; pass --bin-dir or set FANIN_BIN_DIR"
[ -n "$config" ] || die "the config directory is not set; pass --config or set FANIN_CONFIG"
[ -n "$url" ] || die "the fanind URL is not set; pass --url or set FANIN_URL"
[ -d "$bin_dir" ] || die "install directory $bin_dir does not exist; create it or fix --bin-dir"
case $timeout$interval in *[!0-9]*) die "--timeout and --interval are whole seconds, got $timeout and $interval" ;; esac

read -ra systemctl_words <<<"$systemctl_cmd"
work=$(mktemp -d)
wt=$work/tree
trap 'git -C "$repo" worktree remove --force "$wt" >/dev/null 2>&1; rm -rf "$work"' EXIT

echo "upgrade: building $ref"
git -C "$repo" worktree add --detach "$wt" "$ref" >/dev/null || die "cannot check out $ref of $repo; fix the ref"
make -C "$wt" build >&2 || die "build of $ref failed; nothing was installed"
for b in "${BINARIES[@]}"; do
  [ -x "$wt/bin/$b" ] || die "build of $ref produced no bin/$b; nothing was installed"
done

want=$("$wt/bin/fanin" version | awk '{print $2}')
[ -n "$want" ] || die "the new fanin prints no version; nothing was installed"
"$wt/bin/fanin" config validate "$config" || die "config $config is invalid for $ref; nothing was installed"

"$wt/bin/fanin" --config "$config" doctor >&2 || die "doctor of $ref failed; nothing was installed"
if [ -n "$smoke" ]; then
  FANIN_NEW_BIN_DIR=$wt/bin "$smoke" >&2 || die "smoke check of $ref failed; nothing was installed"
fi

# stage next to the target so the rename stays on one filesystem, then rename
for b in "${BINARIES[@]}"; do
  cp "$wt/bin/$b" "$bin_dir/.$b.new"
  chmod 0755 "$bin_dir/.$b.new"
done
had_prev=()
for b in "${BINARIES[@]}"; do
  if [ -e "$bin_dir/$b" ]; then
    cp -p "$bin_dir/$b" "$bin_dir/.$b.prev.tmp"
    mv -f "$bin_dir/.$b.prev.tmp" "$bin_dir/$b.prev"
    had_prev+=("$b")
  fi
done
for b in "${BINARIES[@]}"; do mv -f "$bin_dir/.$b.new" "$bin_dir/$b"; done
echo "upgrade: installed $want in $bin_dir"

restart() { "${systemctl_words[@]}" restart "$unit"; }

health_version() {
  curl -fsS "$url/api/v1/health" 2>/dev/null | sed -n 's/.*"version" *: *"\([^"]*\)".*/\1/p'
}

wait_for() { # wait_for VERSION
  local waited=0 got
  while :; do
    got=$(health_version || true)
    [ "$got" = "$1" ] && return 0
    [ "$waited" -lt "$timeout" ] || return 1
    sleep "$interval"
    waited=$((waited + interval))
    [ "$interval" -gt 0 ] || waited=$((waited + 1))
  done
}

if restart && wait_for "$want"; then
  echo "upgrade: $unit reports $want"
  exit 0
fi

echo "upgrade: $unit did not report $want within ${timeout}s; rolling back" >&2
for b in "${had_prev[@]}"; do mv -f "$bin_dir/$b.prev" "$bin_dir/$b"; done
if [ ${#had_prev[@]} -eq 0 ]; then
  die "no previous binaries in $bin_dir to roll back to; fix $unit by hand"
fi
restart || die "rolled back the binaries in $bin_dir but restarting $unit failed; restart it by hand"
die "upgrade to $want failed and $bin_dir is back on the previous binaries"
