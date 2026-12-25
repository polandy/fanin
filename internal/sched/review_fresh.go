package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// The details of a fresh review fanind asks for on an unchanged head (SCENARIOS OC-63 to OC-67).
const (
	// FreshNotReadyDetail follows the pause detail of a task whose fresh review of an unchanged head is still not
	// ready; the open blockers follow.
	FreshNotReadyDetail = "the fresh review of this unchanged head is still not ready"
	// FreshRestartDetail is the task detail of a paused task whose failed fact passes after a fanind start.
	FreshRestartDetail = "fanind start: a failed fact of the review passes now, the head is reviewed again"
	// freshRequestAnswer closes the stuck question of a paused task that a fanind start reviews again.
	freshRequestAnswer = "closed by fanind: the head is reviewed again"
)

// freshState is the loop's memory of the fresh reviews: read is the review_result seq whose failed facts each task
// rechecked in this process (OC-63), hold a queued task held from a worker while its fresh review runs (OC-64).
type freshState struct {
	read map[model.TaskID]int64
	hold map[model.TaskID]bool
	// until is when the forge hold that keeps a held task's review from starting lifts.
	until map[model.TaskID]time.Time
}

// FactChecker recomputes the facts a review states for the current head of PR pr (SCENARIOS OC-63); it returns that
// head. A PRReviewer that has none never rechecks a fact.
type FactChecker interface {
	Facts(ctx context.Context, p config.Project, pr int) (string, []model.Fact, error)
}

// headReviews is what the events of a task say about the reviews of one head.
type headReviews struct {
	// result is the newest review_result with a verdict on the head; ok is false for none.
	result model.Event
	ok     bool
	// requested is the newest review_requested on the head; asked is false for none.
	requested model.Event
	asked     bool
	// resumed is set when an owner resume follows result.
	resumed bool
}

// freshTypes are the event types the fresh review decisions read.
var freshTypes = []model.EventType{model.EventReviewResult, model.EventReviewRequested, model.EventTaskResumed,
	model.EventReviewFailed, model.EventReviewTimedOut}

// reviewEvents is the events of task id of the freshTypes, oldest first.
func (s *Scheduler) reviewEvents(ctx context.Context, id model.TaskID) ([]model.Event, error) {
	var evs []model.Event
	for _, typ := range freshTypes {
		got, err := s.d.Store.TaskEventsOfType(ctx, id, typ)
		if err != nil {
			return nil, fmt.Errorf("sched: read the %s events of %s: %w", typ, id, err)
		}
		evs = append(evs, got...)
	}
	slices.SortFunc(evs, func(a, b model.Event) int { return cmp.Compare(a.Seq, b.Seq) })
	return evs, nil
}

// reviewsOf reads the reviews of head from evs, oldest first.
func reviewsOf(evs []model.Event, head string) headReviews {
	var hr headReviews
	for _, ev := range evs {
		switch {
		case ev.Attrs[model.AttrHead] != head && ev.Type != model.EventTaskResumed:
		case ev.Type == model.EventReviewResult &&
			model.ReviewVerdict(ev.Attrs[model.AttrVerdict]) != model.ReviewFailed:
			hr.result, hr.ok, hr.resumed = ev, true, false
		case ev.Type == model.EventReviewRequested:
			hr.requested, hr.asked = ev, true
		case ev.Type == model.EventTaskResumed && hr.ok && strings.HasPrefix(ev.Detail, owner.ResumeDetail):
			hr.resumed = true
		}
	}
	return hr
}

// newestReviewed is the head of the newest review_result with a verdict in evs, "" for none.
func newestReviewed(evs []model.Event) string {
	for _, ev := range slices.Backward(evs) {
		if ev.Type == model.EventReviewResult && model.ReviewVerdict(ev.Attrs[model.AttrVerdict]) != model.ReviewFailed {
			return ev.Attrs[model.AttrHead]
		}
	}
	return ""
}

// notReady reports whether the newest review of the head is not ready.
func (hr headReviews) notReady() bool {
	return hr.ok && model.ReviewVerdict(hr.result.Attrs[model.AttrVerdict]) == model.ReviewNotReady
}

