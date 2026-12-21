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
	"github.com/polandy/fanin/internal/store"
)

// MaxOptionNumber is the highest option number an answer can press (see SCENARIOS OA-1).
const MaxOptionNumber = model.MaxDialogOptions

// The answers the owner channel records on questions the owner did not answer through fanin.
const (
	// SupersededAnswer closes a dialog question once the worker shows another dialog (see SCENARIOS AW-9).
	SupersededAnswer = "superseded by a newer dialog"
	// SupersededQuestionAnswer closes a tool question once the worker asks another one (see SCENARIOS AW-24).
	SupersededQuestionAnswer = "superseded by a newer question"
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
	// ErrHeadMoved is a gated question's Go for a PR head that is no longer the task's; it also wraps ErrNotReady.
	ErrHeadMoved = errors.New("owner: PR head moved")
	// ErrNotCancellable is a cancel of a task that is done, merged or already canceled.
	ErrNotCancellable = errors.New("owner: task cannot be cancelled")
	// ErrBadReplacement is a cancel whose replacement is unknown, dead, of another project or closes a wait cycle.
	ErrBadReplacement = errors.New("owner: bad replacement")
	// ErrNoDeliverer is returned by NoDeliverer.
	ErrNoDeliverer = errors.New("owner: no deliverer")
	// ErrNotResumable is a resume of a task that is not paused, needs_owner, failed or running on a never-started run.
	ErrNotResumable = errors.New("owner: task cannot be resumed")
	// ErrInvalidPriority is a priority change to a value that is not high, normal or low.
	ErrInvalidPriority = errors.New("owner: invalid priority")
	// ErrNotMovable is a queue move of a task, or onto a reference, that is neither queued nor paused (OA-55).
	ErrNotMovable = errors.New("owner: task is not in the queue")
	// ErrCrossProject is a queue move onto a task of another project (OA-55).
	ErrCrossProject = errors.New("owner: tasks of two projects")
	// ErrInvalidPlacement is a queue move with an unknown placement or the wrong reference (OA-55).
	ErrInvalidPlacement = errors.New("owner: invalid placement")
	// ErrInvalidBatch is a queue batch with no ops, too many, or an op that neither sets a priority nor moves (OA-61).
	ErrInvalidBatch = errors.New("owner: invalid queue batch")
	// ErrQueueChanged is a queue batch, such as an Undo, whose revision is no longer the queue's; nothing changed.
	ErrQueueChanged = errors.New("owner: the queue changed")
	// ErrNotQueued is a priority change on a task that is not queued.
	ErrNotQueued = errors.New("owner: task is not queued")
	// ErrNotStranded is a release of a task that waits on no failed or canceled task.
	ErrNotStranded = errors.New("owner: task is not stranded")
	// ErrNotWaiting is a retry gate or mark done on a task that is not needs_owner, or a retry gate without a PR.
	ErrNotWaiting = errors.New("owner: task is not waiting for the owner")
	// ErrAmbiguousAnswer is an answer without a question ID to a task with several open questions; nothing was sent.
	ErrAmbiguousAnswer = errors.New("owner: ambiguous answer")
	// ErrStaleAnswer is an answer to a question or task revision that is no longer open; nothing was sent.
	ErrStaleAnswer = errors.New("owner: stale answer")
	// ErrBadFixTask is a ci hold whose fix task is not an unfinished task of the project.
	ErrBadFixTask = errors.New("owner: bad ci fix task")
	// ErrBadReleasePR is a release hold without a PR number above 0, or on a PR another release hold waits for.
	ErrBadReleasePR = errors.New("owner: bad release PR")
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
	// Typed is the text to type once a free-text dialog option is pressed.
	Typed string
	// Note is set when the question was stale and closed without running the answer (OA-18).
	Note string
}

