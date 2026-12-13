// Package mergecheck fails a merge commit that keeps conflict markers or silently drops a file the branch added.
package mergecheck

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/runtime"
)

// Modes of Check.
const (
	// Markers checks the tracked files for conflict markers.
	Markers = "markers"
	// Dropped checks HEAD, a merge, for branch-added files it deleted.
	Dropped = "dropped"
	// All is both.
	All = "all"

	exitFinding = 1
	timeout     = time.Minute
)

// ErrBadMerge is a merge with conflict markers or a dropped branch file; the error text lists them.
var ErrBadMerge = errors.New("mergecheck: bad merge")

// ErrRun is a check that could not run; it is never a verdict.
var ErrRun = errors.New("mergecheck: cannot run the check")

//go:embed check.sh
var script string

// Script is the check as a bash script, for a CI target to run the same code.
func Script() string { return script }

// Check runs the mode's check in dir through r. A finding is ErrBadMerge with the report, anything else ErrRun.
func Check(ctx context.Context, r runtime.Runner, dir, mode string) error {
	return CheckRev(ctx, r, dir, mode, "HEAD")
}

// CheckRev is Check for the merge commit rev instead of HEAD.
func CheckRev(ctx context.Context, r runtime.Runner, dir, mode, rev string) error {
	_, err := r.Run(ctx, runtime.Cmd{Argv: Argv(dir, mode, rev), Timeout: timeout})
	if err == nil {
		return nil
	}
	var exit *runtime.ExitError
	if errors.As(err, &exit) && exit.Code == exitFinding {
		return fmt.Errorf("%w: %s", ErrBadMerge, strings.TrimSpace(exit.StderrTail))
	}
	return fmt.Errorf("%w in %s: %w; run internal/mergecheck/check.sh by hand", ErrRun, dir, err)
}

// Argv is the command line of the check for the merge commit rev in dir.
func Argv(dir, mode, rev string) []string {
	return []string{"bash", "-c", script, "check-merge", mode, dir, rev}
}
