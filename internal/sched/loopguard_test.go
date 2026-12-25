package sched

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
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
	"Gates.For":             true,
	"Forge.PR":              true,
	"ReviewText.ReviewText": true,
	"BaseCI.BaseChecks":     true,
	"Busy.Busy":             true,
	"Runtime.Observe":       true,
	"Runtime.Prompt":        true,
	"Notifier.Notify":       true,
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

// onLoopGoroutine says whether the caller runs on a harness's loop.
func onLoopGoroutine() bool {
	_, ok := loopGoroutines.Load(goroutineID())
	return ok
}

// guardedFiles fails the test whose loop deletes a run directory (SCENARIOS WD-26).
type guardedFiles struct{ RunFiles }

func (g guardedFiles) RemoveRunDir(path string) error {
	offLoop("Files.RemoveRunDir")
	return g.RunFiles.RemoveRunDir(path)
}

func (g guardedFiles) RemoveRemoteRunDir(ctx context.Context, p config.Project, run model.RunID) error {
	offLoop("Files.RemoveRemoteRunDir")
	return g.RunFiles.RemoveRemoteRunDir(ctx, p, run)
}

// offLoop fails the test whose loop goroutine makes adapter call outside knownInline (SCENARIOS WD-26).
func offLoop(call string) {
	t, ok := loopGoroutines.Load(goroutineID())
	if ok && !knownInline[call] {
		t.(errorReporter).Errorf("adapter call %s ran on the scheduler loop; run it off the loop and post the answer", call)
	}
}

// The failed-log reads, which never run on the loop (SCENARIOS GH-114).
const (
	callFailedLog   = "FailLog.FailedLog"
	callFailedLogOn = "BaseLog.FailedLogOn"
)

// guardedLogs reports the reads of any FailLogs to the guard, whether or not the fake does.
type guardedLogs struct{ FailLogs }

func (g guardedLogs) FailedLog(ctx context.Context, p config.Project, pr int) (string, error) {
	offLoop(callFailedLog)
	return g.FailLogs.FailedLog(ctx, p, pr)
}

// guardedBaseLogs is guardedLogs of a reader that also reads the log of a commit.
type guardedBaseLogs struct {
	guardedLogs
	base BaseFailLogs
}

func (g guardedBaseLogs) FailedLogOn(ctx context.Context, p config.Project, sha string) (string, error) {
	offLoop(callFailedLogOn)
	return g.base.FailedLogOn(ctx, p, sha)
}

// guardedCheckLogs is guardedLogs of a reader that also reads the checks of a commit.
type guardedCheckLogs struct {
	guardedLogs
	BaseChecks
}

// guardLogs wraps fl with the optional reads it offers.
func guardLogs(fl FailLogs) FailLogs {
	if fl == nil {
		return nil
	}
	g := guardedLogs{fl}
	base, hasBase := fl.(BaseFailLogs)
	checks, hasChecks := fl.(BaseChecks)
	switch {
	case hasBase && hasChecks:
		panic("sched test: guardLogs lacks a wrapper for a log reader with FailedLogOn and ChecksOn")
	case hasBase:
		return guardedBaseLogs{g, base}
	case hasChecks:
		return guardedCheckLogs{g, checks}
	}
	return g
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
	for _, call := range []string{"Runtime.Stop", "Worktrees.Remove", "Worktrees.RemoveDetached", "Worktrees.DeleteBranch",
		"Files.RemoveRunDir", "Files.RemoveRemoteRunDir"} {
		t.Run("WD-26_"+call+"_is_no_known_inline_call", func(t *testing.T) {
			if knownInline[call] {
				t.Errorf("%s may run on the loop, want every removal of the reaper off it", call)
			}
		})
	}
}