// Recorded is the answer as the question and the event log keep it.
func (d Delivery) Recorded() string {
	if d.Typed == "" {
		return d.Text
	}
	return d.Text + ": " + d.Typed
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
	notifier Notifier
	// followUps queues the follow-up task of an overturned decision after its run ended; nil queues none.
	followUps FollowUps
	// milestones runs the answers to milestone questions; nil refuses them.
	milestones MilestoneAnswerer
	// guardPaths returns a project's quality.guard_paths (nil: none); laneCheck checks a lane (nil refuses all, CH-66).
	guardPaths func(project string) []string
	laneCheck  LaneCheck
	// batchStep runs after each op of a queue batch, inside its transaction; a test seam, nil in production.
	batchStep func(i int)
	// onEnded runs after a cancel with the task's project; nil does nothing.
	onEnded func(ctx context.Context, project string)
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

// SetDeliverer sets the channel that hands answers to workers; call it before serving.
func (s *Service) SetDeliverer(d Deliverer) { s.deliver = d }

// Dialog is a dialog read from a worker's pane: its text and the options it numbers.
type Dialog struct {
	TaskID  model.TaskID
	RunID   model.RunID
	Text    string
	Options []string
}

// AskDialog asks a worker's dialog once per run and supersedes the run's other open dialogs (see SCENARIOS AW-9).
func (s *Service) AskDialog(ctx context.Context, d Dialog) (string, error) {
	text := strings.TrimSpace(d.Text)
	if text == "" {
		text = unreadableDialog
	}
	opts := make([]model.Option, 0, len(d.Options))
	for _, o := range d.Options {
		opts = append(opts, model.Option{Label: o, FreeText: slices.Contains(model.FreeTextLabels, o)})
	}
	q := model.OwnerQuestion{TaskID: d.TaskID, RunID: d.RunID, Kind: model.QuestionDialog, Question: text,
		Options: opts}
	id, err := s.askOnce(ctx, q, SupersededAnswer)
	if err != nil {
		return "", fmt.Errorf("owner: ask the dialog of task %q: %w", d.TaskID, err)
	}
	return id, nil
}

// askOnce returns the run's open question of q's kind that equals q, or closes the others with superseded and
// asks q, with a note.
func (s *Service) askOnce(ctx context.Context, q model.OwnerQuestion, superseded string) (string, error) {
	var id, project string
	asked := false
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var open []model.OwnerQuestion
		if q.RunID != "" {
			if err := requireLiveRun(ctx, tx, q.RunID); err != nil {
				return err
			}
			var err error
			if open, err = tx.OpenRunQuestions(ctx, q.RunID); err != nil {
				return err
			}
		}
		for _, o := range open {
			if o.Kind != q.Kind {
				continue
			}
			if sameQuestion(o, q) {
				id = o.ID
				return nil
			}
			if err := tx.AnswerQuestion(ctx, o.ID, superseded, model.AnsweredByFanin); err != nil {
				return err
			}
		}
		var err error
		id, project, err = ask(ctx, tx, q)
		asked = err == nil
		return err
	})
	if err != nil {
		return "", err
	}
	if asked {
		s.notifyQuestion(ctx, project, id, q)
	}
	return id, nil
}

// sameQuestion reports whether open asks what q asks.
func sameQuestion(open, q model.OwnerQuestion) bool {
	return open.Question == q.Question && slices.Equal(open.Options, q.Options) && open.AllowText == q.AllowText &&
		open.Recommended == q.Recommended && slices.Equal(open.WidenPaths, q.WidenPaths)
}

// WaitAnswer blocks until question id is closed and returns it; a canceled ctx leaves it open (see SCENARIOS AW-24).
func (s *Service) WaitAnswer(ctx context.Context, id string) (model.OwnerQuestion, error) {
	for {
		changed := s.store.Changed()
		q, err := s.store.Question(ctx, id)
		if err != nil {
			return model.OwnerQuestion{}, fmt.Errorf("owner: wait for the answer to question %q: %w", id, err)
		}
		if !q.AnsweredAt.IsZero() {
			return q, nil
		}
		select {
		case <-ctx.Done():
			return model.OwnerQuestion{}, fmt.Errorf("owner: wait for the answer to question %q: %w", id,
				context.Cause(ctx))
		case <-changed:
		}
	}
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
		cur, err := tx.Run(ctx, run)
		if err != nil {
			return err
		}
		if cur.Result != nil && cur.Result.Kind == model.ResultBlocked {
			open = slices.DeleteFunc(open, func(q model.OwnerQuestion) bool { return q.Kind == model.QuestionScope })
		}
		for _, q := range open {
			if err := tx.AnswerQuestion(ctx, q.ID, AnsweredInPaneAnswer, model.AnsweredByPane); err != nil {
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
	return s.AnswerText(ctx, task, raw, "", ref)
}

// AnswerText is Answer with text for a dialog's free-text option: raw picks the option (empty: the first free-text
// one) and text is typed into it (see SCENARIOS OA-21).
func (s *Service) AnswerText(ctx context.Context, task model.TaskID, raw, text string, ref Ref) (Delivery, error) {
	return s.AnswerNote(ctx, task, raw, text, nil, ref)
}

// AnswerNote is AnswerText that also hands note, if set, to the task's next run; it is refused where the answer
// leaves no next run, and then records nothing (SCENARIOS OA-101, OA-102).
func (s *Service) AnswerNote(ctx context.Context, task model.TaskID, raw, text string, note *string, ref Ref) (Delivery, error) {
	hand, err := cleanNote(note)
	if err != nil {
		return Delivery{}, err
	}
	s.answering.Lock()
	defer s.answering.Unlock()
	if err := s.checkRef(ctx, task, ref); err != nil {
		return Delivery{}, err
	}
	q, err := s.answeredQuestion(ctx, task, ref)
	if err != nil {
		return Delivery{}, err
	}
	seen, err := s.store.Task(ctx, task)
	if err != nil {
		return Delivery{}, fmt.Errorf("owner: answer task %q: %w", task, err)
	}
	d, err := ParseText(q, raw, text)
	if err != nil {
		return Delivery{}, err
	}
	if note, done, err := s.answerKind(ctx, q, d, hand); done {
		d.Note = note
		return d, err
	}
	if hand != "" && q.RunID != "" {
		return Delivery{}, fmt.Errorf("%w: question %q of task %q belongs to a live run, which an answer does not replace; nothing was recorded",
			ErrNoNextRun, q.ID, task)
	}
	if err := s.deliver.Deliver(ctx, d); err != nil {
		return Delivery{}, fmt.Errorf("%w: question %q of task %q: %w; nothing was recorded, answer again",
			ErrDelivery, q.ID, task, err)
	}
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return s.recordAnswer(ctx, tx, q, d, seen.Revision, hand)
	})
	if err != nil {
		s.log.ErrorContext(ctx, "owner: answer delivered but not recorded", "task_id", task, "run_id", q.RunID,
			"project", q.Project, "err", err)
		return Delivery{}, fmt.Errorf("owner: record the answer to question %q: %w", q.ID, err)
	}
	return d, nil
}

