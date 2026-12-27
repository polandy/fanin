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

// wrapScript runs step $3 after writing its process group to git dir file $1; marker $2 means: cancelled, do not start.
const wrapScript = `p=$(git rev-parse --git-path "$1" 2>/dev/null) && c=$(git rev-parse --git-path "$2" 2>/dev/null) ||
exec sh -c "$3"
g=$(cut -d ' ' -f 5 /proc/$$/stat 2>/dev/null || ps -o pgid= -p $$ 2>/dev/null | tr -d ' ')
printf '%s\n' "${g:-none}" > "$p"
if [ -e "$c" ]; then rm -f "$p" "$c"; exit 125; fi
sh -c "$3"; s=$?
rm -f "$p"
exit $s`

// killScript ends the process group in git dir file $1 and leaves marker $2 for a step that has not started yet.
const killScript = `p=$(git rev-parse --git-path "$1") && c=$(git rev-parse --git-path "$2") || exit 1
: > "$c" || exit 1
[ -e "$p" ] || exit 0
g=$(cat "$p")
case $g in ''|*[!0-9]*) echo "no process group in $p: $g" >&2; exit 1;; esac
[ "$g" -gt 1 ] || { echo "refused process group $g" >&2; exit 1; }
kill -KILL -- "-$g" 2>/dev/null || [ ! -e "$p" ] || { echo "cannot signal process group $g" >&2; exit 1; }
rm -f "$p" "$c"`

// cleanScript removes the group file $1 and marker $2 of a step its wrapper could not clean up after.
const cleanScript = `p=$(git rev-parse --git-path "$1") && c=$(git rev-parse --git-path "$2") && rm -f "$p" "$c"`

// CannotCleanLog is a step whose group file could not be removed after its timeout or fanind's stop.
const CannotCleanLog = "verify: cannot remove the group file of a stopped step"

// CannotCutLog is a step the drain's cut stopped whose processes could not be ended on its host.
const CannotCutLog = "verify: cannot end the step the drain cut"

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
// returned stop waits for a kill in progress and reports whether a kill failed. A failed kill is logged and the step
// runs on to its end or its limit (SCENARIOS VF-66, RP-59).
func (s *Service) killOnStop(ctx context.Context, c *tier, f stepFiles) func() bool {
	done, finished := make(chan struct{}), make(chan struct{})
	failed := false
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
		// the cut ends ctx; the kill still completes, within killTimeout
		_, err := c.r.Run(context.WithoutCancel(ctx), runtime.Cmd{Argv: []string{hook.Shell, hook.ShellFlag, killScript,
			hook.Shell, f.group, f.cancel}, Dir: c.tree, Env: c.env, Timeout: killTimeout})
		if err != nil {
			failed = true
			if _, ended := c.end.ended(); ended {
				c.log.WarnContext(ctx, CannotEndLog, "err", err)
			} else {
				c.log.WarnContext(ctx, CannotCutLog, "err", err)
			}
		}
	})
	return func() bool {
		close(done)
		<-finished
		return failed
	}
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
