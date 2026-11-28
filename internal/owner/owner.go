// Package owner is the owner channel: questions to the owner, their answers, the go on a ready task, hold lifts
// and project pauses (concept: migration step 4, C-LOOP; spec in docs/dev/spec/owner.md).
package owner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// MaxOptionNumber is the highest option number an answer can press (see SCENARIOS OA-1).
const MaxOptionNumber = model.MaxDialogOptions

// The answers the owner channel records on questions the owner did not answer through fanin.
const (
	// SupersededAnswer closes a dialog question once the worker shows another dialog (see SCENARIOS AW-9).
	SupersededAnswer = "superseded by a newer dialog"
	// AnsweredInPaneAnswer closes a question the owner answered in the worker's pane (see SCENARIOS WA-3).
	AnsweredInPaneAnswer = "answered in the pane"
)

// Texts the owner channel writes into questions and task_state events.
const (
	// unreadableDialog is the question text of a dialog whose text could not be read (see SCENARIOS AW-9).
	unreadableDialog = "dialog: unreadable"
	askedPrefix      = "asks the owner: "
	answeredDetail   = "owner answered"
	notifiedDetail   = "owner notified of question "
	notifyFailedText = "owner note for question %s failed: %v"
)

// Errors of the owner channel; the API maps them to status codes.
var (
	// ErrInvalidAnswer is an answer the question does not take; nothing was sent or recorded.
	ErrInvalidAnswer = errors.New("owner: invalid answer")
	// ErrDelivery is a failed delivery to the worker; nothing was recorded.
	ErrDelivery = errors.New("owner: delivery failed")
	// ErrNotReady is a go on a task that is not waiting for one.
	ErrNotReady = errors.New("owner: task not ready")
	// ErrNotCancellable is a cancel of a task that is done, merged or already canceled.
	ErrNotCancellable = errors.New("owner: task cannot be cancelled")
	// ErrNoDeliverer is returned by NoDeliverer.
	ErrNoDeliverer = errors.New("owner: no deliverer")
	// ErrStaleAnswer is an answer to a question or task revision that is no longer open; nothing was sent.
	ErrStaleAnswer = errors.New("owner: stale answer")
)

// Ref binds an answer to the question and task revision the owner read; empty fields are not checked (OA-9).
type Ref struct {
	QuestionID string
	Revision   int64
}

// DeliveryMode is how an answer reaches the worker.
type DeliveryMode string

// The delivery modes.
const (
	// DeliverKey presses the option number in the worker's dialog.
	DeliverKey DeliveryMode = "key"
	// DeliverPrompt sends the answer as the worker's next prompt.
	DeliverPrompt DeliveryMode = "prompt"
)

// Delivery is one validated answer on its way to the worker.
type Delivery struct {
	Question model.OwnerQuestion
	Mode     DeliveryMode
	// Option is the picked option number from 1, or 0 for free text.
	Option int
	// Text is the picked option's label or the free text.
	Text string
}

// Deliverer hands an answer to the worker of the question's run. The scheduler provides the real one.
type Deliverer interface {
	Deliver(ctx context.Context, d Delivery) error
}

// NoDeliverer refuses every delivery, so an answer fails closed where no scheduler delivers to workers.
type NoDeliverer struct{}

// Deliver returns ErrNoDeliverer.
func (NoDeliverer) Deliver(_ context.Context, d Delivery) error {
	return fmt.Errorf("%w: answer to question %q cannot reach run %q; fanind runs no scheduler, set loop: fanin on the project",
		ErrNoDeliverer, d.Question.ID, d.Question.RunID)
}

// Service runs the owner commands against the store.
type Service struct {
	store   *store.Store
	deliver Deliverer
	log     *slog.Logger
	// notifier gets a note per new question; nil sends none.
	notifier notify.Notifier
	// answering serialises answers, so one question is never delivered twice.
	answering sync.Mutex
}

// New returns the owner channel over st; log may be nil.
func New(st *store.Store, d Deliverer, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{store: st, deliver: d, log: log}
}

// SetNotifier sets the push channel that gets a note per new question; call it before serving.
func (s *Service) SetNotifier(n notify.Notifier) { s.notifier = n }

// SetDeliverer sets the channel that hands answers to workers; call it before serving.
func (s *Service) SetDeliverer(d Deliverer) { s.deliver = d }

// Dialog is a dialog read from a worker's pane: its text and the options it numbers.
type Dialog struct {
	TaskID  model.TaskID
	RunID   model.RunID
	Text    string
	Options []string
}

// Ask stores q and moves its task to needs_owner in one transition (see SCENARIOS AW-9).
func (s *Service) Ask(ctx context.Context, q model.OwnerQuestion) (string, error) {
	var id, project string
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		id, project, err = ask(ctx, tx, q)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("owner: ask for task %q: %w", q.TaskID, err)
	}
	s.notifyQuestion(ctx, project, id, q)
	return id, nil
}

