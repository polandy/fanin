package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtail"
	"github.com/polandy/fanin/internal/store"
)

// MaxTailBytes caps the tail of each run in a task read; the newest part is kept (SCENARIOS UI-10).
const MaxTailBytes = 16 << 10

// MaxTaskIDBytes is the longest task id a task read accepts.
const MaxTaskIDBytes = 256

func init() { RegisterBuiltin(registerTaskRead) }

func registerTaskRead(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/tasks/{id}", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if msg := checkTaskID(id); msg != "" {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
				return
			}
			d, err := buildTaskDetail(r.Context(), s, model.TaskID(id))
			if errors.Is(err, store.ErrNotFound) && s.cfg.Archive != nil {
				d, err = s.archivedDetail(r.Context(), model.TaskID(id))
			}
			switch {
			case errors.Is(err, store.ErrNotFound):
				WriteError(w, http.StatusNotFound, wire.CodeNotFound,
					fmt.Sprintf("no task %q; GET /api/v1/tasks lists the open ones", id))
			case err != nil:
				s.Logger().ErrorContext(r.Context(), "api: task read", "task_id", id, "err", err)
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"the store could not be read: "+err.Error())
			default:
				WriteJSON(w, http.StatusOK, d)
			}
		})
	}})
}

// checkTaskID returns what is wrong with id, "" for a well-formed one.
func checkTaskID(id string) string {
	switch {
	case id == "":
		return "the task id is empty; name a task: GET /api/v1/tasks/<id>"
	case len(id) > MaxTaskIDBytes:
		return fmt.Sprintf("the task id is %d bytes, over %d; no task has such an id", len(id), MaxTaskIDBytes)
	case !utf8.ValidString(id):
		return fmt.Sprintf("the task id %q is no valid UTF-8; send the id as fanin printed it", id)
	case strings.ContainsFunc(id, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }):
		return fmt.Sprintf("the task id %q holds whitespace or a control character; send the id as fanin printed it", id)
	}
	return ""
}

// buildTaskDetail reads task id with its runs, questions, verdicts and newest events; a task the store lacks is store.ErrNotFound.
func buildTaskDetail(ctx context.Context, s *Server, id model.TaskID) (wire.TaskDetail, error) {
	src := s.Source()
	t, err := src.Task(ctx, id)
	if err != nil {
		return wire.TaskDetail{}, fmt.Errorf("read task %q: %w", id, err)
	}
	runs, err := src.Runs(ctx, id)
	if err != nil {
		return wire.TaskDetail{}, fmt.Errorf("read runs of task %q: %w", id, err)
	}
	nudges, err := src.NudgeCounts(ctx, id)
	if err != nil {
		return wire.TaskDetail{}, fmt.Errorf("count the nudges of task %q: %w", id, err)
	}
	questions, err := src.TaskQuestions(ctx, id)
	if err != nil {
		return wire.TaskDetail{}, fmt.Errorf("read questions of task %q: %w", id, err)
	}
	events, err := src.LastTaskEvents(ctx, id, wire.DetailEvents+1)
	if err != nil {
		return wire.TaskDetail{}, fmt.Errorf("read events of task %q: %w", id, err)
	}
	truncated := len(events) > wire.DetailEvents
	if truncated {
		events = events[1:]
	}
	mark, _, err := src.PrunedEvents(ctx, id)
	if err != nil {
		return wire.TaskDetail{}, fmt.Errorf("read the prune mark of task %q: %w", id, err)
	}
	verdicts, err := src.TaskEventsOfType(ctx, id, model.EventGateVerdict)
	if err != nil {
		return wire.TaskDetail{}, fmt.Errorf("read the gate verdicts of task %q: %w", id, err)
	}
	edits, err := src.TaskEdits(ctx, id)
	if err != nil {
		return wire.TaskDetail{}, fmt.Errorf("read the edits of task %q: %w", id, err)
	}
	d := wire.TaskDetail{Task: taskDTO(t), Runs: make([]wire.Run, 0, len(runs)),
		Questions: make([]wire.Question, 0, len(questions)), Verdicts: make([]wire.Event, 0, len(verdicts)),
		Events: make([]wire.Event, 0, len(events)), Edits: make([]wire.TaskEdit, 0, len(edits)),
		EventsTruncated: truncated, EventsPruned: mark.Events}
	d.Task.Editable = model.EditableState(t.State) && len(runs) == 0
	for _, e := range edits {
		d.Edits = append(d.Edits, editDTO(e))
	}
	d.Task.Title = wholeTitle(d.Task.Title, t.Prompt)
	s.resolveAfter(ctx, t, &d.Task)
	if _, err := s.withVerdict(ctx, t, &d.Task); err != nil {
		return wire.TaskDetail{}, err
	}
	s.withForgeLinks(ctx, t, verdicts, &d.Task)
	s.withTaskPR(ctx, t, &d.Task)
	if err := s.withFixOrigin(ctx, t, &d.Task); err != nil {
		return wire.TaskDetail{}, err
	}
	if _, err := src.TaskFile(ctx, id); err == nil {
		d.Task.ResultURL = model.ResultPath(id)
	} else if !errors.Is(err, store.ErrNotFound) {
		return wire.TaskDetail{}, fmt.Errorf("read the result file of task %q: %w", id, err)
	}
	if d.Task.Attachments, err = attachmentsOf(ctx, src, id); err != nil {
		return wire.TaskDetail{}, err
	}
	for _, run := range runs {
		dto := runDTO(run, t, s.cfg.Kinds)
		dto.Nudges = nudges[run.ID]
		dto.Tail, dto.TailTruncated = capTail(s.runTail(ctx, run))
		p, ok, err := src.RunProgress(ctx, run.ID)
		if err != nil {
			return wire.TaskDetail{}, fmt.Errorf("read the progress record of run %q: %w", run.ID, err)
		}
		if ok {
			dto.Progress = progressDTO(p)
		}
		d.Runs = append(d.Runs, dto)
	}
	for _, q := range questions {
		dto := questionDTO(q)
		dto.Answer, dto.AnsweredAt, dto.AnsweredBy = q.Answer, q.AnsweredAt, string(q.AnsweredBy)
		d.Questions = append(d.Questions, dto)
	}
	d.Task.Links, _ = linksOf(d.Task, d.Task.Attachments, slices.ContainsFunc(d.Questions, openMockup))
	if slices.ContainsFunc(d.Questions, openQuestion) {
		linked, err := s.prTasks(ctx, []model.Task{t})
		if err != nil {
			return wire.TaskDetail{}, err
		}
		if err := s.linkQuestions(ctx, d.Questions, linked); err != nil {
			return wire.TaskDetail{}, err
		}
	}
	for _, ev := range events {
		d.Events = append(d.Events, eventDTO(ev))
	}
	if len(events) > 0 {
		d.EventsNextCursor = eventsCursor(events[len(events)-1].Seq)
	}
	for _, ev := range verdicts {
		d.Verdicts = append(d.Verdicts, eventDTO(ev))
	}
	d.Decisions = []wire.Decision{}
	if s.cfg.Decisions != nil {
		ds, err := s.cfg.Decisions.TaskDecisions(ctx, id)
		if err != nil {
			return wire.TaskDetail{}, fmt.Errorf("read the decisions of task %q: %w", id, err)
		}
		for _, dec := range ds {
			d.Decisions = append(d.Decisions, decisionDTO(dec))
		}
		d.DecisionsSummary = decisionsSummary(d.Decisions)
	}
	return d, nil
}

