package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	// NondetParkedDetail is the task detail of a PR parked on the fix of a nondeterministic red test: %s is the
	// tests, then the fix tasks.
	NondetParkedDetail = "parked: %s is nondeterministic (the diff touches no source_paths); fix %s must merge"
	// NondetEventDetail is the suspect_test detail of that red.
	NondetEventDetail = "%s is red on head %s but passed %s, and the diff touches no source_paths: nondeterministic; " +
		"fix task %s, no fix nudge"
	// NondetFixText is the text of the fix task of a nondeterministic red test.
	NondetFixText = "%s\n\nTask %s (PR #%d, head %s) went red in %s, but its diff touches no source_paths and the test " +
		"passed %s. The test is nondeterministic. Find the root cause and fix it for good; never a retry, a longer " +
		"timeout, a skip or a sleep. "
	// nondetOnMain and nondetEarlier say where the test passed.
	nondetOnMain  = "on main at %s"
	nondetEarlier = "on an earlier head of the PR"
)

// nondetRed is one CI red under the nondeterministic rule: the PR, its red result, the log digest and its tests.
type nondetRed struct {
	p        config.Project
	run      model.Run
	pr       int
	res      gate.Result
	rendered string
	tests    []string
}

// nondetCandidate reports whether a red can be nondeterministic: a CI-only red of a project with source_paths whose
// readable diff touches none of them.
func nondetCandidate(p config.Project, res gate.Result, files []string, filesErr error) bool {
	if len(p.SourcePaths) == 0 || res.Cause != gate.CauseCI || len(res.Also) > 0 || len(files) == 0 {
		return false
	}
	return filesErr == nil && len(scope.Inside(p.SourcePaths, files)) == 0
}

// nondeterministicRed parks the PR of run on a fix task and sends no nudge when its CI red names tests that passed
// on main or on an earlier head of the PR while the diff files touch no source_paths of p (SCENARIOS TR-11). handled
// is false for any other red, and when the files, the log or a test's result on main cannot be read.
func (s *Scheduler) nondeterministicRed(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result, files []string, filesErr error) (handled bool, err error) {
	if s.d.FailLog == nil || !nondetCandidate(p, res, files, filesErr) {
		return false, nil
	}
	d := s.ciDigest(ctx, p, run, pr)
	if d.Unreadable != "" || len(d.Tests()) == 0 {
		return false, nil
	}
	nr := nondetRed{p: p, run: run, pr: pr, res: res, rendered: d.Render(digest.MaxBytes), tests: d.Tests()}
	last, known, err := s.latestVerdict(ctx, run.TaskID)
	if err != nil {
		return false, err
	}
	if known && last.State == model.VerdictGreen && last.Head != "" && last.Head != res.Head {
		where := map[string]string{}
		for _, test := range nr.tests {
			where[model.SuspectKey(test)] = nondetEarlier
		}
		return true, s.parkNondeterministic(ctx, nr, where)
	}
	s.goCounted(ctx, s.logFor(p.Name, run.TaskID, run.ID), func(ctx context.Context) {
		mains := s.mainResults(ctx, p, run, nr.tests)
		s.post(ctx, func(ctx context.Context) { s.nondetOnMain(ctx, nr, mains) })
	})
	return true, nil
}

// nondetOnMain parks the PR when every test passed on main, else the red takes its normal path.
func (s *Scheduler) nondetOnMain(ctx context.Context, nr nondetRed, mains map[string]MainTest) {
	if ctx.Err() != nil || s.gone(ctx, nr.run.TaskID) {
		return
	}
	where := map[string]string{}
	for _, test := range nr.tests {
		key := model.SuspectKey(test)
		main, ok := mains[key]
		if !ok || !main.Passed {
			where = nil
			break
		}
		where[key] = fmt.Sprintf(nondetOnMain, main.Head)
	}
	again, err := s.overtaken(ctx, nr.p, nr.run, nr.pr, nr.res)
	switch {
	case again || err != nil:
	case where != nil:
		err = s.parkNondeterministic(ctx, nr, where)
	default:
		err = s.redPR(ctx, nr.p, nr.run, nr.pr, nr.res)
	}
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: park %s on a nondeterministic red: %w", nr.run.TaskID, err))
	}
}

// parkNondeterministic queues the fix task of each test and pauses the task of run on them, without a nudge; where
// says per test key where it passed.
func (s *Scheduler) parkNondeterministic(ctx context.Context, nr nondetRed, where map[string]string) error {
	timers, err := s.taskTimers(ctx, nr.run.TaskID)
	if err != nil {
		return err
	}
	var fixes, keys []string
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		fixes, keys = fixes[:0], keys[:0]
		for _, test := range nr.tests {
			key := model.SuspectKey(test)
			if slices.Contains(keys, key) {
				continue
			}
			fix, err := nr.queue(ctx, tx, key, where[key])
			if err != nil {
				return err
			}
			keys, fixes = append(keys, key), append(fixes, string(fix))
		}
		detail := fmt.Sprintf(NondetParkedDetail, strings.Join(keys, ", "), strings.Join(fixes, ", "))
		if err := tx.SetTaskStateCause(ctx, nr.run.TaskID, model.TaskPaused, model.StopOther, detail); err != nil {
			return err
		}
		return disarm(ctx, tx, timers)
	})
	if err != nil {
		return fmt.Errorf("sched: park task %s on the fix of a nondeterministic red: %w", nr.run.TaskID, err)
	}
	return nil
}

// queue queues the fix task of test key, records the suspect and its wait and appends the suspect_test event.
func (nr nondetRed) queue(ctx context.Context, tx *store.Tx, key, where string) (model.TaskID, error) {
	text := fmt.Sprintf(NondetFixText, SuspectFixTitle+key, nr.run.TaskID, nr.pr, nr.res.Head, key, where) +
		SuspectFixGuide + "\n\nCI log digest:\n" + nr.rendered
	fix, err := queueFlakyFix(ctx, tx, nr.p, nr.run, key, text)
	if err != nil {
		return "", err
	}
	if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: nr.p.Name, Test: key, TaskID: nr.run.TaskID,
		RunID: nr.run.ID, FixTask: fix}); err != nil {
		return "", err
	}
	if err := tx.AddSuspectWait(ctx, nr.p.Name, key, nr.run.TaskID); err != nil {
		return "", err
	}
	return fix, suspectEvent(ctx, tx, nr.p, nr.run, fmt.Sprintf(NondetEventDetail, key, nr.res.Head, where, fix))
}

// redOrPark parks the PR on a nondeterministic red's fix task (TR-11), else sends the red down its normal path.
func (s *Scheduler) redOrPark(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
	files []string, filesErr error) error {
	if handled, err := s.nondeterministicRed(ctx, p, run, pr, res, files, filesErr); handled || err != nil {
		return err
	}
	return s.redPR(ctx, p, run, pr, res)
}