// ask stores q and moves its task to needs_owner; it returns the question's ID and the task's project.
func ask(ctx context.Context, tx *store.Tx, q model.OwnerQuestion) (string, string, error) {
	task, err := tx.Task(ctx, q.TaskID)
	if err != nil {
		return "", "", err
	}
	if task.State != model.TaskNeedsOwner {
		if err := tx.SetTaskState(ctx, q.TaskID, model.TaskNeedsOwner, askedPrefix+q.Question); err != nil {
			return "", "", err
		}
	}
	id, err := tx.AskQuestion(ctx, q)
	return id, task.Project, err
}

// notifyQuestion pushes a note about the stored question and logs the outcome as an event. A failed push
// is logged and never undoes the question (see SCENARIOS OA-7).
func (s *Service) notifyQuestion(ctx context.Context, project, id string, q model.OwnerQuestion) {
	if s.notifier == nil {
		return
	}
	ev := model.Event{Type: model.EventNotified, Project: project, TaskID: q.TaskID, RunID: q.RunID,
		Detail: notifiedDetail + id}
	if err := s.notifier.Notify(ctx, notify.Note{Project: project, TaskID: q.TaskID, Text: q.Question}); err != nil {
		ev.Type = model.EventNotifyFailed
		ev.Detail = fmt.Sprintf(notifyFailedText, id, err)
		s.log.ErrorContext(ctx, "owner: note failed", "task_id", q.TaskID, "run_id", q.RunID, "project", project, "err", err)
	}
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil {
		s.log.ErrorContext(ctx, "owner: note event not recorded", "task_id", q.TaskID, "run_id", q.RunID,
			"project", project, "err", err)
	}
}

// AskDialog asks a worker's dialog once per run and supersedes the run's other open dialogs (see SCENARIOS AW-9).
func (s *Service) AskDialog(ctx context.Context, d Dialog) (string, error) {
	text := strings.TrimSpace(d.Text)
	if text == "" {
		text = unreadableDialog
	}
	opts := make([]model.Option, 0, len(d.Options))
	for _, o := range d.Options {
		opts = append(opts, model.Option{Label: o})
	}
	q := model.OwnerQuestion{TaskID: d.TaskID, RunID: d.RunID, Kind: model.QuestionDialog, Question: text,
		Options: opts}
	var id, project string
	asked := false
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var open []model.OwnerQuestion
		if d.RunID != "" {
			var err error
			if open, err = tx.OpenRunQuestions(ctx, d.RunID); err != nil {
				return err
			}
		}
		for _, o := range open {
			if o.Kind != model.QuestionDialog {
				continue
			}
			if o.Question == text && slices.Equal(o.Options, opts) {
				id = o.ID
				return nil
			}
			if err := tx.AnswerQuestion(ctx, o.ID, SupersededAnswer); err != nil {
				return err
			}
		}
		var err error
		id, project, err = ask(ctx, tx, q)
		asked = err == nil
		return err
	})
	if err != nil {
		return "", fmt.Errorf("owner: ask the dialog of task %q: %w", d.TaskID, err)
	}
	if asked {
		s.notifyQuestion(ctx, project, id, q)
	}
	return id, nil
}

// AnsweredInPane closes the run's open questions, answered in the pane, and returns how many (see SCENARIOS WA-3).
func (s *Service) AnsweredInPane(ctx context.Context, run model.RunID) (int, error) {
	s.answering.Lock()
	defer s.answering.Unlock()
	var n int
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		open, err := tx.OpenRunQuestions(ctx, run)
		if err != nil {
			return err
		}
		for _, q := range open {
			if err := tx.AnswerQuestion(ctx, q.ID, AnsweredInPaneAnswer); err != nil {
				return err
			}
		}
		n = len(open)
		if n == 0 {
			return nil
		}
		return resumeTask(ctx, tx, open[0])
	})
	if err != nil {
		return 0, fmt.Errorf("owner: close the questions of run %q answered in the pane: %w", run, err)
	}
	return n, nil
}

