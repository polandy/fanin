package api

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// WhyCode names what holds a task, for fanin why (SCENARIOS BR-12).
type WhyCode string

// The reason codes, in the order WhyOf tries them.
const (
	WhyTerminal      WhyCode = "terminal"
	WhyOwnerQuestion WhyCode = "owner_question"
	WhyOwnerAction   WhyCode = "owner_action"
	WhyHold          WhyCode = "hold"
	WhyProjectPaused WhyCode = "project_paused"
	WhyAfterTasks    WhyCode = "after_tasks"
	WhyPRLimit       WhyCode = "pr_limit"
	WhyNoSlot        WhyCode = "no_slot"
	WhyWorkerRunning WhyCode = "worker_running"
	WhyLease         WhyCode = "lease"
	WhyGate          WhyCode = "gate"
	WhyTimer         WhyCode = "timer"
	WhyReady         WhyCode = "ready"
	// WhyUndriven is a task the reconciliation pass flagged as undriven (SCENARIOS WD-30).
	WhyUndriven WhyCode = "undriven"
	// WhyNoDriver means no reason was found; that is a bug (SCENARIOS BR-13).
	WhyNoDriver WhyCode = "no_driver"
)

// AllWhyCodes lists every WhyCode in precedence order.
var AllWhyCodes = []WhyCode{WhyTerminal, WhyOwnerQuestion, WhyOwnerAction, WhyHold, WhyProjectPaused, WhyAfterTasks,
	WhyPRLimit, WhyNoSlot, WhyUndriven, WhyWorkerRunning, WhyLease, WhyGate, WhyTimer, WhyReady, WhyNoDriver}

// waitWhy is the reason code each wait kind of a queued task shows as.
var waitWhy = map[model.WaitKind]WhyCode{
	model.WaitActivePR:      WhyPRLimit,
	model.WaitParkedCeiling: WhyPRLimit,
	model.WaitProjectPaused: WhyProjectPaused,
	model.WaitHold:          WhyHold,
	model.WaitSlotsBusy:     WhyNoSlot,
	model.WaitPredecessor:   WhyAfterTasks,
	model.WaitOwnerQuestion: WhyOwnerQuestion,
	model.WaitFixLane:       WhyNoSlot,
	model.WaitDuplicate:     WhyAfterTasks,
	model.WaitModelQuota:    WhyTimer,
	model.WaitHost:          WhyTimer,
	model.WaitHostFull:      WhyTimer,
}

// shortHead is how many characters of a head commit a reason shows.
const shortHead = 7

// LeaseInFlight is a lease in flight for the task.
type LeaseInFlight struct {
	Kind    model.LeaseKind
	Subject string
	TakenAt time.Time
}

// ArmedTimer is an armed timer of the task.
type ArmedTimer struct {
	ID        string
	Kind      string
	DueAt     time.Time
	CreatedAt time.Time
	// Failure is the error of the timer's failed handler while it is tried again; empty for none (SCENARIOS WD-41).
	Failure string
}

// WhyInput is what WhyOf reads about one task.
type WhyInput struct {
	Task model.Task
	// Question is the task's oldest open owner question; nil for none.
	Question *model.OwnerQuestion
	// Holds are the project's active holds, oldest first.
	Holds []model.Hold
	// Paused is true while the project is paused, since PausedSince.
	Paused      bool
	PausedSince time.Time
	// model.Waiting is model.WaitingOf for a queued task; nil when nothing holds it there.
	Waiting *model.Waiting
	// AfterOpen are the task's after-tasks that are not done, resolved through superseded_by.
	AfterOpen []model.TaskID
	Runs      []model.Run
	Leases    []LeaseInFlight
	// Verdict is the task's newest gate verdict; nil for none.
	Verdict *model.GateVerdict
	// GateHead is the head the gate runs on when it started after Verdict on another head; empty otherwise.
	GateHead string
	// Timers are the task's armed timers, by due time.
	Timers []ArmedTimer
	// Undriven is the task's open undriven episode; nil for none.
	Undriven *UndrivenFlag
	// Draining is set while fanind drains, DeployDraining while a deploy drain holds worker starts back.
	Draining, DeployDraining bool
	// StartsWith is the planned milestone whose start queues the backlog task; empty for none.
	StartsWith model.MilestoneID
	// Verifying is set while fanind runs a verify of the newest run.
	Verifying bool
	// SlotWait is set while a red PR's fix round waits for a slot, which SlotHolders occupy.
	SlotWait    bool
	SlotHolders []model.TaskID
	// Pullable is set for a backlog task the project's backlog pull may queue for a free slot (SCENARIOS CH-123).
	Pullable bool
	// Pulled is set for a task whose newest task_state event is the backlog pull's.
	Pulled bool
}

