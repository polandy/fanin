package report

import (
	"context"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Progress writes a note with text cut to one line of model.FieldCap characters into the run's progress record;
// without text it is a heartbeat (SCENARIOS OB-15).
func (s *Service) Progress(ctx context.Context, id model.RunID, token, text string) error {
	return s.ProgressAttrs(ctx, id, token, text, nil)
}

// ProgressAttrs is Progress with typed attrs on the note, such as the verify step or outcome (SCENARIOS EA-13).
func (s *Service) ProgressAttrs(ctx context.Context, id model.RunID, token, text string, attrs model.Attrs) error {
	detail := model.CapField(text)
	if detail == "" {
		return s.heartbeat(ctx, id, token, model.TelemetryHeartbeat)
	}
	return s.signOfWork(ctx, id, token, func(ctx context.Context, tx *store.Tx, run model.Run, project string) error {
		return tx.NoteProgress(ctx, run, project, detail, attrs)
	})
}

// signOfWork runs write for run id in a quiet transaction that wakes nothing. For a stalled run it runs write in a
// Transition that also moves the run back to working, whose run_state event is the only one it appends (OB-15).
func (s *Service) signOfWork(ctx context.Context, id model.RunID, token string,
	write func(ctx context.Context, tx *store.Tx, run model.Run, project string) error) error {
	stalled := false
	err := s.st.Quiet(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, project, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		if stalled = run.State == model.RunStalled; stalled {
			return nil
		}
		return write(ctx, tx, run, project)
	})
	if err != nil || !stalled {
		return err
	}
	return s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, project, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		return unstallWith(ctx, tx, run, project, write)
	})
}

// unstallWith runs write and moves run back to working when it is stalled.
func unstallWith(ctx context.Context, tx *store.Tx, run model.Run, project string,
	write func(ctx context.Context, tx *store.Tx, run model.Run, project string) error) error {
	if err := write(ctx, tx, run, project); err != nil {
		return err
	}
	if run.State != model.RunStalled {
		return nil
	}
	return tx.SetRunState(ctx, run.ID, model.RunWorking, model.DetailUnstalled)
}

// stopRefused records a stop the hook refused: a note in the run's record and a hook beat, so the scheduler knows
// the run has hooks (SCENARIOS AW-21, AW-22).
func stopRefused(ctx context.Context, tx *store.Tx, run model.Run, project string) error {
	return unstallWith(ctx, tx, run, project, func(ctx context.Context, tx *store.Tx, run model.Run, project string) error {
		if err := tx.NoteProgress(ctx, run, project, model.ProgressStopRefused, nil); err != nil {
			return err
		}
		return tx.AddTelemetry(ctx, model.Telemetry{Project: project, TaskID: run.TaskID, RunID: run.ID,
			Kind: model.TelemetryHookProgress})
	})
}
