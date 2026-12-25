package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/scope"
)

// The failures a repeated red hands the owner and the next run (SCENARIOS GH-53).
const (
	// DiagnosisFailedNote names a diagnosis run whose first report carried no push and no stated blocker.
	DiagnosisFailedNote = "the diagnosis run failed: it reported without a push or a stated blocker"
	// StepLead leads the red step and its first error line of a repeated red's owner detail (SCENARIOS GH-77).
	StepLead = "red step: "
	// FailingLead leads the failing tests of a repeated red's owner detail.
	FailingLead = "failing: "
	// AssertLead leads the first assertion lines of a repeated red's owner detail.
	AssertLead = "assertion: "
	// ErrorsLead leads the error lines of a repeated red's owner detail (SCENARIOS GH-76).
	ErrorsLead = "errors: "
	// NoLogLead leads the reason no failed CI log could be read in a repeated red's owner detail (SCENARIOS GH-76).
	NoLogLead = "no CI log could be read: "
	// ownerTests, ownerAsserts and ownerErrors are how many test names, assertion and error lines the owner detail
	// carries.
	ownerTests, ownerAsserts, ownerErrors = 3, 3, 3
)

// ciDigest reads the failed CI log of PR pr into a digest; an unreadable log is warned about and the digest says so.
func (s *Scheduler) ciDigest(ctx context.Context, p config.Project, run model.Run, pr int) digest.Digest {
	if s.d.FailLog == nil {
		return digest.Digest{}
	}
	raw, err := s.d.FailLog.FailedLog(ctx, p, pr)
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: failed step log unreadable; the digest says so",
			"pr", pr, "err", err)
		return digest.Unreadable(err)
	}
	return digest.Parse(raw)
}

// askRepeatedRed asks the owner about a red that fix rounds did not clear, lead first: a failed diagnosis run is
// named, an unreadable log names its reason, the failing tests, error lines and first assertion lines ride along,
// and a test or lint failure inside the task's paths recommends resume instead of cancel; the detail is capped at
// model.FieldCap, assertions cut first, and the question is never auto-answered; resume recommends resume whatever
// the log says, as the breaker's ask does (SCENARIOS GH-33, GH-53, GH-76).
func (s *Scheduler) askRepeatedRed(ctx context.Context, p config.Project, run model.Run, pr int, lead string,
	resume bool) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	failed, err := s.diagnosisFailed(ctx, run)
	if err != nil {
		return err
	}
	d := s.ciDigest(ctx, p, run, pr)
	parts := []string{lead}
	if failed {
		parts = append(parts, DiagnosisFailedNote)
	}
	if d.Unreadable != "" {
		parts = append(parts, NoLogLead+d.Unreadable)
	}
	if step := redStep(d); step != "" {
		parts = append(parts, StepLead+step)
	}
	tests := d.Tests()
	if len(tests) > 0 {
		parts = append(parts, FailingLead+strings.Join(tests[:min(len(tests), ownerTests)], ", "))
	}
	if lines := causeLines(d, len(tests) > 0); len(lines) > 0 {
		parts = append(parts, ErrorsLead+strings.Join(lines[:min(len(lines), ownerErrors)], " | "))
	}
	if lines := assertionLines(d); len(lines) > 0 {
		parts = append(parts, AssertLead+strings.Join(lines[:min(len(lines), ownerAsserts)], " | "))
	}
	var attrs model.Attrs
	cause := model.StopOther
	if resume || ownCodeFailure(d, task.AllowedPaths) {
		attrs, cause = model.Attrs{model.AttrResume: model.AttrTrue}, model.StopOwnRed
	}
	return s.askOwnerAttrs(ctx, p, run, cause, attrs, fixedDetail(model.CapField(strings.Join(parts, "; "))))
}