// UndrivenFlag is an open undriven episode: since when, and the repair it names.
type UndrivenFlag struct {
	Since  time.Time
	Repair model.UndrivenRepair
}

// Why is the one reason that holds a task.
type Why struct {
	Code     WhyCode
	Sentence string
	Since    time.Time
}

// Sentence parts of the backlog pull (SCENARIOS CH-123).
const (
	whyPullable = " or fanin pulls it for a free slot once it could start and no milestone is open (backlog_pull: fixes)"
	whyPulled   = " fanin pulled it from the backlog: a slot was free."
)

// WhyOf names the first reason in AllWhyCodes order that holds in.Task (SCENARIOS BR-12); a queued task the backlog
// pull queued says so after its reason (SCENARIOS CH-123).
func WhyOf(in WhyInput) Why {
	w := whyOf(in)
	if in.Pulled && in.Task.State == model.TaskQueued {
		w.Sentence += whyPulled
	}
	return w
}

// whyOf is WhyOf without the note of the backlog pull.
func whyOf(in WhyInput) Why {
	t := in.Task
	if t.State.Terminal() {
		return newWhy(WhyTerminal, t.UpdatedAt, "task %s is %s, a terminal state: nothing moves it any more", t.ID, t.State)
	}
	if q := in.Question; q != nil {
		return newWhy(WhyOwnerQuestion, q.AskedAt, "task %s waits for the owner's answer to question %s", t.ID, q.ID)
	}
	if w, ok := ownerAction(t, in.StartsWith, in.Pullable); ok {
		return w
	}
	if h, ok := holdOf(t, in.Runs, in.Holds); ok {
		w := newWhy(WhyHold, h.CreatedAt, "task %s is held by the %s hold %s of project %s", t.ID, h.Kind, h.ID, t.Project)
		if h.Reason != "" {
			w.Sentence = strings.TrimSuffix(w.Sentence, ".") + ": " + sentenceBody(h.Reason) + "."
		}
		return w
	}
	if t.State == model.TaskQueued && in.Paused {
		return newWhy(WhyProjectPaused, in.PausedSince, "project %s is paused, so task %s does not start", t.Project, t.ID)
	}
	if w, ok := waitingWhy(in); ok {
		return w
	}
	if w, ok := fanindWhy(in); ok {
		return w
	}
	if u := in.Undriven; u != nil {
		return newWhy(WhyUndriven, u.Since, "task %s is %s with no driver on two reconcile passes; the owner confirms the repair: %s",
			t.ID, t.State, repairLine(string(t.ID), u.Repair))
	}
	return driverWhy(in)
}

