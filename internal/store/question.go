package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

const questionColumns = `id, task_id, run_id, project, kind, allow_text, question, options, recommended, answer,
	asked_at, answered_at, task_revision, answered_by, widen_paths, cause, head`

// RunEndedAnswer starts the answer that closes a tool question whose run ended (see SCENARIOS AW-27).
const RunEndedAnswer = "worker ended: "

// AskQuestion stores a validated owner question, with a new ID when q.ID is empty and kind transcript when q.Kind
// is empty, at the task's current revision, and appends question_asked.
func (t *Tx) AskQuestion(ctx context.Context, q model.OwnerQuestion) (string, error) {
	if q.Kind == "" {
		q.Kind = model.QuestionTranscript
	}
	if err := q.Validate(); err != nil {
		return "", fmt.Errorf("store: question of task %q: %w", q.TaskID, err)
	}
	task, err := readTask(ctx, t.tx, q.TaskID)
	if err != nil {
		return "", err
	}
	if q.ID == "" {
		q.ID = rand.Text()
	}
	opts, err := json.Marshal(q.Options)
	if err != nil {
		return "", fmt.Errorf("store: encode options of question %q: %w", q.ID, err)
	}
	widen, err := json.Marshal(nonNil(q.WidenPaths))
	if err != nil {
		return "", fmt.Errorf("store: encode widen paths of question %q: %w", q.ID, err)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO owner_questions (`+questionColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, 0, ?, '', ?, ?, ?)`, q.ID, string(q.TaskID), string(q.RunID), task.Project,
		string(q.Kind), boolToDB(q.AllowText), q.Question, string(opts), q.Recommended, toDB(t.now),
		task.Revision, string(widen), string(q.Cause), q.Head); err != nil {
		return "", fmt.Errorf("store: ask question %q of task %q: %w", q.ID, q.TaskID, err)
	}
	attrs := model.Attrs{model.AttrKind: string(q.Kind.Class()), model.AttrQuestion: q.ID,
		model.AttrTaskRevision: strconv.FormatInt(task.Revision, 10)}
	if q.Arbiter {
		attrs[model.AttrArbiter] = model.AttrTrue
	}
	if t.stopClass != nil {
		attrs[model.AttrClass] = string(t.stopClass(q, task))
	}
	_, err = t.AppendEvent(ctx, model.Event{
		Type: model.EventQuestionAsked, Project: task.Project, TaskID: q.TaskID, RunID: q.RunID, Detail: q.Question,
		Attrs: attrs,
	})
	return q.ID, err
}

// SetQuestionText replaces the text of the open question id; an answered or unknown question is ErrNotFound.
func (t *Tx) SetQuestionText(ctx context.Context, id, text string) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE owner_questions SET question = ? WHERE id = ? AND answered_at = 0`, text, id)
	if err != nil {
		return fmt.Errorf("store: set the text of question %q: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return notFound(sql.ErrNoRows, "open question", id)
	}
	return nil
}

// AnswerQuestion records an answer and its answerer and logs question_answered (see SCENARIOS OA-2, UI-10).
func (t *Tx) AnswerQuestion(ctx context.Context, id, answer string, by model.AnsweredBy) error {
	if strings.TrimSpace(answer) == "" {
		return fmt.Errorf("%w: empty answer to question %q; pick an option or give a text", ErrInvalid, id)
	}
	if !by.Valid() {
		return fmt.Errorf("%w: answerer %q of question %q; use %q, %q or %q", ErrInvalid, by, id,
			model.AnsweredByOwner, model.AnsweredByPane, model.AnsweredByFanin)
	}
	q, err := scanQuestion(t.tx.QueryRowContext(ctx,
		`SELECT `+questionColumns+` FROM owner_questions WHERE id = ? AND answered_at = 0`, id))
	if err != nil {
		return notFound(err, "open question", id)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE owner_questions SET answer = ?, answered_at = ?, answered_by = ? WHERE id = ?`,
		answer, toDB(t.now), string(by), id); err != nil {
		return fmt.Errorf("store: answer question %q: %w", id, err)
	}
	to := string(q.RunID)
	if to == "" {
		to = string(q.TaskID)
	}
	agrees := answersRecommendation(q, answer)
	attrs := model.Attrs{model.AttrKind: string(q.Kind.Class()), model.AttrAnsweredBy: string(by.Answerer()),
		model.AttrCause: string(q.Kind), model.AttrQuestion: id}
	if a, ok := answerAttr(q, answer, by); ok {
		attrs[model.AttrAnswer] = a
	}
	class, err := t.askedClass(ctx, q.TaskID, id)
	if err != nil {
		return err
	}
	if class != "" {
		attrs[model.AttrClass] = class
	}
	rule, err := t.refusedRule(ctx, q)
	if err != nil {
		return err
	}
	if rule != "" {
		attrs[model.AttrRule] = rule
	}
	if by == model.AnsweredByOwner {
		arbiter, err := t.AskedFromArbiter(ctx, id)
		if err != nil {
			return err
		}
		if arbiter {
			attrs[model.AttrArbiterAgreed] = strconv.FormatBool(agrees)
		}
	}
	if _, err = t.AppendEvent(ctx, model.Event{
		Type: model.EventQuestionAnswered, Project: q.Project, TaskID: q.TaskID, RunID: q.RunID,
		Detail: fmt.Sprintf("owner answer for %s: %s", to, answer), Attrs: attrs,
	}); err != nil || by != model.AnsweredByOwner || agrees {
		return err
	}
	_, err = t.AppendEvent(ctx, model.Event{
		Type: model.EventOwnerIntervened, Project: q.Project, TaskID: q.TaskID, RunID: q.RunID,
		Attrs: model.Attrs{model.AttrKind: model.InterventionAnswerOffRecommendation},
	})
	return err
}

