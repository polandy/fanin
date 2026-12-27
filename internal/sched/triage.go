package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/triage"
)

// Triager runs one triage run; *triage.Triager is the real one (SCENARIOS TR-1).
type Triager interface {
	Triage(ctx context.Context, req triage.Request) (triage.Result, error)
}

// The words and limits of the failure triage (SCENARIOS TR-1 to TR-6).
const (
	// TriageLead leads the status line that names a triage class; the class and the diagnosis follow.
	TriageLead = "triage "
	// TriageEvidence and TriageRecommended lead the evidence and the advice of a triage owner question.
	TriageEvidence    = "; evidence: "
	TriageRecommended = "; recommended: "
	// TriageNote is the open item a capability triage adds to the run's handover; the diagnosis follows.
	TriageNote = "Triage (capability): %s"
	// LogsUnreadable leads the diagnosis of a red whose CI log could not be read; the reason follows (SCENARIOS TR-9).
	LogsUnreadable = "logs unreadable: "
	// OwnTestFailure leads the diagnosis of a red caused by a test inside the task's own paths; the failing step and
	// its first error follow (SCENARIOS TR-8).
	OwnTestFailure = "the task's own test fails: "
	// TriageUsageWhat labels the triage run's token usage.
	TriageUsageWhat = "triage"
	// TriageLostDetail is the diagnosis of a triage whose lease an earlier fanind left.
	TriageLostDetail = "the triage of an earlier fanind did not return"
	// TriageFlakyFixDetail ends the diagnosis of a flaky triage with the fix task it queued.
	TriageFlakyFixDetail = "%s; fix task %s queued for %s; the red stands on head %s until a new head"
	// FlakyFixText is the text of a flaky triage's fix task: the title, then the evidence.
	FlakyFixText = "%s\n\nTask %s (run %s, PR #%d) went red on head %s: %s. Red reads of that head: %d. " +
		"The triage found it flaky: %s. The red stands; fanind never reruns it to green. Find the root cause and fix " +
		"it. " + prompt.TimingRule + " "
	// triageThenResume ends the advice of a brief or environment question.
	triageThenResume = ", then resume"
)

// triageFix is the owner's fix a brief or environment triage recommends before the resume.
var triageFix = map[triage.Class]string{
	triage.ClassBrief:       "correct or sharpen the task text",
	triage.ClassEnvironment: "fix the tooling, secret, host or forge the evidence names",
}

// triageRed starts one triage of run before a CI or verify red ends in a failure handover, and waits for it; a
// triaged run goes on with today's path. handled says redPR must not go on; note is the flaky triage of res.Head
// that the fix nudge names (SCENARIOS TR-1, TR-3).
func (s *Scheduler) triageRed(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
	why string) (handled bool, note string, err error) {
	if s.d.Triage == nil || (res.Cause != gate.CauseCI && res.Cause != gate.CauseVerify) {
		return false, "", nil
	}
	if s.inFlight(run.TaskID, model.LeaseTriage) {
		return true, "", nil
	}
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return false, "", fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	if last, ok := lastTriage(evs, run.ID); ok {
		if model.TriageClass(last.Attrs[model.AttrTriageClass]) == triage.ClassFlaky &&
			last.Attrs[model.AttrHead] == res.Head {
			note = "; " + TriageLead + string(triage.ClassFlaky) + ": " + last.Detail
		}
		return false, note, nil
	}
	if !triageDue(p, run, evs, res) {
		return false, "", nil
	}
	held, err := s.hasLease(ctx, run.TaskID, model.LeaseTriage)
	if err != nil || held {
		if err == nil {
			err = s.recordTriage(ctx, p, run, triage.ClassFailed, res.Head, TriageLostDetail)
		}
		return false, "", err
	}
	return true, "", s.startTriage(ctx, p, run, pr, res, why)
}