// fanindWhy is the wait fanind itself causes: a fix round without a slot, its verify or its drain.
func fanindWhy(in WhyInput) (Why, bool) {
	t := in.Task
	var run model.Run
	if len(in.Runs) > 0 {
		run = in.Runs[len(in.Runs)-1]
	}
	reported := t.State == model.TaskRunning && run.State == model.RunReported
	switch {
	case reported && in.Verifying:
		return newWhy(WhyLease, t.UpdatedAt, "task %s waits for the verify of its reported run %s, which fanind still runs",
			t.ID, run.ID), true
	case reported && in.Draining:
		return newWhy(WhyHold, t.UpdatedAt, "task %s waits for the deploy: fanind drains and reads the gate of run %s after it",
			t.ID, run.ID), true
	case t.State == model.TaskQueued && (in.Draining || in.DeployDraining):
		return newWhy(WhyHold, t.UpdatedAt, "task %s waits for the deploy: fanind drains and starts no worker", t.ID), true
	case t.State == model.TaskGating && in.Draining && in.Verdict != nil && in.Verdict.State == model.VerdictRed:
		return newWhy(WhyHold, in.Verdict.At, "task %s waits for the deploy: fanind drains and starts its fix round after it",
			t.ID), true
	case t.State == model.TaskGating && in.SlotWait:
		holders := make([]string, len(in.SlotHolders))
		for i, id := range in.SlotHolders {
			holders[i] = string(id)
		}
		held := "no running task"
		if len(holders) > 0 {
			held = strings.Join(holders, ", ")
		}
		return newWhy(WhyNoSlot, t.UpdatedAt, "task %s waits for a free slot for its fix round, the slots are held by %s",
			t.ID, held), true
	}
	return Why{}, false
}

// driverWhy names what drives a task no owner, hold, pause or wait stops.
func driverWhy(in WhyInput) Why {
	t := in.Task
	if i := slices.IndexFunc(in.Runs, func(r model.Run) bool {
		return r.State == model.RunStarting || r.State == model.RunWorking || r.State == model.RunStalled
	}); i >= 0 {
		r := in.Runs[i]
		if v := in.Verdict; t.State == model.TaskRunning && v != nil && v.BaseConflict {
			return newWhy(WhyWorkerRunning, r.StartedAt, "run %s of task %s is %s, so its worker drives it: PR #%d conflicts "+
				"with its base at head %s", r.ID, t.ID, r.State, v.PR, shortSHA(v.Head))
		}
		return newWhy(WhyWorkerRunning, r.StartedAt, "run %s of task %s is %s, so its worker drives it", r.ID, t.ID, r.State)
	}
	if len(in.Leases) > 0 {
		l := in.Leases[0]
		on := ""
		if l.Subject != "" {
			on = " on " + l.Subject
		}
		return newWhy(WhyLease, l.TakenAt, "fanind runs %s%s for task %s since %s", l.Kind, on, t.ID,
			l.TakenAt.UTC().Format(time.RFC3339))
	}
	if t.State == model.TaskGating {
		return gateWhy(t, in.Verdict, in.GateHead)
	}
	if len(in.Timers) > 0 {
		tm := in.Timers[0]
		return newWhy(WhyTimer, tm.CreatedAt, "task %s waits for its %s timer, which fires at %s", t.ID, tm.Kind,
			tm.DueAt.UTC().Format(time.RFC3339))
	}
	if t.State == model.TaskQueued {
		return newWhy(WhyReady, t.UpdatedAt, "nothing holds task %s, so the next tick starts it", t.ID)
	}
	return newWhy(WhyNoDriver, t.UpdatedAt, "task %s is %s with no driver: nothing moves it, and that is a bug", t.ID,
		t.State)
}

// ownerAction is the reason of a task parked for the owner without an open question; startsWith is
// WhyInput.StartsWith, pullable WhyInput.Pullable.
func ownerAction(t model.Task, startsWith model.MilestoneID, pullable bool) (Why, bool) {
	var what string
	switch t.State {
	case model.TaskBacklog:
		what = "is in the backlog until the owner promotes it"
		if startsWith != "" {
			what += " or milestone " + string(startsWith) + " starts"
		}
		if pullable {
			what += whyPullable
		}
	case model.TaskPaused:
		what = "is paused until the owner resumes it"
	case model.TaskNeedsOwner:
		what = "needs the owner, with no open question"
	case model.TaskFailed:
		what = "failed and waits for the owner to resume or supersede it"
	default:
		return Why{}, false
	}
	return newWhy(WhyOwnerAction, t.UpdatedAt, "task %s %s", t.ID, what), true
}

