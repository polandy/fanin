package sched

import (
	"bytes"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// errorReporter is the part of a test the guard reports to.
type errorReporter interface {
	Errorf(format string, args ...any)
}

// loopGoroutines maps the goroutine ID of each harness's Run to its errorReporter (SCENARIOS WD-26).
var loopGoroutines sync.Map

// knownInline are the adapter calls the loop still makes inline, each a follow-up to move off the loop; any other
// adapter call on the loop fails the test (SCENARIOS WD-26).
var knownInline = map[string]bool{
	"Gates.For":                true,
	"Forge.PR":                 true,
	"ReviewText.ReviewText":    true,
	"FailLog.FailedLog":        true,
	"BaseCI.BaseChecks":        true,
	"Busy.Busy":                true,
	"Runtime.Observe":          true,
	"Runtime.Prompt":           true,
	"Runtime.Stop":             true,
	"Worktrees.Remove":         true,
	"Worktrees.DeleteBranch":   true,
	"Worktrees.RemoveDetached": true,
	"Notifier.Notify":          true,
}

// goroutineID parses the current goroutine's ID off its stack header.
func goroutineID() uint64 {
	buf := make([]byte, 64)
	buf = buf[:runtime.Stack(buf, false)]
	buf = bytes.TrimPrefix(buf, []byte("goroutine "))
	id, err := strconv.ParseUint(string(buf[:bytes.IndexByte(buf, ' ')]), 10, 64)
	if err != nil {
		panic("sched test: unreadable goroutine header: " + err.Error())
	}
	return id
}

// runOnLoop runs the scheduler's Run on the current goroutine, marked as a loop goroutine.
func runOnLoop(t errorReporter, run func() error) error {
	id := goroutineID()
	loopGoroutines.Store(id, t)
	defer loopGoroutines.Delete(id)
	return run()
}

// offLoop fails the test whose loop goroutine makes adapter call outside knownInline (SCENARIOS WD-26).
func offLoop(call string) {
	t, ok := loopGoroutines.Load(goroutineID())
	if ok && !knownInline[call] {
		t.(errorReporter).Errorf("adapter call %s ran on the scheduler loop; run it off the loop and post the answer", call)
	}
}

// guardProbe records what the guard reports.
type guardProbe struct{ errs []string }

func (g *guardProbe) Errorf(format string, args ...any) {
	g.errs = append(g.errs, fmt.Sprintf(format, args...))
}

func TestLoopGuard(t *testing.T) {
	t.Run("WD-26_an_adapter_call_on_the_loop_fails_the_test", func(t *testing.T) {
		probe := &guardProbe{}
		id := goroutineID()
		loopGoroutines.Store(id, probe)
		offLoop("Changes.PRFiles")
		offLoop("Gates.For")
		loopGoroutines.Delete(id)
		offLoop("Changes.PRFiles")
		if len(probe.errs) != 1 || !strings.Contains(probe.errs[0], "Changes.PRFiles") {
			t.Errorf("guard reports = %q, want one for the unlisted call on the loop", probe.errs)
		}
	})
}
