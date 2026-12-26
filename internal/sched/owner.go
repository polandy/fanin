package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// ErrNoWorker is an owner answer whose question names no live run to deliver to.
var ErrNoWorker = errors.New("sched: no live worker for the answer")

// Questions takes dialogs and pane answers and asks plan revisions and stuck tasks; *owner.Service is the real one.
type Questions interface {
	AskWith(ctx context.Context, q model.OwnerQuestion, before func(ctx context.Context, tx *store.Tx) error) (string, error)
	AskDialog(ctx context.Context, d owner.Dialog) (string, error)
	AnsweredInPane(ctx context.Context, run model.RunID) (int, error)
	// AskStuck asks about a task that stopped without a result, unless it has an open question (OA-13, OA-14).
	AskStuck(ctx context.Context, task model.TaskID, cause model.StopCause) (bool, error)
	// AskStuckWith is AskStuck that first runs before in the same transaction (OA-16).
	AskStuckWith(ctx context.Context, task model.TaskID, cause model.StopCause,
		before func(ctx context.Context, tx *store.Tx) error) (bool, error)
	// CloseStale closes the stuck questions of a task that is no longer stuck, all of an ended one (OA-18).
	CloseStale(ctx context.Context, task model.TaskID) (bool, error)
	// AutoAnswer answers an open question of owner.AutoKinds with its recommended option within limits;
	// owner.ErrAutoRefused leaves it open (OA-23).
	AutoAnswer(ctx context.Context, question string, limits owner.Limits, sharedPaths ...string) error
	// Autonomy reads the owner settings that hold for a project (AU-23).
	Autonomy(ctx context.Context, project string) (owner.Autonomy, bool, error)
	// PolicyInEffect is whether fanin answers routine stops of project (AU-22); owner.ErrUnreadableSetting is no answer.
	PolicyInEffect(ctx context.Context, project string, unclaimedAsk bool) (owner.Policy, error)
	// AskNote asks about a project's stalled loop without moving the task (WD-13); CloseNote closes it once it runs.
	AskNote(ctx context.Context, q model.OwnerQuestion) (string, error)
	CloseNote(ctx context.Context, task model.TaskID) error
	// ClosePark closes the open parked-PR questions of a task (CH-8).
	ClosePark(ctx context.Context, task model.TaskID) error
	// CloseGated closes the open gated questions of a task whose PR merged or got the go (MG-15, MG-16).
	CloseGated(ctx context.Context, task model.TaskID) error
	// AskNoteWith is AskNote that first runs before in the same transaction (WD-28); CloseBudget closes its
	// budget questions once the task made progress.
	AskNoteWith(ctx context.Context, q model.OwnerQuestion, before func(ctx context.Context, tx *store.Tx) error) (string, error)
	CloseBudget(ctx context.Context, task model.TaskID) error
}

// OwnerDelivery is the owner.Deliverer into the question's run: a key, typed text or a prompt (OA-1 to OA-3, OA-21).
type OwnerDelivery struct {
	Store   *store.Store
	Runtime runtime.WorkerRuntime
	// Log takes the unsent-message log line; nil is slog.Default.
	Log *slog.Logger
}

// Deliver sends d to the worker of its question's run; a question without a live run is ErrNoWorker. A plan
// or stalled question has no worker: the scheduler reads its recorded answer once the task is queued again
// (SCENARIOS PL-4, WD-13). A tool answer reaches the worker as its fanin_ask result, so nothing is typed (SCENARIOS AW-24),
// and the answer to a question about the pane presses no key (AW-70).
func (o OwnerDelivery) Deliver(ctx context.Context, d owner.Delivery) error {
	q := d.Question
	if q.Kind == model.QuestionPlan || q.Kind == model.QuestionStalled || q.Kind == model.QuestionParked ||
		q.Kind == model.QuestionGated || q.Kind == model.QuestionBlocker || q.Kind == model.QuestionLearn ||
		q.Kind == model.QuestionBudget {
		return nil
	}
	if q.RunID == "" {
		return fmt.Errorf("%w: question %q of task %q names no run; answer the worker by hand", ErrNoWorker, q.ID,
			q.TaskID)
	}
	run, err := o.Store.Run(ctx, q.RunID)
	if err != nil {
		return fmt.Errorf("sched: read run %s of question %q: %w", q.RunID, q.ID, err)
	}
	if run.State.Terminal() || run.Worker.Agent == "" {
		return fmt.Errorf("%w: run %s of question %q is %s; cancel the task or answer a newer question",
			ErrNoWorker, run.ID, q.ID, run.State)
	}
	if q.Kind.AnswerInResult() || q.PaneOnly() {
		return nil
	}
	h := handle(q.Project, run)
	if d.Mode == owner.DeliverKey {
		if err := o.Runtime.Press(ctx, h, strconv.Itoa(d.Option)); err != nil || d.Typed == "" {
			return err
		}
		return o.Runtime.Type(ctx, h, d.Typed)
	}
	log := o.Log
	if log == nil {
		log = slog.Default()
	}
	log = log.With("project", q.Project, "task_id", string(run.TaskID), "run_id", string(run.ID))
	return promptSubmitted(ctx, o.Runtime, log, h, d.Prompt())
}