// runTail is the tail file in the run directory of run below RunsDir; without RunsDir, or when the file cannot be
// read, the tail is empty and the rest of the task still answers (SCENARIOS SQ-41).
func (s *Server) runTail(ctx context.Context, run model.Run) string {
	if s.cfg.RunsDir == "" {
		return ""
	}
	tail, err := runtail.Read(runtail.RunDir(s.cfg.RunsDir, run.ID))
	if err != nil {
		s.Logger().WarnContext(ctx, "api: task read: tail unreadable", "task_id", string(run.TaskID),
			"run_id", string(run.ID), "err", err)
	}
	return tail
}

// capTail keeps the newest MaxTailBytes of tail, from a line start when the kept part has one.
func capTail(tail string) (string, bool) {
	if len(tail) <= MaxTailBytes {
		return tail, false
	}
	cut := tail[len(tail)-MaxTailBytes:]
	if i := strings.IndexByte(cut, '\n'); i >= 0 && i+1 < len(cut) {
		return cut[i+1:], true
	}
	for len(cut) > 0 && !utf8.RuneStart(cut[0]) {
		cut = cut[1:]
	}
	return cut, true
}

// wholeTitle is the first line of prompt when intake cut title from it (with or without a trailing intake.TitleEllipsis), else title; the detail never shows a cut title.
func wholeTitle(title, prompt string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	if title == "" {
		return title
	}
	if head := strings.TrimSuffix(title, intake.TitleEllipsis); head != "" && strings.HasPrefix(line, head) {
		return line
	}
	return title
}

// editDTO is the wire form of edit e.
func editDTO(e model.TaskEdit) wire.TaskEdit {
	after := make([]string, 0, len(e.Before.After))
	for _, id := range e.Before.After {
		after = append(after, string(id))
	}
	return wire.TaskEdit{Seq: e.Seq, At: e.At, Actor: e.Actor, Fields: e.Fields, Before: wire.EditText{
		Title: e.Before.Title, Text: e.Before.Prompt, Model: e.Before.Model, Priority: string(e.Before.Priority),
		After: after}}
}

// progressDTO is the wire form of a run's progress record.
func progressDTO(p store.RunProgress) *wire.RunProgress {
	out := &wire.RunProgress{At: p.At, Note: p.Note, VerifyStep: p.VerifyStep, FailedStep: p.FailedStep,
		VerifyOutcome: string(p.VerifyOutcome), Notes: p.Notes, Recent: make([]wire.ProgressNote, 0, len(p.Recent))}
	for _, n := range p.Recent {
		out.Recent = append(out.Recent, wire.ProgressNote{At: n.At, Note: n.Note})
	}
	return out
}