// triageDue reports whether red res would end run in a failure handover: the diagnosis run's fix rounds are used,
// the next fix round spends the budget, or the red cause repeats (AW-39, GH-33).
func triageDue(p config.Project, run model.Run, evs []model.Event, res gate.Result) bool {
	if run.Budget.FixRounds >= DiagnosisAfterFixRounds || run.Budget.FixRounds+1 > p.Budgets.FixRoundsPerRun {
		return true
	}
	key := redCause(res)
	return res.Cause == gate.CauseCI && key != "" && sameAsLastRed(evs, key, res.Head)
}

// triagedRed is evs without the red verdict run got on head before its triage of that head: the breaker that runs
// after the triage compares the red with the one before it, as it would have without the triage (GH-33, TR-4).
func triagedRed(evs []model.Event, run model.RunID, head string) []model.Event {
	last, ok := lastTriage(evs, run)
	if !ok || last.Attrs[model.AttrHead] != head {
		return evs
	}
	return slices.DeleteFunc(slices.Clone(evs), func(ev model.Event) bool {
		if ev.Type != model.EventGateVerdict || ev.RunID != run {
			return false
		}
		v, err := model.GateVerdictOf(ev)
		return err == nil && v.State == model.VerdictRed && v.Head == head
	})
}

// lastTriage is the latest triaged event of run id among evs.
func lastTriage(evs []model.Event, id model.RunID) (model.Event, bool) {
	for _, ev := range slices.Backward(evs) {
		if ev.Type == model.EventTriaged && ev.RunID == id {
			return ev, true
		}
	}
	return model.Event{}, false
}

// startTriage runs the triage of run off the loop under a lease; nothing is rerun (SCENARIOS TR-3).
func (s *Scheduler) startTriage(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
	why string) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if res.Cause == gate.CauseCI && s.d.FailLog != nil {
		d := s.ciDigest(ctx, p, run, pr)
		switch {
		case d.Unreadable != "":
			return s.triaged(ctx, p, run, pr, res, triage.Result{}, fmt.Errorf("%s%s", LogsUnreadable, d.Unreadable), flakyMain{})
		case ownCodeFailure(d, task.AllowedPaths):
			return s.triaged(ctx, p, run, pr, res, triage.Result{Class: triage.ClassCapability,
				Diagnosis: OwnTestFailure + redStep(d)}, nil, flakyMain{})
		}
	}
	decided, err := s.d.Store.TaskDecisions(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the decisions of task %s: %w", run.TaskID, err)
	}
	full, err := s.kindFull(ctx, s.d.Config.Picker.Kind, "")
	if err != nil {
		return err
	}
	if full.Kind != "" {
		return s.triaged(ctx, p, run, pr, res, triage.Result{}, fmt.Errorf("%w: %s", ErrEndpointFull, full.Text), flakyMain{})
	}
	req := triage.Request{Project: p.Name, Dir: p.Path, Model: p.Roles.Picker.Model, Task: task.Prompt, Red: why,
		Evidence: res.RedKey, Decisions: decisionLines(decided)}
	l, actx, err := s.takeLease(ctx, p, run.TaskID, model.LeaseTriage, string(run.ID), func(ctx context.Context) error {
		return s.triaged(ctx, p, run, pr, res, triage.Result{}, ErrLeaseExpired, flakyMain{})
	})
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(actx, log, func(ctx context.Context) {
		tr, terr := s.d.Triage.Triage(ctx, req)
		var fm flakyMain
		if terr == nil && tr.Class == triage.ClassFlaky {
			fm = s.readFlakyMain(ctx, p, run, pr, res)
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || !s.endLease(ctx, l) {
				return
			}
			if err := s.triaged(ctx, p, run, pr, res, tr, terr, fm); err != nil {
				s.failWith(ctx, log, fmt.Errorf("sched: apply the triage of %s: %w", run.ID, err))
			}
		})
	})
	return nil
}