// payOwner hands the watch's owed dialog or pane answer to the owner; a failure keeps it owed (AW-9, WA-3).
func (s *Scheduler) payOwner(ctx context.Context, w *watch) error {
	ev := w.owed
	if ev == nil || s.d.Owner == nil {
		w.owed = nil
		return nil
	}
	var err error
	switch ev.Type {
	case runtime.RunEventDialog:
		d := owner.Dialog{TaskID: w.run.TaskID, RunID: w.run.ID, Text: ev.Dialog, Options: ev.Options, Screen: ev.Screen}
		_, err = s.d.Owner.AskDialog(ctx, d)
		if errors.Is(err, model.ErrInvalidQuestion) && len(d.Options) > 0 {
			d.Options = nil
			_, err = s.d.Owner.AskDialog(ctx, d)
		}
	case runtime.RunEventAnsweredInPane:
		_, err = s.d.Owner.AnsweredInPane(ctx, w.run.ID)
	}
	if err != nil {
		return fmt.Errorf("sched: hand the %s of run %s to the owner: %w", ev.Type, w.run.ID, err)
	}
	w.owed = nil
	return nil
}

// onDialog hands the dialog ev of w to the owner; a repeat only when it needs its question again (AW-9, AW-71).
func (s *Scheduler) onDialog(ctx context.Context, w *watch, ev runtime.RunEvent) error {
	if ev.Repeat {
		if s.d.Owner == nil {
			return nil
		}
		if ask, err := s.unasked(ctx, w, ev); err != nil || !ask {
			return err
		}
	}
	w.owed = &ev
	return s.payOwner(ctx, w)
}

// unasked reports whether the repeated dialog ev of w needs its question again: the task has no open one, and no
// answer of the run came after the terminal was read (AW-71).
func (s *Scheduler) unasked(ctx context.Context, w *watch, ev runtime.RunEvent) (bool, error) {
	qs, err := s.d.Store.TaskQuestions(ctx, w.run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the questions of task %s: %w", w.run.TaskID, err)
	}
	return !slices.ContainsFunc(qs, func(q model.OwnerQuestion) bool {
		return q.AnsweredAt.IsZero() || (q.RunID == w.run.ID && !q.AnsweredAt.Before(ev.At))
	}), nil
}

// payOwed retries what a watch still owes the owner channel.
func (s *Scheduler) payOwed(ctx context.Context) error {
	for _, w := range s.watched {
		if s.errHeld(w.project) {
			continue
		}
		if err := s.payOwner(ctx, w); err != nil {
			if ctx.Err() != nil {
				return err
			}
			s.holdProject(ctx, w.project, s.logFor(w.project, w.run.TaskID, w.run.ID), err)
		}
	}
	return nil
}

// resultAnswered closes a reporting run's open questions: its dialog was answered in the pane (SCENARIOS WA-3).
func (s *Scheduler) resultAnswered(ctx context.Context, ev model.Event) error {
	if s.d.Owner == nil {
		return nil
	}
	if _, err := s.d.Owner.AnsweredInPane(ctx, ev.RunID); err != nil {
		return fmt.Errorf("sched: close the questions of reported run %s: %w", ev.RunID, err)
	}
	return nil
}

// waitsOnOwner says whether run waits on the owner: its last event is a dialog with no later sign of work or
// answer, or its task has an open question of run.
func (s *Scheduler) waitsOnOwner(ctx context.Context, run model.Run, act time.Time) (bool, error) {
	if w := s.watched[run.ID]; w != nil && w.last.Type == runtime.RunEventDialog && !act.After(w.dialogAt) {
		return true, nil
	}
	q, err := s.d.Store.OpenTaskQuestion(ctx, run.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sched: read the open question of task %s: %w", run.TaskID, err)
	}
	return q.RunID == run.ID, nil
}
