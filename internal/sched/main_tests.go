package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

// MainTests reads which of tests pass on the current head of a project's base branch.
type MainTests interface {
	TestsOnMain(ctx context.Context, p config.Project, tests []string) (map[string]MainTest, error)
}

// CIMainTests answers from the base head's CI: all checks green means the test passes; a red check passes the test
// unless its failed log names it; a red log that names no test is unknown.
type CIMainTests struct {
	CI   BaseCI
	Logs BaseFailLogs
}

// TestsOnMain reads the base head's checks and, when one is red, its failed log, once for all tests.
func (c CIMainTests) TestsOnMain(ctx context.Context, p config.Project, tests []string) (map[string]MainTest, error) {
	head, err := c.CI.BaseChecks(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("sched: read the checks of %s on %s: %w", p.Base, p.Name, err)
	}
	out := make(map[string]MainTest, len(tests))
	red := false
	for _, ch := range head.Checks {
		switch ch.State {
		case forge.CheckFailure, forge.CheckCancelled:
			red = true
		case forge.CheckPending:
			return nil, fmt.Errorf("%w: check %s of %s is pending on %s; wait for it", ErrMainUnknown, ch.Name,
				head.SHA, p.Base)
		}
	}
	if !red {
		for _, test := range tests {
			out[test] = MainTest{Head: head.SHA, Passed: true}
		}
		return out, nil
	}
	raw, err := c.Logs.FailedLogOn(ctx, p, head.SHA)
	if err != nil {
		return nil, fmt.Errorf("sched: read the failed log of %s on %s: %w", head.SHA, p.Name, err)
	}
	names := digest.Parse(raw).Tests()
	if len(names) == 0 {
		return nil, fmt.Errorf("%w: %s on %s is red and its log names no test; read the run by hand", ErrMainUnknown,
			head.SHA, p.Base)
	}
	for _, test := range tests {
		failed := slices.ContainsFunc(names, func(name string) bool {
			return name == test || strings.HasSuffix(name, "."+test) || strings.HasSuffix(name, "/"+test)
		})
		out[test] = MainTest{Head: head.SHA, Passed: !failed}
	}
	return out, nil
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
