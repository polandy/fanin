package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// undriven leaves t1 in the fanin-567 shape, flagged with take_report: its run reported, a late done_pr #7.
func (e *ownerEnv) undriven(t *testing.T) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, "r1", model.RunWorking, ""); err != nil {
			return err
		}
		if err := tx.SetRunState(ctx, "r1", model.RunReported, ""); err != nil {
			return err
		}
		if err := tx.RecordLateResult(ctx, "r1", model.Result{Kind: model.ResultDonePR, PR: 7}); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: projAlpha, TaskID: "t1",
			RunID: "r1", Detail: "no driver on 2 passes", Attrs: model.Attrs{
				model.AttrRepair: string(model.RepairTakeReport), model.AttrTaskState: string(model.TaskRunning),
				model.AttrRunState: string(model.RunReported)}})
		return err
	})
}

// taskOf is task id as the snapshot shows it.
func (e *ownerEnv) taskOf(t *testing.T, id string) wire.Task {
	t.Helper()
	snap, err := e.c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range snap.Tasks {
		if task.ID == id {
			return task
		}
	}
	t.Fatalf("snapshot lacks task %s", id)
	return wire.Task{}
}

// see SCENARIOS WD-30, WD-31
func TestRepairRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("WD-30_an_undriven_task_needs_you_and_why_names_the_repair", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.undriven(t)
		task := e.taskOf(t, "t1")
		if task.Undriven == nil || task.Undriven.Repair != string(model.RepairTakeReport) {
			t.Fatalf("undriven = %+v, want take_report", task.Undriven)
		}
		if a := task.Attention; a == nil || a.Kind != wire.AttentionUndriven || !a.Owner || task.Stage != wire.StageOwner {
			t.Errorf("attention %+v stage %s, want undriven under the owner", a, task.Stage)
		}
		why, err := e.c.Why(ctx, "t1")
		if err != nil || why.ReasonCode != string(WhyUndriven) || !strings.Contains(why.Sentence, "fanin task repair t1") {
			t.Errorf("why = %+v, %v; want undriven naming the command", why, err)
		}
	})
	t.Run("WD-31_repair_takes_the_report_once_then_answers_409", func(t *testing.T) {
		e := newOwnerEnv(t)
		e.undriven(t)
		ack, err := e.c.RepairTask(ctx, "t1")
		if err != nil || ack.Detail != detailRepaired+string(model.RepairTakeReport) {
			t.Fatalf("RepairTask = %+v, %v", ack, err)
		}
		if n := len(e.events(t, model.EventGateRetried)); n != 1 {
			t.Errorf("gate_retried = %d, want 1", n)
		}
		if task := e.taskOf(t, "t1"); task.Undriven != nil || task.Attention != nil && task.Attention.Kind == wire.AttentionUndriven {
			t.Errorf("task still undriven after the repair: %+v", task.Attention)
		}
		_, err = e.c.RepairTask(ctx, "t1")
		wantAPIError(t, err, http.StatusConflict, wire.CodeConflict)
		if !strings.Contains(err.Error(), "has a driver again") {
			t.Errorf("error %q does not say why", err)
		}
	})
	t.Run("WD-31_an_owner_channel_without_repair_answers_500", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(t0))
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
			Projects: fixed(configured), Owner: struct{ Owner }{owner.New(st, &recordingDeliverer{}, nil)}})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		var e struct{ Error wire.Error }
		if code := ownerCall(t, srv, http.MethodPost, "/api/v1/tasks/t1/repair", "", &e); code != http.StatusInternalServerError ||
			!strings.Contains(e.Error.Message, "RepairUndriven") {
			t.Errorf("POST repair = %d %+v, want 500 naming RepairUndriven", code, e.Error)
		}
	})
}