// recordAnswer records answer d of q in tx, widens the scope on its request and queues the task once no question is
// open; a note then goes to its next run, and a note with questions left open is refused.
func (s *Service) recordAnswer(ctx context.Context, tx *store.Tx, q model.OwnerQuestion, d Delivery, rev int64, hand string) error {
	task := q.TaskID
	if err := tx.AnswerQuestion(ctx, q.ID, d.Recorded(), model.AnsweredByOwner); err != nil {
		return err
	}
	if q.Kind == model.QuestionScope && d.Text == model.ScopeWiden {
		var err error
		if rev, err = s.widenAt(ctx, tx, task, q, rev); err != nil {
			return err
		}
	}
	open, err := tx.OpenTaskQuestions(ctx, task)
	if err != nil {
		return err
	}
	if len(open) > 0 {
		if hand != "" {
			return fmt.Errorf("%w: task %q has %d more open questions; answer them first", ErrNoNextRun, task, len(open))
		}
		return nil
	}
	err = resumeTaskAt(ctx, tx, q, rev)
	if err == nil && hand != "" {
		err = appendNote(ctx, tx, task, hand)
	}
	if errors.Is(err, store.ErrStaleRevision) {
		s.log.WarnContext(ctx, "owner: task moved on during the answer; left as it is", "task_id", task,
			"run_id", q.RunID, "project", q.Project, "err", err)
		return nil
	}
	return err
}

// answerKind applies an answer that its question's kind handles itself: a stuck, parked or milestone question, a
// gated question's Go (MG-34) or a mockup's approve or reject. done is false for any other answer.
func (s *Service) answerKind(ctx context.Context, q model.OwnerQuestion, d Delivery, hand string) (note string, done bool, err error) {
	if q.Kind != model.QuestionStuck && hand != "" && s.ownKind(q, d) {
		return "", true, fmt.Errorf("%w: a %s question of task %q does not queue it for a fresh run; nothing was recorded",
			ErrNoNextRun, q.Kind, q.TaskID)
	}
	switch {
	case q.Kind == model.QuestionStuck:
		note, err = s.answerStuck(ctx, q, d, false, hand)
	case q.Kind == model.QuestionParked:
		note, err = s.answerParked(ctx, q, d)
	case q.Kind == model.QuestionMilestone && s.milestones == nil:
		err = fmt.Errorf("%w: milestone question %q of task %q; fanind runs without milestones, nothing was recorded",
			ErrDelivery, q.ID, q.TaskID)
	case q.Kind == model.QuestionMilestone:
		note, err = s.milestones.AnswerMilestone(ctx, q, d)
	case q.Kind == model.QuestionGated && d.Text == model.GatedGo:
		err = s.answerGatedGo(ctx, q, d)
	case q.Kind == model.QuestionMockup && (d.Text == MockupApprove || d.Text == MockupReject):
		note, err = s.answerMockup(ctx, q, d)
	default:
		return "", false, nil
	}
	return note, true, err
}

// ownKind reports whether answerKind handles answer d of q itself rather than the generic path.
func (s *Service) ownKind(q model.OwnerQuestion, d Delivery) bool {
	switch q.Kind {
	case model.QuestionParked, model.QuestionMilestone:
		return true
	case model.QuestionGated:
		return d.Text == model.GatedGo
	case model.QuestionMockup:
		return d.Text == MockupApprove || d.Text == MockupReject
	}
	return false
}

// resumeTask moves a needs_owner task on once its question is answered: back to its run, else to the queue.
func resumeTask(ctx context.Context, tx *store.Tx, q model.OwnerQuestion) error {
	task, err := tx.Task(ctx, q.TaskID)
	if err != nil {
		return err
	}
	return resumeTaskAt(ctx, tx, q, task.Revision)
}
