package verify

import (
	"context"
	"crypto/rand"
	"errors"
	"strconv"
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

// wrapScript runs step $3 after writing its process group to git dir file $1; marker $2 means: cancelled, do not start.
const wrapScript = `p=$(git rev-parse --git-path "$1" 2>/dev/null) && c=$(git rev-parse --git-path "$2" 2>/dev/null) ||
exec sh -c "$3"
g=$(cut -d ' ' -f 5 /proc/$$/stat 2>/dev/null || ps -o pgid= -p $$ 2>/dev/null | tr -d ' ')
printf '%s\n' "${g:-none}" > "$p"
if [ -e "$c" ]; then rm -f "$p" "$c"; exit 125; fi
sh -c "$3"; s=$?
rm -f "$p"
exit $s`

// killNoGroup is killScript's exit without a group file: the step has not started or has ended; the marker stays.
const killNoGroup = 3

// killRetry is how long a failed kill after the drain's cut waits before it is repeated.
const killRetry = time.Minute

// killScript ends the process group in git dir file $1 and leaves marker $2 for a step that has not started yet; a
// group already gone counts as ended.
var killScript = `p=$(git rev-parse --git-path "$1") && c=$(git rev-parse --git-path "$2") || exit 1
: > "$c" || exit 1
[ -e "$p" ] || exit ` + strconv.Itoa(killNoGroup) + `
g=$(cat "$p")
case $g in ''|*[!0-9]*) echo "no process group in $p: $g" >&2; exit 1;; esac
[ "$g" -gt 1 ] || { echo "refused process group $g" >&2; exit 1; }
if ! e=$(LC_ALL=C kill -KILL -- "-$g" 2>&1); then
  case $e in
  *"No such process"*) ;;
  *) [ ! -e "$p" ] || { echo "cannot signal process group $g: $e" >&2; exit 1; } ;;
  esac
fi
rm -f "$p" "$c"`

// killOutcome is what a kill on the step's host found.
type killOutcome int

const (
	killNotRun killOutcome = iota // no kill ran
	killEnded                     // the group was killed or already gone; the kill removed both files
	killNoFile                    // no group file: the marker stays for a wrapper that has not started
	killFailed                    // unknown: the step may still run
)

// cleanScript removes the group file $1 and marker $2 of a step its wrapper could not clean up after.
const cleanScript = `p=$(git rev-parse --git-path "$1") && c=$(git rev-parse --git-path "$2") && rm -f "$p" "$c"`

// CannotCleanLog is a step whose group file could not be removed after its timeout or fanind's stop.
const CannotCleanLog = "verify: cannot remove the group file of a stopped step"

// CannotCutLog is a step the drain's cut stopped whose processes could not be ended on its host.
const CannotCutLog = "verify: cannot end the step the drain cut"

// CutEndedLog is a step the drain cut whose group a repeated kill confirmed gone; its host lease is free again.
const CutEndedLog = "verify: the step the drain cut has ended"

// stepFiles names the group file and cancel marker of one step run.
type stepFiles struct{ group, cancel string }

// newStepFiles names the files of a new step run, unique across steps and restarts.
func newStepFiles() stepFiles {
	id := stepFilePrefix + strings.ToLower(rand.Text())
	return stepFiles{group: id + ".pgid", cancel: id + ".cancel"}
}

// wrapped is the argv that runs step under wrapScript.
func (f stepFiles) wrapped(step string) []string {
	return []string{hook.Shell, hook.ShellFlag, wrapScript, hook.Shell, f.group, f.cancel, step}
}

// killOnStop ends the step's process group on its host once the tier's run ended or the drain cut the tier; the
// returned stop waits for a kill in progress and reports what it found. A failed kill is logged (SCENARIOS VF-66,
// RP-59).
func (s *Service) killOnStop(ctx context.Context, c *tier, f stepFiles) func() killOutcome {
	done, finished := make(chan struct{}), make(chan struct{})
	outcome := killNotRun
	safego.Go(ctx, s.d.Log, func(ctx context.Context) {
		defer close(finished)
		select {
		case <-done:
			// the cut also ends the local call, which may return before this select sees the cut
			if !isClosed(c.cut) {
				return
			}
		case <-c.end.Done():
		case <-c.cut:
		}
		var err error
		if outcome, err = kill(ctx, c, f); outcome != killFailed {
			return
		}
		if _, ended := c.end.ended(); ended {
			c.log.WarnContext(ctx, CannotEndLog, "err", err)
		} else {
			c.log.WarnContext(ctx, CannotCutLog, "err", err)
		}
	})
	return func() killOutcome {
		close(done)
		<-finished
		return outcome
	}
}

// kill runs killScript for f on the step's host and sorts its answer.
func kill(ctx context.Context, c *tier, f stepFiles) (killOutcome, error) {
	// the cut ends ctx; the kill still completes, within killTimeout
	_, err := c.r.Run(context.WithoutCancel(ctx), runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, killScript,
		hook.Shell, f.group, f.cancel}, Dir: c.tree, Env: c.env, Timeout: killTimeout})
	var exit *runtime.ExitError
	switch {
	case err == nil:
		return killEnded, nil
	case errors.As(err, &exit) && exit.Code == killNoGroup:
		return killNoFile, nil
	default:
		return killFailed, err
	}
}

// retryKill repeats a failed kill of a cut step every killRetry until the host confirms its group gone, then calls
// release; fanind's stop ends it with the lease still held (SCENARIOS RP-59).
func (s *Service) retryKill(ctx context.Context, c *tier, f stepFiles, release func()) {
	safego.Go(context.WithoutCancel(ctx), s.d.Log, func(ctx context.Context) {
		for {
			select {
			case <-s.d.Clock.After(killRetry):
			case <-s.d.Stop:
				return
			}
			if outcome, err := kill(ctx, c, f); outcome == killFailed {
				c.log.DebugContext(ctx, CannotCutLog, "err", err)
				continue
			}
			c.log.InfoContext(ctx, CutEndedLog)
			if release != nil {
				release()
			}
			return
		}
	})
}

// untilStopped is ctx that also ends when the tier's run ended or the drain cut the tier; stop releases it.
func (s *Service) untilStopped(ctx context.Context, c *tier) (context.Context, context.CancelFunc) {
	wait, stop := context.WithCancel(ctx)
	if c.end == nil && c.cut == nil {
		return wait, stop
	}
	safego.Go(wait, s.d.Log, func(wait context.Context) {
		select {
		case <-c.end.Done():
			stop()
		case <-c.cut:
			stop()
		case <-wait.Done():
		}
	})
	return wait, stop
}

// removeStepFiles removes the files of a step that was stopped (timeout, fanind's stop) before its wrapper could.
func (s *Service) removeStepFiles(ctx context.Context, c *tier, f stepFiles) {
	_, err := c.r.Run(context.WithoutCancel(ctx), runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, cleanScript,
		hook.Shell, f.group, f.cancel}, Dir: c.tree, Env: c.env, Timeout: killTimeout})
	if err != nil {
		c.log.WarnContext(ctx, CannotCleanLog, "err", err)
	}
}