// freshReviewTurn decides a not-ready review of head before the worker is nudged: a fresh review fanind asked for
// that is still not ready pauses the task once, one asked for that has no result yet runs, and a failed fact the review
// rested on that passes now asks a fresh review (SCENARIOS OC-63, OC-67). handled is false when the nudge goes on.
func (s *Scheduler) freshReviewTurn(ctx context.Context, p config.Project, run model.Run, pr int, head,
	paused string) (handled bool, err error) {
	evs, err := s.reviewEvents(ctx, run.TaskID)
	if err != nil {
		return false, err
	}
	hr := reviewsOf(evs, head)
	switch {
	case !hr.notReady():
		return false, nil
	case hr.asked && hr.requested.Seq > hr.result.Seq:
		return true, s.review(ctx, p, run, pr, head)
	case hr.asked && !hr.resumed:
		return true, s.freshStillNotReady(ctx, p, run, pr, paused)
	case hr.asked:
		return false, nil
	}
	if s.fresh.read[run.TaskID] == hr.result.Seq {
		return false, nil
	}
	s.fresh.read[run.TaskID] = hr.result.Seq
	if !s.factPasses(ctx, p, run, pr, hr) {
		return false, nil
	}
	if err := s.askFresh(ctx, p, run, pr, head, model.ReviewRequestFact, nil); err != nil {
		return true, err
	}
	return true, s.review(ctx, p, run, pr, head)
}

// factPasses reports whether a fact the not-ready review of hr saw failing passes on the PR's unchanged head now; an
// unreadable fact or a moved head is no verdict and keeps the review.
func (s *Scheduler) factPasses(ctx context.Context, p config.Project, run model.Run, pr int, hr headReviews) bool {
	fc, ok := s.d.Reviewer.(FactChecker)
	if !ok {
		return false
	}
	failed, err := s.failedFacts(ctx, p, pr, hr.result)
	if err != nil || len(failed) == 0 {
		if err != nil {
			s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: blocker ledger unreadable; facts not rechecked",
				"pr", pr, "err", err)
		}
		return false
	}
	head, facts, err := fc.Facts(ctx, p, pr)
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if err != nil {
		log.WarnContext(ctx, "sched: facts unreadable; the review stands", "pr", pr, "err", err)
		return false
	}
	reviewed := hr.result.Attrs[model.AttrHead]
	if head != reviewed {
		log.InfoContext(ctx, "sched: facts not rechecked, the head moved", "pr", pr, "head", head, "reviewed", reviewed)
		return false
	}
	for _, f := range facts {
		if f.Pass && slices.Contains(failed, f.Name) {
			log.InfoContext(ctx, "sched: a failed fact of the review passes now", "pr", pr, "head", head, "fact", f.Name,
				"reason", f.Reason)
			return true
		}
	}
	return false
}

// failedFacts is the facts the review of result saw failing; a review that recorded none takes the facts its open
// blockers name.
func (s *Scheduler) failedFacts(ctx context.Context, p config.Project, pr int, result model.Event) ([]string, error) {
	if v, ok := result.Attrs[model.AttrFailedFacts]; ok {
		return model.SplitFacts(v), nil
	}
	l, _, err := s.d.Store.BlockerLedger(ctx, p.Name, pr)
	if err != nil {
		return nil, err
	}
	return model.FactsNamedBy(l), nil
}

// askFresh records the fresh review of head fanind asks for, with the task move of move in the same transaction,
// and forgets the head as reviewed, so it is reviewed again.
func (s *Scheduler) askFresh(ctx context.Context, p config.Project, run model.Run, pr int, head, reason string,
	move func(ctx context.Context, tx *store.Tx) error) error {
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if move != nil {
			if err := move(ctx, tx); err != nil {
				return err
			}
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewRequested, Project: p.Name,
			TaskID: run.TaskID, RunID: run.ID, Detail: fmt.Sprintf("#%d", pr),
			Attrs: model.Attrs{model.AttrHead: head, model.AttrReason: reason}})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: ask a fresh review of %s#%d head %s: %w", run.TaskID, pr, head, err)
	}
	delete(s.reviewed, run.TaskID)
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: fresh review of an unchanged head", "pr", pr,
		"head", head, "reason", reason)
	return nil
}