// holdOf is the oldest hold that stops t, whose runs are runs: a ci or stop hold stops a fresh worker, a hold whose
// model.Hold.StopsMerge says so its merge.
func holdOf(t model.Task, runs []model.Run, holds []model.Hold) (model.Hold, bool) {
	o, _ := model.HeldPR(t, runs)
	for _, h := range holds {
		if h.Project != t.Project {
			continue
		}
		switch t.State {
		case model.TaskQueued:
			if h.Kind == model.HoldCI || h.Kind == model.HoldStop {
				return h, true
			}
		case model.TaskGating:
			if h.StopsMerge(t.ID, o.PR) {
				return h, true
			}
		}
	}
	return model.Hold{}, false
}

// waitingWhy turns the wait of a queued task into its reason.
func waitingWhy(in WhyInput) (Why, bool) {
	t, w := in.Task, in.Waiting
	if t.State != model.TaskQueued || w == nil {
		return Why{}, false
	}
	code, ok := waitWhy[w.Kind]
	if !ok {
		return Why{}, false
	}
	if w.Kind == model.WaitHost || w.Kind == model.WaitHostFull {
		// The text may hold two sentences.
		return newWhy(code, t.UpdatedAt, "task %s %s", t.ID, w.Text), true
	}
	body := sentenceBody(w.Text)
	if code == WhyAfterTasks && len(in.AfterOpen) > 0 {
		ids := make([]string, len(in.AfterOpen))
		for i, id := range in.AfterOpen {
			ids[i] = string(id)
		}
		return newWhy(code, t.UpdatedAt, "task %s waits for its after-tasks %s: %s", t.ID, strings.Join(ids, ", "), body),
			true
	}
	return newWhy(code, t.UpdatedAt, "task %s %s", t.ID, body), true
}

// gateWhy names the gate phase a gating task waits in.
func gateWhy(t model.Task, v *model.GateVerdict, gateHead string) Why {
	if v != nil && gateHead != "" {
		return newWhy(WhyGate, v.At, "task %s waits for the gate, which runs on the new head %s of PR #%d; the verdict of head %s is old",
			t.ID, shortSHA(gateHead), v.PR, shortSHA(v.Head))
	}
	if v == nil {
		return newWhy(WhyGate, t.UpdatedAt, "task %s is gating and waits for its first gate read", t.ID)
	}
	head := shortSHA(v.Head)
	var phase string
	switch {
	case v.BaseConflict:
		return newWhy(WhyGate, v.At, "PR #%d of task %s conflicts with its base at head %s, so its worker merges the base next",
			v.PR, t.ID, head)
	case v.State == model.VerdictPending:
		phase = "CI"
	case v.State == model.VerdictRed:
		phase = "a fix and a re-gate"
	case v.Ready:
		phase = "the owner's go"
	default:
		phase = "review and merge"
	}
	return newWhy(WhyGate, v.At, "task %s waits for %s on PR #%d at head %s", t.ID, phase, v.PR, head)
}

// sentenceBody makes text fit inside one sentence: no trailing period and no sentence break.
func sentenceBody(text string) string {
	return strings.ReplaceAll(strings.TrimRight(strings.TrimSpace(text), "."), ". ", "; ")
}

func newWhy(code WhyCode, since time.Time, format string, a ...any) Why {
	return Why{Code: code, Since: since, Sentence: fmt.Sprintf(format, a...) + "."}
}

// shortSHA cuts a head to the short form a sentence shows; an empty head reads "unknown".
func shortSHA(head string) string {
	if head == "" {
		return "unknown"
	}
	if len(head) > shortHead {
		return head[:shortHead]
	}
	return head
}

// nameFailures adds each failing timer of timers to sentence, which names what holds the task (SCENARIOS WD-41).
func nameFailures(sentence string, timers []ArmedTimer) string {
	for _, t := range timers {
		if t.Failure != "" {
			sentence = fmt.Sprintf("%s; its %s, tried again at %s.", strings.TrimSuffix(sentence, "."),
				sentenceBody(t.Failure), t.DueAt.UTC().Format(time.RFC3339))
		}
	}
	return sentence
}
