package owner

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// classLimits is how often fanin answers one class of stop of a task; worker counts per cause.
var classLimits = map[model.StopClass]int{
	model.StopClassTransient: 2, model.StopClassBudget: 1, model.StopClassWorker: 1, model.StopClassUndecided: 1,
	model.StopClassEnv: 1, model.StopClassOwnRed: 1, model.StopClassGate: 2, model.StopClassFailed: 1,
	model.StopClassParked: 1,
}

// The sentences a question gains when a limit leaves it to the owner.
const (
	answersLimitText = "fanin answered this task %s; the next one is yours"
	resumesLimitText = "fanin resumed this task %s; the next one is yours"
	classLimitText   = "fanin answered this kind of stop %s; the next one is yours"
	sameCauseText    = "a resume led to the same stop; the next one is yours"
	// limitedQuestion joins the question's text and the sentence of its limit.
	limitedQuestion = "%s; %s"
)

// selfHelp is what fanin already did by itself on one task, against one stop.
type selfHelp struct {
	answers, resumes, class int
	// resumedFor is the cause of the newest self-help that started a run.
	resumedFor model.StopCause
}

// limitRefusal is the limit a stop hit and the sentence that says so; the zero value is none.
type limitRefusal struct {
	limit model.SelfHelpLimit
	text  string
}

// limitHit returns the first limit the pick option hits on a stop of class and cause.
func limitHit(l Limits, h selfHelp, class model.StopClass, cause model.StopCause, option string) limitRefusal {
	resume := option == StuckResume
	switch {
	case resume && h.resumedFor == cause:
		return limitRefusal{model.LimitSameCause, sameCauseText}
	case classLimits[class] > 0 && h.class >= classLimits[class]:
		return limitRefusal{model.LimitClass, fmt.Sprintf(classLimitText, times(h.class))}
	case resume && h.resumes >= l.ResumesPerTask:
		return limitRefusal{model.LimitResumesPerTask, fmt.Sprintf(resumesLimitText, times(h.resumes))}
	case h.answers >= l.AnswersPerTask:
		return limitRefusal{model.LimitAnswersPerTask, fmt.Sprintf(answersLimitText, times(h.answers))}
	}
	return limitRefusal{}
}

// times words n occurrences.
func times(n int) string {
	if n == 1 {
		return "1 time"
	}
	return fmt.Sprintf("%d times", n)
}

// eventReader reads a task's events: the store, or a transaction of it.
type eventReader interface {
	TaskEventsOfType(ctx context.Context, id model.TaskID, typ model.EventType) ([]model.Event, error)
}

// typedEvents reads the events of one type of task.
func typedEvents(ctx context.Context, st eventReader, task model.TaskID, typ model.EventType) ([]model.Event, error) {
	evs, err := st.TaskEventsOfType(ctx, task, typ)
	if err != nil {
		return nil, fmt.Errorf("owner: read the %s events of task %s: %w", typ, task, err)
	}
	return evs, nil
}

// countSelfHelp counts from the events of task what fanin did by itself, for a stop of class and cause.
func countSelfHelp(ctx context.Context, st eventReader, task model.TaskID, class model.StopClass,
	cause model.StopCause) (selfHelp, error) {
	var h selfHelp
	var newest int64
	for _, typ := range []model.EventType{model.EventAutoAnswered, model.EventAutoResumed} {
		evs, err := typedEvents(ctx, st, task, typ)
		if err != nil {
			return selfHelp{}, err
		}
		for _, ev := range evs {
			evClass, evCause := model.StopClass(ev.Attrs[model.AttrClass]), model.StopCause(ev.Attrs[model.AttrStopCause])
			resumed := ev.Attrs[model.AttrOption] == StuckResume
			if typ == model.EventAutoResumed {
				evClass, evCause, resumed = model.StopClassWorker, model.StopWorker, true
			}
			h.answers++
			if evClass == class && (class != model.StopClassWorker || evCause == cause) {
				h.class++
			}
			if !resumed {
				continue
			}
			h.resumes++
			if ev.Seq > newest {
				newest, h.resumedFor = ev.Seq, evCause
			}
		}
	}
	return h, nil
}

// Refused reports whether fanin already recorded that it left question of task to the owner.
func Refused(ctx context.Context, st *store.Store, task model.TaskID, question string) (bool, error) {
	evs, err := typedEvents(ctx, st, task, model.EventAutoRefused)
	if err != nil {
		return false, err
	}
	for _, ev := range evs {
		if ev.Attrs[model.AttrQuestion] == question {
			return true, nil
		}
	}
	return false, nil
}