// freshStillNotReady pauses the task once with the open blockers of the fresh review (SCENARIOS OC-67): the head did
// not change, so a nudge has nothing new to send.
func (s *Scheduler) freshStillNotReady(ctx context.Context, p config.Project, run model.Run, pr int,
	paused string) error {
	detail := paused + "; " + FreshNotReadyDetail
	l, _, err := s.d.Store.BlockerLedger(ctx, p.Name, pr)
	if err != nil {
		return fmt.Errorf("sched: read the blocker ledger of %s#%d: %w", p.Name, pr, err)
	}
	if ids := openIDs(l); ids != "" {
		detail += ": " + ids
	}
	if b := s.openBlockers(ctx, p, run, pr); b != "" {
		detail += "; open blockers: " + b
	}
	return s.pauseReview(ctx, p, run, model.StopOther, detail)
}

// FreshReadyNote is the handover note of a worker started after a fresh review of the unchanged head was ready: PR
// %d, head %s (SCENARIOS OC-64).
const FreshReadyNote = "fanind reviewed head %[2]s of PR #%[1]d again and the review is ready: change nothing and " +
	"report done_pr #%[1]d again, so the gate merges it."

// freshBegin is what beginFresh decided for a queued task: held keeps it from a worker, note goes into the
// handover of the worker it starts.
type freshBegin struct {
	held bool
	note string
}

// beginFresh decides a queued task before a worker starts (SCENARIOS OC-64, OC-65, OC-67). After an owner resume
// that follows a not-ready review no fresh review followed, it asks a fresh review of that head and holds the task;
// while that review runs the task stays held; a fresh result that is still not ready pauses the task once, a ready
// one starts the worker with FreshReadyNote. A fresh review that failed starts the worker as before.
func (s *Scheduler) beginFresh(ctx context.Context, p config.Project, task model.Task) (freshBegin, error) {
	if s.d.Reviewer == nil {
		return freshBegin{}, nil
	}
	runs, err := s.d.Store.Runs(ctx, task.ID)
	if err != nil {
		return freshBegin{}, fmt.Errorf("sched: read the runs of %s: %w", task.ID, err)
	}
	run, pr, ok := gatedPR(task, runs)
	if !ok || run.Result == nil || run.Result.Kind != model.ResultDonePR {
		return freshBegin{}, nil
	}
	evs, err := s.reviewEvents(ctx, task.ID)
	if err != nil {
		return freshBegin{}, err
	}
	head := freshHead(evs)
	hr := reviewsOf(evs, head)
	switch {
	case hr.asked && hr.requested.RunID != run.ID:
		return freshBegin{}, nil
	case hr.asked && (!hr.ok || hr.requested.Seq > hr.result.Seq):
		if failedSince(evs, hr.requested.Seq) {
			delete(s.fresh.hold, task.ID)
			return freshBegin{}, nil
		}
		return s.holdFresh(ctx, p, run, pr, head)
	case hr.asked && hr.resumed:
		return freshBegin{}, nil
	case hr.asked && hr.notReady():
		run.Worker.Pane = ""
		return freshBegin{held: true}, s.freshStillNotReady(ctx, p, run, pr, PausedDetail+run.Worker.Agent+": #"+
			strconv.Itoa(pr)+" review: not ready")
	case hr.asked:
		return freshBegin{note: fmt.Sprintf(FreshReadyNote, pr, head)}, nil
	case !hr.notReady() || !hr.resumed:
		return freshBegin{}, nil
	}
	if err := s.askFresh(ctx, p, run, pr, head, model.ReviewRequestResume, nil); err != nil {
		return freshBegin{}, err
	}
	return s.holdFresh(ctx, p, run, pr, head)
}

