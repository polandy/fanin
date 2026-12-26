package model

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"time"
)

// openQuestion is a question_asked event that no answer has closed yet.
type openQuestion struct {
	at    time.Time
	class QuestionClass
	id    string
}

// Derive computes the facts of one task and of each of its runs from in. Events without attrs are read through
// the legacy parser and mark the task's facts legacy.
func Derive(in Input) (TaskFacts, []RunFacts) {
	f := TaskFacts{TaskID: in.Task, Nudges: map[string]int{}, Version: FactsVersion, DiffLines: DiffLinesUnknown}
	var (
		state     TaskState
		stateAt   time.Time
		mergedAt  time.Time
		open      []openQuestion
		hasResult bool
		legacyRev []ReviewVerdict
		tl        = newTimeline(in.FixLane)
		owner     touches
	)
	for _, ev := range in.Events {
		if f.Project == "" {
			f.Project = ev.Project
		}
		owner.note(&f, ev)
		switch ev.Type {
		case EventTaskCreated:
			if f.CreatedAt.IsZero() {
				f.CreatedAt = ev.At
			}
			tl.created(ev.At)
		case EventRunStarted:
			f.Runs++
			if f.FirstStartedAt.IsZero() {
				f.FirstStartedAt = ev.At
			}
			tl.runStarted(ev)
		case EventRunState:
			tl.runMoved(&f, ev)
		case EventSlotWaitStarted:
			tl.slotWait(&f, ev.At)
		case EventQueueWaiting:
			tl.queueWaiting(&f, ev)
		case EventResultReported:
			if ev.Detail == string(ResultDonePR) && f.PROpenedAt.IsZero() {
				f.PROpenedAt = ev.At
			}
		case EventTaskState:
			tl.taskState(&f, ev)
			state, stateAt = ev.To, ev.At
			if ev.To == TaskGating && f.FirstGatingAt.IsZero() {
				f.FirstGatingAt = ev.At
			}
		case EventMerged:
			mergedAt = ev.At
			if n, err := strconv.ParseInt(ev.Attrs[AttrDiffLines], 10, 64); err == nil && n >= 0 {
				f.DiffLines = n
			}
		case EventWorkerNudged:
			kind := ev.Attrs[AttrKind]
			if kind == "" {
				kind, f.Legacy = legacyNudgeKind(ev), true
			}
			f.Nudges[kind]++
		case EventGateVerdict:
			if ev.Attrs[AttrVerdict] == string(VerdictRed) {
				f.RedGates++
			}
		case EventReviewResult:
			hasResult = true
			f.addReview(ReviewVerdict(ev.Attrs[AttrVerdict]))
		case EventReviewPosted, EventReviewFailed, EventReviewTimedOut:
			if v, ok := legacyReview(ev); ok {
				legacyRev = append(legacyRev, v)
			}
		case EventQuestionAsked:
			class := QuestionClass(ev.Attrs[AttrKind])
			if class == "" {
				class, f.Legacy = legacyQuestionClass(ev), true
			}
			f.countQuestion(class)
			open = append(open, openQuestion{at: ev.At, class: class})
		case EventQuestionAnswered:
			open = f.answer(ev, open)
		}
	}
	if !hasResult && len(legacyRev) > 0 {
		f.Legacy = true
		for _, v := range legacyRev {
			f.addReview(v)
		}
	}
	f.setOutcome(state, stateAt, mergedAt)
	f.QueuedSeconds = seconds(f.CreatedAt, f.FirstStartedAt)
	if !mergedAt.IsZero() {
		f.PROpenSeconds = seconds(f.PROpenedAt, mergedAt)
	}
	tl.finish(in.Runs)
	f.ZeroTouch = f.Outcome == OutcomeMerged && len(f.Nudges) == 0 && f.RealQuestions == 0 && f.Runs == 1
	for _, k := range FixRoundKinds {
		f.FixRounds += f.Nudges[string(k)]
	}
	if len(f.Nudges) == 0 {
		f.Nudges = nil
	}
	runs := f.tokens(in)
	for i := range runs {
		runs[i].Spans = tl.spans[runs[i].RunID]
	}
	return f, runs
}

func (f *TaskFacts) addReview(v ReviewVerdict) {
	if v != ReviewReady && v != ReviewNotReady {
		return
	}
	if f.Reviews == 0 {
		f.FirstReview = v
	}
	f.Reviews++
}

func (f *TaskFacts) countQuestion(c QuestionClass) {
	if c == QuestionArtefact {
		f.ArtefactQuestions++
	} else {
		f.RealQuestions++
	}
}