// refusedRule is the rule of the newest auto_refused event of scope question q; empty means fanind refused none
// (SCENARIOS SC-46).
func (t *Tx) refusedRule(ctx context.Context, q model.OwnerQuestion) (string, error) {
	if q.Kind != model.QuestionScope {
		return "", nil
	}
	var rule string
	err := t.tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(attrs, '$.rule'), '') FROM events e
		WHERE e.task_id = ? AND e.type_id = `+typeID+`
		AND CASE WHEN json_valid(attrs) THEN json_extract(attrs, '$.question') = ? END ORDER BY e.seq DESC LIMIT 1`,
		string(q.TaskID), string(model.EventAutoRefused), q.ID).Scan(&rule)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: read the rule that refused question %q: %w", q.ID, err)
	}
	return rule, nil
}

// AskedFromArbiter reports whether the question_asked event of question id carries the arbiter attr.
func (t *Tx) AskedFromArbiter(ctx context.Context, id string) (bool, error) {
	var n int
	err := t.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM events e WHERE e.type_id = `+typeID+`
		AND CASE WHEN json_valid(attrs) THEN json_extract(attrs, '$.question') = ? AND json_extract(attrs, '$.arbiter') = ? END`,
		string(model.EventQuestionAsked), id, model.AttrTrue).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("store: read whether question %q came from an arbiter ruling: %w", id, err)
	}
	return n > 0, nil
}

// answerAttr is the answer attr of answer to q: the chosen option's slug, or text for the owner's free text; a
// close that names no option has none (SCENARIOS EA-16).
func answerAttr(q model.OwnerQuestion, answer string, by model.AnsweredBy) (string, bool) {
	for _, o := range q.Options {
		if picks(answer, o.Label) {
			return model.AnswerSlug(o.Label), true
		}
	}
	return model.AnswerText, by == model.AnsweredByOwner
}

// picks reports whether answer is label, with or without typed text.
func picks(answer, label string) bool {
	return answer == label || strings.HasPrefix(answer, label+": ")
}

// answersRecommendation reports whether answer is the recommended option's label, with or without typed text.
func answersRecommendation(q model.OwnerQuestion, answer string) bool {
	if q.Recommended < 0 || q.Recommended >= len(q.Options) {
		return false
	}
	return picks(answer, q.Options[q.Recommended].Label)
}

