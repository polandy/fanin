package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
)

// ErrMainUnknown is a main result that cannot be told: a pending check or no readable log.
var ErrMainUnknown = errors.New("sched: result of the base branch is unknown")

// MainTest is the result of one test on the head of a project's base branch.
type MainTest struct {
	// Head is the base head sha the result is for.
	Head string
	// Passed is true when the test passes on Head.
	Passed bool
}

// MainTests reads whether a test passes on the current head of a project's base branch.
type MainTests interface {
	TestOnMain(ctx context.Context, p config.Project, test string) (MainTest, error)
}

// CIMainTests answers from the base head's CI: all checks green means the test passes; a red check passes the test
// unless its failed log names it; a red log that names no test is unknown.
type CIMainTests struct {
	CI   BaseCI
	Logs BaseFailLogs
}

// TestOnMain reads the base head's checks and, when one is red, its failed log.
func (c CIMainTests) TestOnMain(ctx context.Context, p config.Project, test string) (MainTest, error) {
	head, err := c.CI.BaseChecks(ctx, p)
	if err != nil {
		return MainTest{}, fmt.Errorf("sched: read the checks of %s on %s: %w", p.Base, p.Name, err)
	}
	red := false
	for _, ch := range head.Checks {
		switch ch.State {
		case forge.CheckFailure, forge.CheckCancelled:
			red = true
		case forge.CheckPending:
			return MainTest{}, fmt.Errorf("%w: check %s of %s is pending on %s; wait for it", ErrMainUnknown, ch.Name,
				head.SHA, p.Base)
		}
	}
	if !red {
		return MainTest{Head: head.SHA, Passed: true}, nil
	}
	raw, err := c.Logs.FailedLogOn(ctx, p, head.SHA)
	if err != nil {
		return MainTest{}, fmt.Errorf("sched: read the failed log of %s on %s: %w", head.SHA, p.Name, err)
	}
	names := digest.Parse(raw).Tests()
	if len(names) == 0 {
		return MainTest{}, fmt.Errorf("%w: %s on %s is red and its log names no test; read the run by hand", ErrMainUnknown,
			head.SHA, p.Base)
	}
	for _, name := range names {
		if name == test || strings.HasSuffix(name, "."+test) || strings.HasSuffix(name, "/"+test) {
			return MainTest{Head: head.SHA}, nil
		}
	}
	return MainTest{Head: head.SHA, Passed: true}, nil
}

const (
	// MainGreenDetail is the suspect_test detail of a test that passes on main: no fix task, the branch owns the red.
	MainGreenDetail = "no fix task queued: %s passes on main at %s; the red belongs to the branch"
	// MainRedDetail is the suspect_test detail of a test that fails on main too.
	MainRedDetail = "%s fails on main at %s as well; fix task queue rules apply"
	// MainGreenNote is the fix nudge's line for a test that passes on main.
	MainGreenNote = "%s passes on main (head %s), so the cause is in your own diff, even if the test file is not in it."
	// MainUnreadDetail is the log line of a main result that could not be read.
	MainUnreadDetail = "sched: result of the suspect test on main unreadable; queueing as before"
)
