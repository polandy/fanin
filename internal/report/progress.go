package report

import (
	"context"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Progress appends a progress event with text cut to one line of model.FieldCap characters.
func (s *Service) Progress(ctx context.Context, id model.RunID, token, text string) error {
	return s.ProgressAttrs(ctx, id, token, text, nil)
}

// ProgressAttrs is Progress whose event carries attrs, such as the verify step.
func (s *Service) ProgressAttrs(ctx context.Context, id model.RunID, token, text string, attrs model.Attrs) error {
	return s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, project, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		detail := model.CapField(text)
		if detail == "" {
			detail = heartbeatDetail
		}
		_, err = tx.AppendEvent(ctx, model.Event{
			Type: model.EventProgress, Project: project, TaskID: run.TaskID, RunID: id, Detail: detail, Attrs: attrs,
		})
		return err
	})
}
