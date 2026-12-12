package report

import (
	"context"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Progress appends a progress event with text cut to one line of model.FieldCap characters; without text it is a
// heartbeat (SCENARIOS OB-15).
func (s *Service) Progress(ctx context.Context, id model.RunID, token, text string) error {
	return s.ProgressAttrs(ctx, id, token, text, nil)
}

// ProgressAttrs is Progress with typed attrs on the event, such as the verify step or outcome (SCENARIOS EA-13).
func (s *Service) ProgressAttrs(ctx context.Context, id model.RunID, token, text string, attrs model.Attrs) error {
	detail := model.CapField(text)
	if detail == "" {
		return s.heartbeat(ctx, id, token, model.TelemetryHeartbeat, heartbeatDetail)
	}
	return s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, project, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{
			Type: model.EventProgress, Project: project, TaskID: run.TaskID, RunID: id, Detail: detail,
			Attrs: attrs,
		})
		return err
	})
}