// answer closes the open question the answer belongs to: the oldest of its class, or the oldest when the answer
// names none, and books the wait of a real one.
func (f *TaskFacts) answer(ev Event, open []openQuestion) []openQuestion {
	if QuestionClass(ev.Attrs[AttrKind]) == "" {
		f.Legacy = true
	}
	rest, wait, _ := closeQuestion(ev, open)
	f.OwnerWaitSeconds += int64(wait / time.Second)
	return rest
}

// closeQuestion removes the open question ev answers and returns the rest; wait is the time a real one waited.
// An ID on both sides picks the question, else the oldest of the class.
func closeQuestion(ev Event, open []openQuestion) (rest []openQuestion, wait time.Duration, real bool) {
	class := QuestionClass(ev.Attrs[AttrKind])
	id := ev.Attrs[AttrQuestion]
	i := slices.IndexFunc(open, func(q openQuestion) bool { return id != "" && q.id == id })
	if i < 0 {
		i = slices.IndexFunc(open, func(q openQuestion) bool { return class == "" || q.class == class })
	}
	if i < 0 {
		return open, 0, false
	}
	if open[i].class == QuestionReal {
		wait, real = ev.At.Sub(open[i].at), true
	}
	return slices.Delete(open, i, i+1), wait, real
}

// QuestionWaits returns the wait of each answered real question among the question events of one task, in
// sequence order.
func QuestionWaits(events []Event) []time.Duration {
	var open []openQuestion
	var waits []time.Duration
	for _, ev := range events {
		switch ev.Type {
		case EventQuestionAsked:
			class := QuestionClass(ev.Attrs[AttrKind])
			if class == "" {
				class = legacyQuestionClass(ev)
			}
			open = append(open, openQuestion{at: ev.At, class: class})
		case EventQuestionAnswered:
			var wait time.Duration
			var real bool
			if open, wait, real = closeQuestion(ev, open); real {
				waits = append(waits, wait)
			}
		}
	}
	return waits
}

func (f *TaskFacts) setOutcome(state TaskState, stateAt, mergedAt time.Time) {
	switch {
	case !mergedAt.IsZero():
		f.Outcome, f.FinishedAt = OutcomeMerged, mergedAt
	case state == TaskDone:
		f.Outcome, f.FinishedAt = OutcomeDone, stateAt
	case state == TaskFailed:
		f.Outcome, f.FinishedAt = OutcomeFailed, stateAt
	case state == TaskCanceled:
		f.Outcome, f.FinishedAt = OutcomeCanceled, stateAt
	}
}

// tokens books the ledger onto the task and builds the run rows.
func (f *TaskFacts) tokens(in Input) []RunFacts {
	var total TokenCount
	var usd float64
	priced := true
	for _, r := range in.Ledger {
		total = total.Add(r.Count)
		if f.ModelTokens == nil {
			f.ModelTokens = map[string]int64{}
		}
		f.ModelTokens[cmp.Or(r.Model, TokenModelUnknown)] += r.Count.Billable()
		if r.Phase == PhaseNudge {
			f.NudgeTokens += r.Count.Billable()
		}
		if r.USD == nil {
			priced = false
		} else {
			usd += *r.USD
		}
	}
	f.BillableTokens = total.Billable()
	if priced {
		f.USDEq = &usd
	}
	runs := make([]RunFacts, 0, len(in.Runs))
	for _, ri := range in.Runs {
		runs = append(runs, runFacts(f.Project, in.Task, ri, in.Ledger))
	}
	return runs
}

func runFacts(project string, task TaskID, ri RunInfo, ledger []LedgerRow) RunFacts {
	r := RunFacts{RunID: ri.ID, TaskID: task, Project: project, Host: ri.Host, State: ri.State,
		StartedAt: ri.StartedAt, EndedAt: ri.EndedAt, Version: FactsVersion}
	var usd float64
	priced := true
	byModel := map[string]int64{}
	for _, row := range ledger {
		if row.RunID != ri.ID {
			continue
		}
		b := row.Count.Billable()
		r.BillableTokens += b
		// Review and arbiter rows share the worker's run id and never name its model (SF-62).
		if row.Phase.worker() {
			byModel[row.Model] += b
		}
		switch row.Phase {
		case PhaseImplementation:
			r.Implementation += b
		case PhaseFix:
			r.Fix += b
		case PhaseNudge:
			r.Nudge += b
		}
		if row.USD == nil {
			priced = false
		} else {
			usd += *row.USD
		}
	}
	if priced {
		r.USDEq = &usd
	}
	for _, m := range slices.Sorted(maps.Keys(byModel)) {
		if r.Model == "" || byModel[m] > byModel[r.Model] {
			r.Model = m
		}
	}
	return r
}
