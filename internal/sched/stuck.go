package sched

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// stuckAskFailed is logged when the owner cannot be asked about a stuck task; the next start asks again.
const stuckAskFailed = "sched: cannot ask the owner about a stuck task; the next start asks again"

// StuckStartedAnswer closes the stuck question of a queued task that starts on its own, once the task it waited on
// is done (SCENARIOS OA-14).
const StuckStartedAnswer = "task started"

// stopStates are the states in which a task waits on the owner (SCENARIOS OA-13, OA-16).
var stopStates = []model.TaskState{model.TaskPaused, model.TaskFailed, model.TaskNeedsOwner}

// askAllStuck closes the stale questions of the scheduled projects and asks the owner once about every stuck task
// (SCENARIOS OA-13, OA-18).
func (s *Scheduler) askAllStuck(ctx context.Context) {
	if s.d.Owner == nil {
		return
	}
	s.closeAllStale(ctx)
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		s.d.Log.ErrorContext(ctx, stuckAskFailed, "err", err)
		return
	}
	for _, t := range tasks {
		if _, ok := s.project(t.Project); ok && (t.State == model.TaskQueued || slices.Contains(stopStates, t.State)) {
			s.askStuck(ctx, t)
		}
	}
}

// onStuck asks the owner about task id once it is stopped or stranded, and about the queued tasks whose wait chain
// ends in it once it is failed or canceled; else it closes their stale stuck questions (SCENARIOS OA-13, OA-14,
// OA-18, CH-17).
func (s *Scheduler) onStuck(ctx context.Context, id model.TaskID) {
	s.onStuckAt(ctx, id, 0)
}

// onStuckAt is onStuck for the handler of the event with sequence seq: a question of the task answered after seq
// leaves the task to the answer's own event (SCENARIOS OC-50); zero asks regardless.
func (s *Scheduler) onStuckAt(ctx context.Context, id model.TaskID, seq int64) {
	if s.d.Owner == nil {
		return
	}
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		s.d.Log.ErrorContext(ctx, stuckAskFailed, "task_id", id, "err", err)
		return
	}
	if task.State == model.TaskQueued || slices.Contains(stopStates, task.State) {
		s.askStuckAt(ctx, task, seq)
	}
	s.closeStale(ctx, task)
	tasks, err := s.d.Store.ProjectTasks(ctx, task.Project)
	if err != nil {
		s.d.Log.ErrorContext(ctx, stuckAskFailed, "task_id", id, "err", err)
		return
	}
	dead := task.State == model.TaskFailed || task.State == model.TaskCanceled
	for _, t := range tasks {
		if t.State != model.TaskQueued {
			continue
		}
		waits, err := s.waitsOn(ctx, t, id)
		switch {
		case err != nil:
			s.logFor(t.Project, t.ID, "").ErrorContext(ctx, stuckAskFailed, "err", err)
		case !waits:
		case dead:
			s.askStuck(ctx, t)
		default:
			s.closeStale(ctx, t)
		}
	}
}

// reask asks the owner again about stopped task id whose last question closed without moving it, so a stopped
// task always has an open question (SCENARIOS OA-51).
func (s *Scheduler) reask(ctx context.Context, id model.TaskID) {
	if s.d.Owner == nil || id == "" {
		return
	}
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		s.d.Log.ErrorContext(ctx, stuckAskFailed, "task_id", id, "err", err)
		return
	}
	if slices.Contains(stopStates, task.State) {
		s.askStuck(ctx, task)
	}
}

// askUnasked asks the owner about stopped or queued task t without an open question; another repair of t that
// waits never keeps it from the question (SCENARIOS WD-8, OA-51).
func (s *Scheduler) askUnasked(ctx context.Context, p config.Project, t model.Task, g gaps) error {
	if s.d.Owner == nil || !g.unasked {
		return nil
	}
	ok, err := s.d.Owner.AskStuck(ctx, t.ID)
	if err != nil {
		s.logFor(p.Name, t.ID, "").ErrorContext(ctx, reconcileAskFailed, "err", err)
		return nil
	}
	if !ok {
		return nil
	}
	return s.recordReconciled(ctx, p, t.ID, "", ReconcileNoQuestion, nil)
}

