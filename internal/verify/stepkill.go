package verify

import (
	"context"
	"crypto/rand"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
)

// killTimeout bounds the kill of an ended run's step on its host.
const killTimeout = 30 * time.Second

// stepFilePrefix starts the names of a step's group file and cancel marker in the worktree's git dir.
const stepFilePrefix = "fanin-verify-"

// stepMarkEnv names the variable the wrapper sets in every process of a step to the step's id, so the kill finds a
// process that left the step's process group or lost its parent.
const stepMarkEnv = "FANIN_VERIFY_STEP"

// stepFileSuffix ends the name of a step's group file; the name without it is the step's id.
const stepFileSuffix = ".pgid"

// killRetry is how long a step whose kill failed waits before the next kill (SCENARIOS VF-66, RP-59).
const killRetry = 30 * time.Second

// wrapScript runs step $3 after writing its process group to git dir file $1; marker $2 means: cancelled, do not start.
// Every process of the step inherits stepMarkEnv set to the step's id.
const wrapScript = stepMarkEnv + `=${1%` + stepFileSuffix + `}; export ` + stepMarkEnv + `
p=$(git rev-parse --git-path "$1" 2>/dev/null) && c=$(git rev-parse --git-path "$2" 2>/dev/null) ||
exec sh -c "$3"
g=$(cut -d ' ' -f 5 /proc/$$/stat 2>/dev/null || ps -o pgid= -p $$ 2>/dev/null | tr -d ' ')
printf '%s\n' "${g:-none}" > "$p"
if [ -e "$c" ]; then rm -f "$p" "$c"; exit 125; fi
sh -c "$3"; s=$?
rm -f "$p"
exit $s`

// killScript ends every process of the step whose group file is $1 and leaves marker $2 for a step that has not
// started yet. The step's processes are those in its process group, those that carry its stepMarkEnv, and every
// descendant of either; they are stopped until no new one appears, so none forks or is reparented unseen, then killed.
// It fails while one is left or the processes cannot be listed (SCENARIOS VF-64, VF-66, RP-59).
const killScript = `p=$(git rev-parse --git-path "$1") && c=$(git rev-parse --git-path "$2") || exit 1
: > "$c" || exit 1
m=` + stepMarkEnv + `=${1%` + stepFileSuffix + `}
g=
if [ -e "$p" ]; then
  g=$(cat "$p")
  case $g in ''|*[!0-9]*) echo "no process group in $p: $g" >&2; exit 1;; esac
  [ "$g" -gt 1 ] || { echo "refused process group $g" >&2; exit 1; }
fi
table() {
  if [ -r /proc/self/stat ]; then
    marked=" $(grep -laF -- "$m" /proc/[0-9]*/environ 2>/dev/null | sed 's|^/proc/||; s|/environ$||' | tr '\n' ' ') "
    for d in /proc/[0-9]*; do
      read -r r 2>/dev/null < "$d/stat" || continue
      r=${r##*\)}; set -- $r; k=0
      case $marked in *" ${d#/proc/} "*) k=1;; esac
      echo "${d#/proc/} $2 $3 $1 $k"
    done
    return 0
  fi
  e=$(ps -A -E -ww -o pid= -o command=) && r=$(ps -A -o pid= -o ppid= -o pgid= -o stat=) || return 1
  marked=" $(echo "$e" | awk -v m="$m" 'index($0 " ", " " m " ") { print $1 }' | tr '\n' ' ') "
  echo "$r" | while read -r a b e f; do
    k=0; case $marked in *" $a "*) k=1;; esac
    echo "$a $b $e $f $k"
  done
}
steppids() {
  r=$(table) || return 1
  echo "$r" | awk -v g="$g" -v me=$$ '
    { pid[NR] = $1; pp[NR] = $2; pg[NR] = $3; mk[NR] = $5; live[NR] = $4 !~ /^Z/ && $1 > 1 && $1 != me }
    END {
      for (i = 1; i <= NR; i++) if (live[i] && (g != "" && pg[i] == g || mk[i] == 1)) in_[pid[i]] = 1
      do {
        more = 0
        for (i = 1; i <= NR; i++) if (live[i] && !(pid[i] in in_) && (pp[i] in in_)) { in_[pid[i]] = 1; more = 1 }
      } while (more)
      for (x in in_) printf "%s ", x
    }'
}
s=$(steppids) || { echo "cannot list the processes of the step" >&2; exit 1; }
n=0
while [ -n "$s" ]; do
  kill -STOP $s 2>/dev/null
  t=$(steppids) || { echo "cannot list the processes of the step" >&2; exit 1; }
  new=; for x in $t; do case " $s " in *" $x "*) ;; *) new="$new $x";; esac; done
  [ -n "$new" ] || break
  s="$s$new"; n=$((n + 1))
  [ "$n" -lt 50 ] || { echo "the step keeps starting processes: $s" >&2; exit 1; }
done
[ -z "$g" ] || kill -KILL -- "-$g" 2>/dev/null
[ -z "$s" ] || kill -KILL $s 2>/dev/null
n=0
while :; do
  l=$(steppids) || { echo "cannot list the processes of the step" >&2; exit 1; }
  [ -n "$l" ] || break
  n=$((n + 1))
  [ "$n" -lt 20 ] || { echo "processes of the step left: $l" >&2; exit 1; }
  sleep 0.1 2>/dev/null || sleep 1
done
[ -z "$g" ] || rm -f "$p" "$c"`

