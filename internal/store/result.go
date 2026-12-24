package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/model"
)

// SetRunResult stores the worker's validated, normalised report and appends result_reported; the same result
// stored again on an ended run changes nothing and appends nothing (SCENARIOS WD-17).
func (t *Tx) SetRunResult(ctx context.Context, id model.RunID, res model.Result) error {
	run, err := readRun(ctx, t.tx, id)
	if err != nil {
		return err
	}
	if run.Result != nil && run.Result.Same(res.Normalize()) && run.State.Terminal() {
		return nil
	}
	return t.setResult(ctx, id, res, model.EventResultReported)
}

// SetLateResult stores a result of a run that fanind timed out or handed over and appends late_result; the
// scheduler does not take it as a report (SCENARIOS WD-10).
func (t *Tx) SetLateResult(ctx context.Context, id model.RunID, res model.Result) error {
	return t.setResult(ctx, id, res, model.EventLateResult)
}

// RecordLateResult appends late_result for a further result of a reported run and leaves the run's result as it
// is; the event keeps the kind as detail and a PR as its pr attr, so the scheduler can adopt it (SCENARIOS SC-19).
func (t *Tx) RecordLateResult(ctx context.Context, id model.RunID, res model.Result) error {
	res = res.Normalize()
	if err := res.Validate(); err != nil {
		return fmt.Errorf("store: result of run %q: %w", id, err)
	}
	run, project, err := t.runWithProject(ctx, id)
	if err != nil {
		return err
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventLateResult, Project: project, TaskID: run.TaskID,
		RunID: id, Detail: string(res.Kind), Attrs: reportAttrs(res)})
	return err
}

// reportAttrs is the attrs of a report's event: its PR and branch, which outlive a later report of the run (SCENARIOS
// SC-51, SC-53).
func reportAttrs(res model.Result) model.Attrs {
	attrs := model.Attrs{}
	if res.PR > 0 {
		attrs[model.AttrPR] = strconv.Itoa(res.PR)
	}
	if res.Branch != "" {
		attrs[model.AttrBranch] = res.Branch
	}
	return attrs
}

func (t *Tx) setResult(ctx context.Context, id model.RunID, res model.Result, typ model.EventType) error {
	res = res.Normalize()
	if err := res.Validate(); err != nil {
		return fmt.Errorf("store: result of run %q: %w", id, err)
	}
	run, project, err := t.runWithProject(ctx, id)
	if err != nil {
		return err
	}
	body, err := json.Marshal(res)
	if err != nil {
		return fmt.Errorf("store: encode result of run %q: %w", id, err)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE runs SET result = ? WHERE id = ?`, string(body), string(id)); err != nil {
		return fmt.Errorf("store: set result of run %q: %w", id, err)
	}
	if typ == model.EventResultReported {
		if err := t.putTaskFile(ctx, run, res); err != nil {
			return err
		}
		if err := t.putAttachments(ctx, run, res); err != nil {
			return err
		}
	}
	_, err = t.AppendEvent(ctx, model.Event{
		Type: typ, Project: project, TaskID: run.TaskID, RunID: id, Detail: string(res.Kind),
		Attrs: reportAttrs(res),
	})
	return err
}