// Answer validates raw against the task's open question and ref, delivers it and only then records it. An
// invalid or stale answer or a failed delivery records nothing (see SCENARIOS OA-1, OA-2, OA-3, OA-9).
func (s *Service) Answer(ctx context.Context, task model.TaskID, raw string, ref Ref) (Delivery, error) {
	s.answering.Lock()
	defer s.answering.Unlock()
	if err := s.checkRef(ctx, task, ref); err != nil {
		return Delivery{}, err
	}
	q, err := s.store.OpenTaskQuestion(ctx, task)
	if err != nil {
		return Delivery{}, fmt.Errorf("owner: answer task %q: %w", task, err)
	}
	seen, err := s.store.Task(ctx, task)
	if err != nil {
		return Delivery{}, fmt.Errorf("owner: answer task %q: %w", task, err)
	}
	if ref.QuestionID != "" && ref.QuestionID != q.ID {
		return Delivery{}, fmt.Errorf("%w: question %q of task %q is not its newest open one %q; answer that one",
			ErrStaleAnswer, ref.QuestionID, task, q.ID)
	}
	d, err := Parse(q, raw)
	if err != nil {
		return Delivery{}, err
	}
	if err := s.deliver.Deliver(ctx, d); err != nil {
		return Delivery{}, fmt.Errorf("%w: question %q of task %q: %w; nothing was recorded, answer again",
			ErrDelivery, q.ID, task, err)
	}
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.AnswerQuestion(ctx, q.ID, d.Text); err != nil {
			return err
		}
		err := resumeTaskAt(ctx, tx, q, seen.Revision)
		if errors.Is(err, store.ErrStaleRevision) {
			s.log.WarnContext(ctx, "owner: task moved on during the answer; left as it is", "task_id", task,
				"run_id", q.RunID, "project", q.Project, "err", err)
			return nil
		}
		return err
	})
	if err != nil {
		s.log.ErrorContext(ctx, "owner: answer delivered but not recorded", "task_id", task, "run_id", q.RunID,
			"project", q.Project, "err", err)
		return Delivery{}, fmt.Errorf("owner: record the answer to question %q: %w", q.ID, err)
	}
	return d, nil
}

// checkRef refuses an answer bound to a closed or foreign question, or to a revision the task has left.
func (s *Service) checkRef(ctx context.Context, task model.TaskID, ref Ref) error {
	if ref.QuestionID != "" {
		named, err := s.store.Question(ctx, ref.QuestionID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return fmt.Errorf("%w: task %q has no question %q; read its open question again", ErrStaleAnswer, task,
				ref.QuestionID)
		case err != nil:
			return fmt.Errorf("owner: answer task %q: %w", task, err)
		case named.TaskID != task:
			return fmt.Errorf("%w: question %q belongs to task %q, not %q; answer it on its own task",
				ErrStaleAnswer, ref.QuestionID, named.TaskID, task)
		case !named.AnsweredAt.IsZero():
			return fmt.Errorf("%w: question %q of task %q is already closed: %s; read its open question again",
				ErrStaleAnswer, ref.QuestionID, task, named.Answer)
		}
	}
	if ref.Revision == 0 {
		return nil
	}
	t, err := s.store.Task(ctx, task)
	if err != nil {
		return fmt.Errorf("owner: answer task %q: %w", task, err)
	}
	if t.Revision != ref.Revision {
		return fmt.Errorf("%w: task %q is at revision %d, the answer names revision %d; read its open question again",
			ErrStaleAnswer, task, t.Revision, ref.Revision)
	}
	return nil
}

// resumeTask moves a needs_owner task on once its question is answered: back to its run, else to the queue.
func resumeTask(ctx context.Context, tx *store.Tx, q model.OwnerQuestion) error {
	task, err := tx.Task(ctx, q.TaskID)
	if err != nil {
		return err
	}
	return resumeTaskAt(ctx, tx, q, task.Revision)
}

// resumeTaskAt is resumeTask for a task read at revision rev; a task written since is store.ErrStaleRevision.
func resumeTaskAt(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, rev int64) error {
	task, err := tx.Task(ctx, q.TaskID)
	if err != nil {
		return err
	}
	if task.State != model.TaskNeedsOwner && task.Revision == rev {
		return nil
	}
	to := model.TaskQueued
	if q.RunID != "" {
		to = model.TaskRunning
	}
	return tx.SetTaskStateAt(ctx, q.TaskID, rev, to, answeredDetail)
}

// Parse reads raw as an answer to q: an option number 1..MaxOptionNumber that q has, or free text when q allows
// it. Anything else is ErrInvalidAnswer, with the options (see SCENARIOS OA-1).
func Parse(q model.OwnerQuestion, raw string) (Delivery, error) {
	raw = strings.TrimSpace(raw)
	mode := DeliverPrompt
	if q.Kind == model.QuestionDialog {
		mode = DeliverKey
	}
	if len(raw) == 1 && raw[0] >= '1' && raw[0] <= '0'+MaxOptionNumber {
		n := int(raw[0] - '0')
		if n <= len(q.Options) {
			return Delivery{Question: q, Mode: mode, Option: n, Text: q.Options[n-1].Label}, nil
		}
		return Delivery{}, fmt.Errorf("%w: option %d of question %q; pick one of %s", ErrInvalidAnswer, n, q.ID,
			optionList(q))
	}
	if raw != "" && q.AllowText {
		return Delivery{Question: q, Mode: DeliverPrompt, Text: raw}, nil
	}
	return Delivery{}, fmt.Errorf("%w: %q to question %q takes only an option number; pick one of %s",
		ErrInvalidAnswer, raw, q.ID, optionList(q))
}

func optionList(q model.OwnerQuestion) string {
	parts := make([]string, 0, len(q.Options))
	for i, o := range q.Options {
		parts = append(parts, fmt.Sprintf("%d) %s", i+1, o.Label))
	}
	return strings.Join(parts, ", ")
}