// CloseTaskQuestions answers every open question of a task of kind with answer, oldest first, as fanin's own
// close; a task without one is left alone. Each close appends question_answered.
func (t *Tx) CloseTaskQuestions(ctx context.Context, task model.TaskID, kind model.QuestionKind, answer string) error {
	rows, err := t.tx.QueryContext(ctx, `SELECT id FROM owner_questions
		WHERE task_id = ? AND kind = ? AND answered_at = 0 ORDER BY asked_at, rowid`, string(task), string(kind))
	if err != nil {
		return fmt.Errorf("store: read the open %s questions of task %q: %w", kind, task, err)
	}
	ids, err := scanAll(rows, func(sc scanner) (string, error) {
		var id string
		err := sc.Scan(&id)
		return id, err
	})
	if err != nil {
		return fmt.Errorf("store: read the open %s questions of task %q: %w", kind, task, err)
	}
	for _, id := range ids {
		if err := t.AnswerQuestion(ctx, id, answer, model.AnsweredByFanin); err != nil {
			return err
		}
	}
	return nil
}

func scanQuestion(sc scanner) (model.OwnerQuestion, error) {
	var (
		q                               model.OwnerQuestion
		task, run, opt, kind, by, widen string
		text, asked, ans                int64
		cause                           string
	)
	if err := sc.Scan(&q.ID, &task, &run, &q.Project, &kind, &text, &q.Question, &opt, &q.Recommended, &q.Answer,
		&asked, &ans, &q.TaskRevision, &by, &widen, &cause, &q.Head); err != nil {
		return model.OwnerQuestion{}, err
	}
	var err error
	if q.Kind, err = model.ParseQuestionKind(kind); err != nil {
		return model.OwnerQuestion{}, corrupt("question", q.ID, err)
	}
	q.AllowText, q.AnsweredBy = text != 0, model.AnsweredBy(by)
	if q.Cause, err = model.ParseStopCause(cause); err != nil {
		return model.OwnerQuestion{}, corrupt("question", q.ID, err)
	}
	if err := json.Unmarshal([]byte(opt), &q.Options); err != nil {
		return model.OwnerQuestion{}, corrupt("question", q.ID, err)
	}
	if err := json.Unmarshal([]byte(widen), &q.WidenPaths); err != nil {
		return model.OwnerQuestion{}, corrupt("question", q.ID, err)
	}
	if len(q.WidenPaths) == 0 {
		q.WidenPaths = nil
	}
	q.TaskID, q.RunID, q.AskedAt, q.AnsweredAt = model.TaskID(task), model.RunID(run), fromDB(asked), fromDB(ans)
	return q, nil
}

// Question reads one owner question; a missing one is ErrNotFound.
func (s *Store) Question(ctx context.Context, id string) (model.OwnerQuestion, error) {
	q, err := scanQuestion(s.db.QueryRowContext(ctx, `SELECT `+questionColumns+` FROM owner_questions WHERE id = ?`,
		id))
	if err != nil {
		return model.OwnerQuestion{}, notFound(err, "question", id)
	}
	return q, nil
}

// openTaskQuestion selects the newest open question of a task.
const openTaskQuestion = `SELECT ` + questionColumns + ` FROM owner_questions
	WHERE task_id = ? AND answered_at = 0 ORDER BY asked_at DESC, rowid DESC LIMIT 1`

// OpenTaskQuestion reads the newest open question of a task; none is ErrNotFound.
func (s *Store) OpenTaskQuestion(ctx context.Context, task model.TaskID) (model.OwnerQuestion, error) {
	q, err := scanQuestion(s.db.QueryRowContext(ctx, openTaskQuestion, string(task)))
	if err != nil {
		return model.OwnerQuestion{}, notFound(err, "open question of task", string(task))
	}
	return q, nil
}

// OpenTaskQuestion reads the newest open question of a task inside the transaction; none is ErrNotFound.
func (t *Tx) OpenTaskQuestion(ctx context.Context, task model.TaskID) (model.OwnerQuestion, error) {
	q, err := scanQuestion(t.tx.QueryRowContext(ctx, openTaskQuestion, string(task)))
	if err != nil {
		return model.OwnerQuestion{}, notFound(err, "open question of task", string(task))
	}
	return q, nil
}