// causeLines are the error lines of every job of d; without any and without failing tests, the first error line of
// each job, else its last log line, so a repeated red is never named by its check alone (SCENARIOS GH-76).
func causeLines(d digest.Digest, hasTests bool) []string {
	var lines []string
	for _, j := range d.Jobs {
		lines = append(lines, j.Errors...)
	}
	if len(lines) > 0 || hasTests {
		return lines
	}
	for _, j := range d.Jobs {
		last := j.Excerpt[strings.LastIndexByte(j.Excerpt, '\n')+1:]
		if l := cmp.Or(j.FirstError, digest.NormaliseError(last)); l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// assertionLines are the assertion lines of every job of d that name no failing test, in job order.
func assertionLines(d digest.Digest) []string {
	var lines []string
	for _, j := range d.Jobs {
		for _, l := range j.Assertions {
			if !slices.ContainsFunc(j.Tests, func(t string) bool { return strings.Contains(l, t) }) {
				lines = append(lines, l)
			}
		}
	}
	return lines
}

// redStep names the first failed step of d with its first error line; empty when the log names neither.
func redStep(d digest.Digest) string {
	for _, j := range d.Jobs {
		line := cmp.Or(j.FirstError, firstOf(j.Findings), firstOf(j.Errors))
		if label := j.Label(); label != "" || line != "" {
			return strings.TrimSuffix(label+": "+line, ": ")
		}
	}
	return ""
}

func firstOf(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

// ownCodeFailure reports whether every failed job of d is a deterministic red in the task's own code: failing
// tests in test files, or lint findings in files, inside paths; no paths holds every file, and a timeout or an
// unreadable log is never one (SCENARIOS GH-53, GH-77).
func ownCodeFailure(d digest.Digest, paths []string) bool {
	if d.Unreadable != "" || len(d.Jobs) == 0 {
		return false
	}
	return !slices.ContainsFunc(d.Jobs, func(j digest.Job) bool {
		if j.Kind != digest.KindFail {
			return true
		}
		if len(j.Tests) > 0 && len(j.Files) > 0 {
			return slices.ContainsFunc(j.Files, func(f string) bool { return !inPaths(f, paths) })
		}
		return !ownFindings(j.Findings, paths)
	})
}

// ownFindings reports whether findings is not empty and every finding names a file inside paths.
func ownFindings(findings, paths []string) bool {
	return len(findings) > 0 && !slices.ContainsFunc(findings, func(f string) bool {
		file, _, _ := strings.Cut(f, ":")
		return !inPaths(file, paths)
	})
}

// inPaths reports whether file, or a trailing part of it after a "/", matches a pattern of paths; a log names a
// file absolute, by module path or by repo path.
func inPaths(file string, paths []string) bool {
	if len(paths) == 0 {
		return true
	}
	for rest, ok := file, true; ok; _, rest, ok = strings.Cut(rest, "/") {
		if slices.ContainsFunc(paths, func(p string) bool { return scope.Match(p, rest) }) {
			return true
		}
	}
	return false
}

// diagnosisFailed reports whether run is a task's diagnosis run whose first gate verdict or nudge-no-push is on the
// last head of the run before it and which stated no blocker.
func (s *Scheduler) diagnosisFailed(ctx context.Context, run model.Run) (bool, error) {
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read run %s: %w", run.ID, err)
	}
	if res := cur.Result; res != nil && res.Kind == model.ResultBlocked {
		return false, nil
	}
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	prev := RunID(run.TaskID, run.Number-1)
	diag := slices.ContainsFunc(evs, func(ev model.Event) bool {
		return ev.Type == model.EventWorkerNudged && ev.Detail == DiagnosisDetail && ev.RunID == prev
	})
	before := ""
	for _, ev := range evs {
		if diag && ev.RunID == run.ID && ev.Type == model.EventWorkerNudged && ev.Detail == string(prompt.NudgeNoPush) {
			return ev.Attrs[model.AttrHead] == before, nil
		}
		if !diag || ev.Type != model.EventGateVerdict {
			continue
		}
		v, err := model.GateVerdictOf(ev)
		switch {
		case err != nil || v.Head == "":
		case ev.RunID == prev:
			before = v.Head
		case ev.RunID == run.ID:
			return v.Head == before, nil
		}
	}
	return false, nil
}

// reportedPROf is the task's PR, else the PR run reported, else 0.
func reportedPROf(task model.Task, run model.Run) int {
	if res := run.Result; task.PR == 0 && res != nil && res.Kind == model.ResultDonePR {
		return res.PR
	}
	return task.PR
}

// resumedOwnFailure reports whether the latest owner wait in evs was a repeated red whose recommended answer was
// resume (SCENARIOS GH-53).
func resumedOwnFailure(evs []model.Event) bool {
	for _, ev := range slices.Backward(evs) {
		if ev.Type == model.EventTaskState && ev.To == model.TaskNeedsOwner {
			return ev.Attrs[model.AttrResume] == model.AttrTrue
		}
	}
	return false
}