// holdFresh starts the fresh review of head and holds the task from a worker while it runs; a review that could not
// start (a quota defers it, say) holds nothing, so the worker starts as before.
func (s *Scheduler) holdFresh(ctx context.Context, p config.Project, run model.Run, pr int,
	head string) (freshBegin, error) {
	if err := s.review(ctx, p, run, pr, head); err != nil {
		return freshBegin{}, err
	}
	if !s.inFlight(run.TaskID, model.LeaseReview) {
		delete(s.fresh.hold, run.TaskID)
		if held, err := s.rateHeld(ctx, p, run, gate.TimerRetry); err != nil || held {
			if held {
				s.fresh.hold[run.TaskID], s.fresh.until[run.TaskID] = true, s.rateHoldEnd(p)
			}
			return freshBegin{held: held}, err
		}
		return freshBegin{}, nil
	}
	delete(s.fresh.until, run.TaskID)
	s.fresh.hold[run.TaskID] = true
	return freshBegin{held: true}, nil
}

// freshHead is the head of the newest review_requested when it follows the newest review_result with a verdict, else
// the head of that review_result; "" for neither.
func freshHead(evs []model.Event) string {
	for _, ev := range slices.Backward(evs) {
		switch {
		case ev.Type == model.EventReviewRequested:
			return ev.Attrs[model.AttrHead]
		case ev.Type == model.EventReviewResult && model.ReviewVerdict(ev.Attrs[model.AttrVerdict]) != model.ReviewFailed:
			return ev.Attrs[model.AttrHead]
		}
	}
	return ""
}

// failedSince reports whether a review run failed or timed out after seq.
func failedSince(evs []model.Event, seq int64) bool {
	return slices.ContainsFunc(evs, func(ev model.Event) bool {
		return ev.Seq > seq && (ev.Type == model.EventReviewFailed || ev.Type == model.EventReviewTimedOut)
	})
}

// recheckFresh runs once per fanind start (SCENARIOS OC-65): a queued task whose fresh review a stop cut off is held
// and reviewed again; a paused task whose not-ready review rested on a failed fact that passes now on the unchanged
// head is queued, held and reviewed again.
func (s *Scheduler) recheckFresh(ctx context.Context) error {
	if s.d.Reviewer == nil {
		return nil
	}
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the open tasks for the fact recheck: %w", err)
	}
	for _, t := range tasks {
		p, ok := s.project(t.Project)
		if !ok {
			continue
		}
		switch t.State {
		case model.TaskQueued:
			_, err = s.beginFresh(ctx, p, t)
		case model.TaskPaused:
			err = s.recheckPaused(ctx, p, t)
		}
		if err != nil {
			return fmt.Errorf("sched: recheck the fresh review of task %s: %w", t.ID, err)
		}
	}
	return nil
}

// recheckPaused queues paused task t and asks a fresh review of the head of its not-ready review when a fact that
// review saw failing passes now on the unchanged head; nothing else moves.
func (s *Scheduler) recheckPaused(ctx context.Context, p config.Project, t model.Task) error {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
	}
	run, pr, ok := gatedPR(t, runs)
	if !ok || run.Result == nil || run.Result.Kind != model.ResultDonePR {
		return nil
	}
	evs, err := s.reviewEvents(ctx, t.ID)
	if err != nil {
		return err
	}
	head := newestReviewed(evs)
	hr := reviewsOf(evs, head)
	if !hr.notReady() || hr.asked || !s.factPasses(ctx, p, run, pr, hr) {
		return nil
	}
	err = s.askFresh(ctx, p, run, pr, head, model.ReviewRequestRestart, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CloseTaskQuestions(ctx, t.ID, model.QuestionStuck, freshRequestAnswer); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, t.ID, model.TaskQueued, FreshRestartDetail)
	})
	if err != nil {
		return err
	}
	_, err = s.holdFresh(ctx, p, run, pr, head)
	return err
}

// continueFresh is the continuation of a queued task after beginFresh: held when a fresh review holds it, with the
// ready note in the handover (SCENARIOS OC-64).
func (s *Scheduler) continueFresh(ctx context.Context, p config.Project, task model.Task) (continued, error) {
	fresh, err := s.beginFresh(ctx, p, task)
	if err != nil || fresh.held {
		return continued{held: fresh.held}, err
	}
	cont, err := s.continuation(ctx, p, task)
	if cont.ok && fresh.note != "" {
		cont.handover.Open = append(cont.handover.Open, fresh.note)
	}
	return cont, err
}