// LastAnsweredQuestion reads the newest answered question of a task inside the transaction; none is ErrNotFound.
func (t *Tx) LastAnsweredQuestion(ctx context.Context, task model.TaskID) (model.OwnerQuestion, error) {
	q, err := scanQuestion(t.tx.QueryRowContext(ctx, `SELECT `+questionColumns+` FROM owner_questions
		WHERE task_id = ? AND answered_at != 0 ORDER BY answered_at DESC, rowid DESC LIMIT 1`, string(task)))
	if err != nil {
		return model.OwnerQuestion{}, notFound(err, "answered question of task", string(task))
	}
	return q, nil
}

// closeRunToolQuestions closes the open tool questions of a run that ended in state (see SCENARIOS AW-27).
func (t *Tx) closeRunToolQuestions(ctx context.Context, run model.RunID, state model.RunState) error {
	open, err := t.OpenRunQuestions(ctx, run)
	if err != nil {
		return err
	}
	for _, q := range open {
		if !q.Kind.AnswerInResult() {
			continue
		}
		if err := t.AnswerQuestion(ctx, q.ID, fmt.Sprintf("%srun %s is %s", RunEndedAnswer, run, state),
			model.AnsweredByFanin); err != nil {
			return err
		}
	}
	return nil
}

// OpenRunQuestions returns the unanswered questions of a run inside the transaction, oldest first.
func (t *Tx) OpenRunQuestions(ctx context.Context, run model.RunID) ([]model.OwnerQuestion, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+questionColumns+` FROM owner_questions
		WHERE run_id = ? AND answered_at = 0 ORDER BY asked_at, rowid`, string(run))
	if err != nil {
		return nil, fmt.Errorf("store: read open questions of run %q: %w", run, err)
	}
	return scanAll(rows, scanQuestion)
}

// OpenTaskQuestions returns the unanswered questions of a task inside the transaction, oldest first.
func (t *Tx) OpenTaskQuestions(ctx context.Context, task model.TaskID) ([]model.OwnerQuestion, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+questionColumns+` FROM owner_questions
		WHERE task_id = ? AND answered_at = 0 ORDER BY asked_at, rowid`, string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read open questions of task %q: %w", task, err)
	}
	return scanAll(rows, scanQuestion)
}

// OpenTaskQuestions returns the unanswered questions of a task, oldest first.
func (s *Store) OpenTaskQuestions(ctx context.Context, task model.TaskID) ([]model.OwnerQuestion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+questionColumns+` FROM owner_questions
		WHERE task_id = ? AND answered_at = 0 ORDER BY asked_at, rowid`, string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read open questions of task %q: %w", task, err)
	}
	return scanAll(rows, scanQuestion)
}

// OpenQuestions returns every unanswered owner question, oldest first.
func (s *Store) OpenQuestions(ctx context.Context) ([]model.OwnerQuestion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+questionColumns+` FROM owner_questions WHERE answered_at = 0
		ORDER BY asked_at, rowid`)
	if err != nil {
		return nil, fmt.Errorf("store: read open questions: %w", err)
	}
	return scanAll(rows, scanQuestion)
}

// TaskQuestions returns every owner question of a task, open or answered, oldest first (SCENARIOS UI-10).
func (s *Store) TaskQuestions(ctx context.Context, task model.TaskID) ([]model.OwnerQuestion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+questionColumns+` FROM owner_questions WHERE task_id = ?
		ORDER BY asked_at, rowid`, string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read questions of task %q: %w", task, err)
	}
	return scanAll(rows, scanQuestion)
}

// ProjectQuestions returns every owner question of a project, open or answered, oldest first.
func (s *Store) ProjectQuestions(ctx context.Context, project string) ([]model.OwnerQuestion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+questionColumns+` FROM owner_questions WHERE project = ?
		ORDER BY asked_at, rowid`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read questions of project %q: %w", project, err)
	}
	return scanAll(rows, scanQuestion)
}