// cleanScript removes the group file $1 and marker $2 of a step its wrapper could not clean up after.
const cleanScript = `p=$(git rev-parse --git-path "$1") && c=$(git rev-parse --git-path "$2") && rm -f "$p" "$c"`

// CannotCleanLog is a step whose group file could not be removed after its timeout or fanind's stop.
const CannotCleanLog = "verify: cannot remove the group file of a stopped step"

// CannotCutLog is a step the hold's limit asked to end whose processes could not be ended; it keeps its lease and its
// place in the drain until its command returned (SCENARIOS RP-59).
const CannotCutLog = "verify: cannot end the step the drain cut"

// stepFiles names the group file and cancel marker of one step run.
type stepFiles struct{ group, cancel string }

// newStepFiles names the files of a new step run, unique across steps and restarts.
func newStepFiles() stepFiles {
	id := stepFilePrefix + strings.ToLower(rand.Text())
	return stepFiles{group: id + stepFileSuffix, cancel: id + ".cancel"}
}

// wrapped is the argv that runs step under wrapScript.
func (f stepFiles) wrapped(step string) []string {
	return []string{hook.Shell, hook.ShellFlag, wrapScript, hook.Shell, f.group, f.cancel, step}
}

// killOnEnd ends every process of the step on its host once the tier's run ended or the hold's limit cut it; the
// returned stop waits for a kill in progress and reports whether a kill failed. A failed kill is logged and the step
// runs on to its end or its limit (SCENARIOS VF-66, RP-59).
func (s *Service) killOnEnd(ctx context.Context, c *tier, f stepFiles) func() bool {
	done, finished := make(chan struct{}), make(chan struct{})
	failed := false
	safego.Go(ctx, s.d.Log, func(ctx context.Context) {
		defer close(finished)
		select {
		case <-done:
			return
		case <-c.end.Done():
		case <-c.cut:
		}
		failed = !s.killStep(ctx, c, f)
	})
	return func() bool {
		close(done)
		<-finished
		return failed
	}
}

// killStep runs killScript for the step's files on its host and reports whether no process of the step is left; a
// failure is logged as the end's or the cut's.
func (s *Service) killStep(ctx context.Context, c *tier, f stepFiles) bool {
	_, err := c.r.Run(ctx, runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, killScript, hook.Shell, f.group,
		f.cancel}, Dir: c.tree, Env: c.env, Timeout: killTimeout})
	if err == nil {
		return true
	}
	if _, ended := c.end.ended(); ended {
		c.log.WarnContext(ctx, CannotEndLog, "err", err)
	} else {
		c.log.WarnContext(ctx, CannotCutLog, "err", err)
	}
	return false
}

// untilStepGone kills the step again, every killRetry, until no process of it is left or fanind stops (run ends), so
// a step whose command returned while a process of it may live on keeps its lease, its count and its stage; it
// reports whether the step is gone (SCENARIOS VF-66, RP-59).
func (s *Service) untilStepGone(run context.Context, c *tier, f stepFiles) bool {
	for !s.killStep(run, c, f) {
		select {
		case <-s.d.Clock.After(killRetry):
		case <-run.Done():
			return false
		}
	}
	return true
}

// removeStepFiles removes the files of a step that was stopped (timeout, fanind's stop) before its wrapper could.
func (s *Service) removeStepFiles(ctx context.Context, c *tier, f stepFiles) {
	_, err := c.r.Run(context.WithoutCancel(ctx), runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, cleanScript,
		hook.Shell, f.group, f.cancel}, Dir: c.tree, Env: c.env, Timeout: killTimeout})
	if err != nil {
		c.log.WarnContext(ctx, CannotCleanLog, "err", err)
	}
}
