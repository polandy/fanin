package api

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	labelPullRequest = "Pull request"
	labelResult      = "Result"
	labelMockup      = "Mockup: "
	labelFile        = "File: "
)

// linksOf builds the links of task and of an open question about it; mockupOpen makes the attachments mockups.
func linksOf(task wire.Task, attachments []wire.Attachment, mockupOpen bool) (ofTask, ofQuestion []wire.Link) {
	var pr []wire.Link
	if task.PRURL != "" {
		pr = []wire.Link{{Kind: wire.LinkPullRequest, Label: prLabel(task.PRURL), URL: task.PRURL}}
	}
	ofTask = slices.Clone(pr)
	if task.ResultURL != "" {
		ofTask = append(ofTask, wire.Link{Kind: wire.LinkResult, Label: labelResult, URL: task.ResultURL})
	}
	kind, label := wire.LinkFile, labelFile
	if mockupOpen {
		kind, label = wire.LinkMockup, labelMockup
	}
	for _, a := range attachments {
		l := wire.Link{Kind: kind, Label: label + a.Name, URL: a.URL}
		ofTask = append(ofTask, l)
		if mockupOpen {
			ofQuestion = append(ofQuestion, l)
		}
	}
	return ofTask, append(ofQuestion, pr...)
}

// prLabel names the PR by the number its URL ends in.
func prLabel(url string) string {
	if n, err := strconv.Atoi(path.Base(url)); err == nil {
		return labelPullRequest + " #" + strconv.Itoa(n)
	}
	return labelPullRequest
}

func openQuestion(q wire.Question) bool { return q.State == wire.QuestionOpen }

func openMockup(q wire.Question) bool {
	return openQuestion(q) && q.Kind == string(model.QuestionMockup)
}

// attachmentsOf is the attachments of task id as the API serves them.
func attachmentsOf(ctx context.Context, src Source, id model.TaskID) ([]wire.Attachment, error) {
	atts, err := src.TaskAttachments(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read the attachments of task %q: %w", id, err)
	}
	var out []wire.Attachment
	for _, a := range atts {
		out = append(out, wire.Attachment{Name: a.Name, URL: model.AttachmentPath(id, a.Name)})
	}
	return out, nil
}

// linkQuestions sets the links of every open question in qs; tasks holds their tasks with the PR link.
func (s *Server) linkQuestions(ctx context.Context, qs []wire.Question, tasks []wire.Task) error {
	byID := make(map[string]wire.Task, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	for i, q := range qs {
		if !openQuestion(q) {
			continue
		}
		var atts []wire.Attachment
		if openMockup(q) {
			var err error
			if atts, err = attachmentsOf(ctx, s.Source(), model.TaskID(q.TaskID)); err != nil {
				return err
			}
		}
		_, qs[i].Links = linksOf(byID[q.TaskID], atts, openMockup(q))
	}
	return nil
}

// linkSnapshot links the questions of snap; the task of one may be over and so not among its open tasks.
func (s *Server) linkSnapshot(ctx context.Context, snap *wire.Snapshot) error {
	open := make(map[string]bool, len(snap.Tasks))
	for _, t := range snap.Tasks {
		open[t.ID] = true
	}
	var over []wire.Question
	for _, q := range snap.Questions {
		if !open[q.TaskID] {
			over = append(over, q)
		}
	}
	tasks := snap.Tasks
	if len(over) > 0 {
		read, err := s.questionTasks(ctx, over)
		if err != nil {
			return err
		}
		tasks = slices.Concat(tasks, read)
	}
	return s.linkQuestions(ctx, snap.Questions, tasks)
}

// prTasks is each of tasks with the PR link the snapshot gives it.
func (s *Server) prTasks(ctx context.Context, tasks []model.Task) ([]wire.Task, error) {
	ids := make([]model.TaskID, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	verdicts, err := s.Source().LatestEventsOf(ctx, model.EventGateVerdict, ids)
	if err != nil {
		return nil, fmt.Errorf("read the gate verdicts of %d tasks: %w", len(ids), err)
	}
	starts, err := s.Source().LatestEventsOf(ctx, model.EventGateStarted, ids)
	if err != nil {
		return nil, fmt.Errorf("read the gate starts of %d tasks: %w", len(ids), err)
	}
	out := make([]wire.Task, 0, len(tasks))
	for _, t := range tasks {
		dto := taskDTO(t)
		if ev, ok := verdicts[t.ID]; ok && !s.staleVerdict(ev, starts[t.ID]) {
			s.applyVerdict(ctx, t, &dto, ev, model.Event{})
		}
		s.withTaskPR(ctx, t, &dto)
		out = append(out, dto)
	}
	return out, nil
}

// questionTasks reads the tasks the questions qs are about; a question whose task the store lacks has none.
func (s *Server) questionTasks(ctx context.Context, qs []wire.Question) ([]wire.Task, error) {
	seen := map[string]bool{}
	var tasks []model.Task
	for _, q := range qs {
		if q.TaskID == "" || seen[q.TaskID] {
			continue
		}
		seen[q.TaskID] = true
		t, err := s.Source().Task(ctx, model.TaskID(q.TaskID))
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read task %q: %w", q.TaskID, err)
		}
		tasks = append(tasks, t)
	}
	return s.prTasks(ctx, tasks)
}