// waitsOn reports whether a wait of t resolves to task id through superseded_by (SCENARIOS CH-17).
func (s *Scheduler) waitsOn(ctx context.Context, t model.Task, id model.TaskID) (bool, error) {
	for _, a := range t.After {
		end, err := s.d.Store.ResolveAfter(ctx, a)
		if err != nil {
			return false, err
		}
		if end == id {
			return true, nil
		}
	}
	return false, nil
}

// closeStale asks Owner to close the stuck questions of task once it is no longer stuck, logging a failure.
func (s *Scheduler) closeStale(ctx context.Context, task model.Task) {
	closed, err := s.d.Owner.CloseStale(ctx, task.ID)
	log := s.logFor(task.Project, task.ID, "")
	if err != nil {
		log.ErrorContext(ctx, "sched: cannot close a stale stuck question", "err", err)
		return
	}
	if closed {
		log.InfoContext(ctx, "sched: closed a stale stuck question", "state", task.State)
	}
}

// askStuck asks Owner about task, logging a failure; a task whose stopped run still saves its work is asked once the
// work_saved is recorded (SCENARIOS AW-51).
func (s *Scheduler) askStuck(ctx context.Context, task model.Task) {
	s.askStuckAt(ctx, task, 0)
}

// errAnsweredLater aborts a stuck question whose task had a question answered after the event that prompted it.
var errAnsweredLater = errors.New("sched: a question of the task was answered after the event")

// askStuckAt is askStuck that, with a non-zero seq, asks only while no question of the task was answered after seq;
// the check shares the transaction of the ask.
func (s *Scheduler) askStuckAt(ctx context.Context, task model.Task, seq int64) {
	if s.saving[task.ID] {
		return
	}
	var before func(context.Context, *store.Tx) error
	if seq != 0 {
		before = func(ctx context.Context, tx *store.Tx) error {
			last, err := tx.LastTaskEvent(ctx, task.ID, model.EventQuestionAnswered)
			switch {
			case errors.Is(err, store.ErrNotFound):
				return nil
			case err != nil:
				return err
			case last.Seq > seq:
				return errAnsweredLater
			}
			return nil
		}
	}
	asked, err := s.d.Owner.AskStuckWith(ctx, task.ID, before)
	log := s.logFor(task.Project, task.ID, "")
	if errors.Is(err, errAnsweredLater) {
		return
	}
	if err != nil {
		log.ErrorContext(ctx, stuckAskFailed, "err", err)
		return
	}
	if asked {
		log.InfoContext(ctx, "sched: asked the owner about a stuck task", "state", task.State)
	}
}

// closeAllStale closes the stale questions of the scheduled projects; a failed read is logged (SCENARIOS OA-18).
func (s *Scheduler) closeAllStale(ctx context.Context) {
	qs, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		s.d.Log.ErrorContext(ctx, stuckAskFailed, "err", err)
		return
	}
	seen := map[model.TaskID]bool{}
	for _, q := range qs {
		if _, ok := s.project(q.Project); !ok || seen[q.TaskID] {
			continue
		}
		seen[q.TaskID] = true
		task, err := s.d.Store.Task(ctx, q.TaskID)
		if err != nil {
			s.d.Log.ErrorContext(ctx, stuckAskFailed, "task_id", q.TaskID, "err", err)
			continue
		}
		s.closeStale(ctx, task)
	}
}

// post hands fn to the loop goroutine and reports whether it took fn; it gives up when ctx ends first.
func (s *Scheduler) post(ctx context.Context, fn func(context.Context)) bool {
	return s.postWithin(ctx, nil, fn) == postTaken
}

// The outcomes of postWithin.
const (
	postTaken = iota
	postCancelled
	postExpired
)

// postWithin is post that also gives up when expire fires first; a nil expire never does.
func (s *Scheduler) postWithin(ctx context.Context, expire <-chan time.Time, fn func(context.Context)) int {
	s.background.Add(1)
	select {
	case s.done <- func(ctx context.Context) {
		defer s.background.Add(-1)
		fn(ctx)
	}:
		return postTaken
	case <-ctx.Done():
		s.background.Add(-1)
		return postCancelled
	case <-expire:
		s.background.Add(-1)
		return postExpired
	}
}

// goCounted runs fn on its own goroutine through safego.Go and counts it in background until fn returns.
func (s *Scheduler) goCounted(ctx context.Context, log *slog.Logger, fn func(context.Context)) {
	s.background.Add(1)
	safego.Go(ctx, log, func(ctx context.Context) {
		defer s.background.Add(-1)
		fn(ctx)
	})
}
