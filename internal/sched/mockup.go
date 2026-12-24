package sched

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// mockupExt ends the path of a self-contained mockup (SCENARIOS MG-13).
const mockupExt = ".html"

// mockupOf names the mockup a PR run delivers: the first .html path in its result text, else its first html
// attachment, else the PR of a task marked design; "" when the run has no mockup.
func (s *Scheduler) mockupOf(ctx context.Context, task model.Task, run model.Run, pr int) (string, []model.TaskAttachment, error) {
	atts, err := s.runAttachments(ctx, run)
	if err != nil {
		return "", nil, err
	}
	if run.Result != nil {
		for _, f := range strings.Fields(run.Result.Text) {
			if f = strings.Trim(f, `.,;:()"'`+"`"); strings.HasSuffix(f, mockupExt) {
				return f, atts, nil
			}
		}
	}
	for _, a := range atts {
		if model.IsHTML(a.Name) {
			return a.Name, atts, nil
		}
	}
	if slices.Contains(task.Labels, MockupLabel) {
		return "#" + strconv.Itoa(pr), atts, nil
	}
	return "", atts, nil
}

// mockupGate asks the owner to approve the run's mockup unless they already did; asked says the question is open.
func (s *Scheduler) mockupGate(ctx context.Context, p config.Project, task model.Task, run model.Run, pr int) (bool, error) {
	mockup, atts, err := s.mockupOf(ctx, task, run, pr)
	if err != nil || mockup == "" {
		return false, err
	}
	approved, err := s.mockupApproved(ctx, run)
	if err != nil || approved {
		return false, err
	}
	return true, s.askMockup(ctx, p, run, mockup, atts)
}

// runAttachments returns the attachments the run reported.
func (s *Scheduler) runAttachments(ctx context.Context, run model.Run) ([]model.TaskAttachment, error) {
	all, err := s.d.Store.TaskAttachments(ctx, run.TaskID)
	if err != nil {
		return nil, fmt.Errorf("sched: read the attachments of %s: %w", run.TaskID, err)
	}
	return slices.DeleteFunc(all, func(a model.TaskAttachment) bool { return a.RunID != run.ID }), nil
}

// mockupApproved reports whether the owner approved a mockup of run.
func (s *Scheduler) mockupApproved(ctx context.Context, run model.Run) (bool, error) {
	qs, err := s.d.Store.TaskQuestions(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the questions of %s: %w", run.TaskID, err)
	}
	return slices.ContainsFunc(qs, func(q model.OwnerQuestion) bool {
		return q.Kind == model.QuestionMockup && q.RunID == run.ID && q.Answer == owner.MockupApprove
	}), nil
}

// askMockup moves a green mockup PR's task to needs_owner with the approval question; nothing merges until the
// owner approves (SCENARIOS MG-13).
func (s *Scheduler) askMockup(ctx context.Context, p config.Project, run model.Run, mockup string,
	atts []model.TaskAttachment) error {
	text := "approve mockup " + mockup + "?"
	for _, a := range atts {
		text += " " + model.AttachmentPath(run.TaskID, a.Name)
	}
	if s.d.Owner == nil {
		return s.askOwner(ctx, p, run, model.StopApproval, text)
	}
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return err
	}
	q := model.OwnerQuestion{ID: rand.Text(), TaskID: run.TaskID, RunID: run.ID, Project: p.Name,
		Kind: model.QuestionMockup, Cause: model.StopApproval, Question: p.Name + " " + string(run.TaskID) + ": " + text,
		Options: []model.Option{
			{Label: owner.MockupApprove, Description: "merge the PR and let dependent tasks start"},
			{Label: owner.MockupChanges, Description: "send the worker your text and take its next result", FreeText: true},
			{Label: owner.MockupReject, Description: "cancel the task, merge nothing"},
		}}
	_, err = s.d.Owner.AskWith(ctx, q, func(ctx context.Context, tx *store.Tx) error { return disarm(ctx, tx, timers) })
	if err != nil {
		return fmt.Errorf("sched: ask the owner to approve mockup %s of task %s: %w", mockup, run.TaskID, err)
	}
	return nil
}