// triaged applies a finished triage of run: brief and environment ask the owner, flaky queues a fix task, then flaky,
// capability and a failed triage take today's path (SCENARIOS TR-2 to TR-5).
func (s *Scheduler) triaged(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
	tr triage.Result, terr error, fm flakyMain) error {
	if err := s.recordUsage(ctx, p, run.TaskID, model.PhaseFix, TriageUsageWhat,
		cmp.Or(p.Roles.Picker.Model, s.d.Config.Picker.Model), tr.Usage); err != nil {
		return err
	}
	cur, ok, err := s.liveRun(ctx, run.TaskID, run.ID)
	if err != nil {
		return err
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if !ok || cur.State != model.RunReported || task.State != model.TaskGating {
		s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: triage returned after the run moved on",
			"run_state", cur.State, "task_state", task.State)
		return nil
	}
	if again, err := s.overtaken(ctx, p, cur, pr, res); again || err != nil {
		return err
	}
	class, diag := triageClass(tr, terr)
	switch class {
	case triage.ClassBrief, triage.ClassEnvironment:
		detail := TriageLead + string(class) + ": " + diag + TriageEvidence + cmp.Or(res.RedKey, res.String()) +
			TriageRecommended + triageFix[class] + triageThenResume
		return s.askOwnerAttrs(ctx, p, cur, model.StopOther, model.Attrs{model.AttrResume: model.AttrTrue},
			func(ctx context.Context, tx *store.Tx) (string, error) {
				_, err := tx.AppendEvent(ctx, triageEvent(p, cur, class, res.Head, diag))
				return BlockedDetail + cur.Worker.Agent + ": " + detail, err
			})
	case triage.ClassFlaky:
		if err := s.flakyFix(ctx, p, cur, pr, res, diag, fm); err != nil {
			return err
		}
		return s.redPR(ctx, p, cur, pr, res)
	}
	if err := s.recordTriage(ctx, p, cur, class, res.Head, diag); err != nil {
		return err
	}
	return s.redPR(ctx, p, cur, pr, res)
}

// triageClass is the class and diagnosis a triage gave: a failed run or an unknown class is failed.
func triageClass(tr triage.Result, terr error) (triage.Class, string) {
	switch {
	case terr != nil:
		return triage.ClassFailed, terr.Error()
	case !slices.Contains(triage.Classes, tr.Class):
		return triage.ClassFailed, fmt.Sprintf("%v: class %q: %s", triage.ErrBadTriage, tr.Class, tr.Diagnosis)
	}
	return tr.Class, tr.Diagnosis
}

// flakyFix records the flaky triage of run on res.Head and queues the fix lane task of its suspect test with the
// evidence, or names the open one; the red stands and nothing is rerun (SCENARIOS TR-3).
func (s *Scheduler) flakyFix(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
	diag string, fm flakyMain) error {
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	var d digest.Digest
	if res.Cause == gate.CauseCI && s.d.FailLog != nil {
		d = s.ciDigest(ctx, p, run, pr)
	}
	key := flakyKey(d, res)
	if fm.Read && fm.Key == key {
		if fm.Main.Passed {
			return s.recordTriage(ctx, p, run, triage.ClassFlaky, res.Head,
				diag+"; "+fmt.Sprintf(MainGreenDetail, key, fm.Main.Head))
		}
		diag += "; " + fmt.Sprintf(MainRedDetail, key, fm.Main.Head)
	}
	red := cmp.Or(res.RedKey, res.String())
	text := fmt.Sprintf(FlakyFixText, SuspectFixTitle+key, run.TaskID, run.ID, pr, res.Head, red,
		redReads(evs, res.Head)+1, diag)
	if len(d.Jobs) > 0 {
		text += "\n\nCI log digest:\n" + d.Render(digest.MaxBytes)
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		fix, err := queueFlakyFix(ctx, tx, p, run, key, text)
		if err != nil {
			return err
		}
		if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: p.Name, Test: key, TaskID: run.TaskID,
			RunID: run.ID, FixTask: fix}); err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, triageEvent(p, run, triage.ClassFlaky, res.Head,
			fmt.Sprintf(TriageFlakyFixDetail, diag, fix, key, res.Head)))
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: queue the fix of the flaky red of %s: %w", run.TaskID, err)
	}
	return nil
}

