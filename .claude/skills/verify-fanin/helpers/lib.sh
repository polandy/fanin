# Sourced by the helpers: loads the run's env and defines cap.
: "${EVIDENCE_DIR:?set EVIDENCE_DIR to the evidence directory of the run}"
WORK=$(cat "$EVIDENCE_DIR/work-dir.txt")
# shellcheck source=/dev/null
. "$WORK/env.sh"
export FANIN_URL FANIN_TOKEN
PATH="$WORK/bin:$PATH"

# cap <feature> <name> <cmd...>: run cmd, save command, stdout, stderr and exit code under $EVIDENCE_DIR/<feature>/.
cap() {
  local dir="$EVIDENCE_DIR/$1" name=$2 rc=0
  shift 2
  mkdir -p "$dir"
  printf '%s\n' "$*" > "$dir/$name.cmd"
  "$@" > "$dir/$name.out" 2> "$dir/$name.err" || rc=$?
  echo "$rc" > "$dir/$name.exit"
  cat "$dir/$name.out"
  return "$rc"
}
