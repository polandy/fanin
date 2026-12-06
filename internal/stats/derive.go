package stats

import (
	"maps"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// openQuestion is a question_asked event that no answer has closed yet.
type openQuestion struct {
	at    time.Time
	class model.QuestionClass
}

// Derive computes the facts of one task and of each of its runs from in. Events without attrs are read through
// the legacy parser and mark the task's facts legacy.
func Derive(in Input) (TaskFacts, []RunFacts) {
	f := TaskFacts{TaskID: in.Task, Nudges: map[string]int{}, Version: FactsVersion}
	var (
		state     model.TaskState
		stateAt   time.Time
		mergedAt  time.Time
		open      []openQuestion
		hasResult bool
		legacyRev []model.ReviewVerdict
		tl        = newTimeline(in.FixLane)
	)
	for _, ev := range in.Events {
		if f.Project == "" {
			f.Project = ev.Project
		}
		switch ev.Type {
		case model.EventTaskCreated:
			if f.CreatedAt.IsZero() {
				f.CreatedAt = ev.At
			}
			tl.created(ev.At)
		case model.EventRunStarted:
			f.Runs++
			if f.FirstStartedAt.IsZero() {
				f.FirstStartedAt = ev.At
			}
			tl.runStarted(ev)
		case model.EventRunState:
			tl.runMoved(&f, ev)
		case model.EventSlotWaitStarted:
			tl.slotWait(&f, ev.At)
		case model.EventQueueWaiting:
			tl.queueWaiting(&f, ev)
		case model.EventResultReported:
			if ev.Detail == string(model.ResultDonePR) && f.PROpenedAt.IsZero() {
				f.PROpenedAt = ev.At
			}
		case model.EventTaskState:
			tl.taskState(&f, ev)
			state, stateAt = ev.To, ev.At
			if ev.To == model.TaskGating && f.FirstGatingAt.IsZero() {
				f.FirstGatingAt = ev.At
			}
		case model.EventMerged:
			mergedAt = ev.At
		case model.EventWorkerNudged:
			kind := ev.Attrs[model.AttrKind]
			if kind == "" {
				kind, f.Legacy = legacyNudgeKind(ev), true
			}
			f.Nudges[kind]++
		case model.EventGateVerdict:
			if ev.Attrs[model.AttrVerdict] == string(model.VerdictRed) {
				f.RedGates++
			}
		case model.EventReviewResult:
			hasResult = true
			f.addReview(model.ReviewVerdict(ev.Attrs[model.AttrVerdict]))
		case model.EventReviewPosted, model.EventReviewFailed, model.EventReviewTimedOut:
			if v, ok := legacyReview(ev); ok {
				legacyRev = append(legacyRev, v)
			}
		case model.EventQuestionAsked:
			class := model.QuestionClass(ev.Attrs[model.AttrKind])
			if class == "" {
				class, f.Legacy = legacyQuestionClass(ev), true
			}
			f.countQuestion(class)
			open = append(open, openQuestion{ev.At, class})
		case model.EventQuestionAnswered:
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
	if len(f.Nudges) == 0 {
		f.Nudges = nil
	}
	runs := f.tokens(in)
	for i := range runs {
		runs[i].Spans = tl.spans[runs[i].RunID]
	}
	return f, runs
}

func (f *TaskFacts) addReview(v model.ReviewVerdict) {
	if v != model.ReviewReady && v != model.ReviewNotReady {
		return
	}
	if f.Reviews == 0 {
		f.FirstReview = v
	}
	f.Reviews++
}

func (f *TaskFacts) countQuestion(c model.QuestionClass) {
	if c == model.QuestionArtefact {
		f.ArtefactQuestions++
	} else {
		f.RealQuestions++
	}
}

// answer closes the open question the answer belongs to: the oldest of its class, or the oldest when the answer
// names none, and books the wait of a real one.
func (f *TaskFacts) answer(ev model.Event, open []openQuestion) []openQuestion {
	class := model.QuestionClass(ev.Attrs[model.AttrKind])
	if class == "" {
		f.Legacy = true
	}
	i := slices.IndexFunc(open, func(q openQuestion) bool { return class == "" || q.class == class })
	if i < 0 {
		return open
	}
	if open[i].class == model.QuestionReal {
		f.OwnerWaitSeconds += int64(ev.At.Sub(open[i].at) / time.Second)
	}
	return slices.Delete(open, i, i+1)
}

func (f *TaskFacts) setOutcome(state model.TaskState, stateAt, mergedAt time.Time) {
	switch {
	case !mergedAt.IsZero():
		f.Outcome, f.FinishedAt = OutcomeMerged, mergedAt
	case state == model.TaskDone:
		f.Outcome, f.FinishedAt = OutcomeDone, stateAt
	case state == model.TaskFailed:
		f.Outcome, f.FinishedAt = OutcomeFailed, stateAt
	case state == model.TaskCanceled:
		f.Outcome, f.FinishedAt = OutcomeCanceled, stateAt
	}
}

// tokens books the ledger onto the task and builds the run rows.
func (f *TaskFacts) tokens(in Input) []RunFacts {
	var total model.TokenCount
	var usd float64
	priced := true
	for _, r := range in.Ledger {
		total = total.Add(r.Count)
		if r.Phase == model.PhaseNudge {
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

func runFacts(project string, task model.TaskID, ri RunInfo, ledger []LedgerRow) RunFacts {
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
		byModel[row.Model] += b
		switch row.Phase {
		case model.PhaseImplementation:
			r.Implementation += b
		case model.PhaseFix:
			r.Fix += b
		case model.PhaseNudge:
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