// flakyMain is the result on main of a flaky red's suspect test, read off the loop; Read is false when the red names
// no test or the result is unreadable, so the fix task queues as before.
type flakyMain struct {
	Read bool
	Key  string
	Main MainTest
}

// readFlakyMain reads the suspect test of a flaky CI red on main through the check the suspect-test path shares.
func (s *Scheduler) readFlakyMain(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) flakyMain {
	if res.Cause != gate.CauseCI || s.d.FailLog == nil {
		return flakyMain{}
	}
	d := s.readCIDigest(ctx, p, run, pr)
	if len(d.Tests()) == 0 {
		return flakyMain{}
	}
	key := flakyKey(d, res)
	main, ok := s.mainResults(ctx, p, run, d.Tests())[key]
	return flakyMain{Read: ok, Key: key, Main: main}
}

// flakyKey is the suspect a flaky red names: the digest's first failing test, else the failed checks, else the
// verify status.
func flakyKey(d digest.Digest, res gate.Result) string {
	if tests := d.Tests(); len(tests) > 0 {
		return model.SuspectKey(tests[0])
	}
	if len(res.Failed) > 0 {
		return strings.Join(res.Failed, ", ")
	}
	return gate.VerifyContext
}

// queueFlakyFix returns the open task that names key or the lane task that fixes it, else creates the fix lane task
// with text (SCENARIOS TR-3, CH-39).
func queueFlakyFix(ctx context.Context, tx *store.Tx, p config.Project, run model.Run, key,
	text string) (model.TaskID, error) {
	if open, err := openNamingTask(ctx, tx, p.Name, run.TaskID, key); err != nil || open != "" {
		return open, err
	}
	cause := model.CauseOfText("", key).WithTests(key)
	if m, dup, err := tx.LaneMatch(ctx, p.Name, "", cause); err != nil || dup {
		return m.Task, err
	}
	id, err := tx.NextTaskID(ctx, p.Name)
	if err != nil {
		return "", err
	}
	if err := tx.CreateTask(ctx, model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: SuspectFixTitle + key,
		Prompt: text, Priority: model.PriorityHigh, FixLane: true, OwnerTask: true,
		FoundBy: model.FoundByGateOther}); err != nil {
		return "", err
	}
	return id, tx.SetFixCause(ctx, id, cause)
}

// recordTriage appends the triaged event of run.
func (s *Scheduler) recordTriage(ctx context.Context, p config.Project, run model.Run, class triage.Class, head,
	diag string) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, triageEvent(p, run, class, head, diag))
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the triage of %s: %w", run.ID, err)
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: "+TriageLead+string(class), "diagnosis", diag)
	return nil
}

// triageEvent is the triaged event of run with class, the red head and the diagnosis.
func triageEvent(p config.Project, run model.Run, class triage.Class, head, diag string) model.Event {
	attrs := model.Attrs{model.AttrTriageClass: string(class)}
	if head != "" {
		attrs[model.AttrHead] = head
	}
	return model.Event{Type: model.EventTriaged, Project: p.Name, TaskID: run.TaskID, RunID: run.ID,
		Detail: model.CapField(diag), Attrs: attrs}
}

// capabilityTriage is the diagnosis of run's latest triage when its class is capability.
func (s *Scheduler) capabilityTriage(ctx context.Context, run model.Run) (string, bool, error) {
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return "", false, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	last, ok := lastTriage(evs, run.ID)
	if !ok || model.TriageClass(last.Attrs[model.AttrTriageClass]) != triage.ClassCapability {
		return "", false, nil
	}
	return last.Detail, true, nil
}

// decisionLines renders each decision as "question: chosen option (why)" for the triage request.
func decisionLines(ds []model.Decision) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		line := d.Question
		if d.Chosen >= 0 && d.Chosen < len(d.Options) {
			line += ": " + d.Options[d.Chosen].Label
		}
		out = append(out, line+" ("+d.Why+")")
	}
	return out
}
