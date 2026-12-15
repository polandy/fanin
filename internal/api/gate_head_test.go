package api

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	oldHead = "aaaaaaaaaaaa1111"
	newHead = "bbbbbbbbbbbb2222"
)

// gatingOnHead stores a gating task with a gate verdict of head (empty: none) and the given gate starts after it.
func gatingOnHead(t *testing.T, e *env, id model.TaskID, ready bool, head string, starts ...string) {
	t.Helper()
	whyTask(t, e, id, model.TaskRunning)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, id, model.TaskGating, "test")
	})
	attrs := model.Attrs{model.AttrGate: "github", model.AttrVerdict: string(model.VerdictGreen), model.AttrPR: "7"}
	if ready {
		attrs[model.AttrReady] = model.AttrTrue
	}
	if head != "" {
		attrs[model.AttrHead] = head
	}
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: id,
			Detail: "GREEN docs", Attrs: attrs}); err != nil {
			return err
		}
		for _, h := range starts {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateStarted, Project: projAlpha, TaskID: id,
				Detail: "#7 at " + h}); err != nil {
				return err
			}
		}
		return nil
	})
}

func snapTask(t *testing.T, snap wire.Snapshot, id string) wire.Task {
	t.Helper()
	for _, d := range snap.Tasks {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("task %q not in the snapshot", id)
	return wire.Task{}
}

// TestUI31VerdictAndAttentionBelongToOneHead: a verdict of an older head shows no verdict, attention or go.
func TestUI31VerdictAndAttentionBelongToOneHead(t *testing.T) {
	t.Run("UI-31_a_gate_on_a_newer_head_hides_the_old_ready_verdict", func(t *testing.T) {
		e, _ := whyEnv(t)
		gatingOnHead(t, e, "h1", true, oldHead, newHead)
		snap := snapshot(t, e)
		d := snapTask(t, snap, "h1")
		if d.GateVerdict != nil || d.Attention != nil {
			t.Errorf("verdict %+v attention %+v of the old head, want none", d.GateVerdict, d.Attention)
		}
		for _, b := range snap.Board {
			if len(b.Ready) > 0 {
				t.Errorf("board ready = %+v, want none", b.Ready)
			}
		}
	})
	t.Run("UI-31_a_gate_on_the_same_head_keeps_the_ready_verdict", func(t *testing.T) {
		e, _ := whyEnv(t)
		gatingOnHead(t, e, "h1", true, oldHead, oldHead)
		d := snapTask(t, snapshot(t, e), "h1")
		if d.GateVerdict == nil || d.Attention == nil || d.Attention.Kind != wire.AttentionGo {
			t.Errorf("verdict %+v attention %+v, want ready for go", d.GateVerdict, d.Attention)
		}
	})
	t.Run("UI-31_a_verdict_without_a_head_is_not_current_once_a_gate_started", func(t *testing.T) {
		e, _ := whyEnv(t)
		gatingOnHead(t, e, "h1", true, "", newHead)
		d := snapTask(t, snapshot(t, e), "h1")
		if d.GateVerdict != nil || d.Attention != nil {
			t.Errorf("verdict %+v attention %+v, want none (fail closed)", d.GateVerdict, d.Attention)
		}
	})
	t.Run("UI-31_a_gate_start_without_a_head_changes_nothing", func(t *testing.T) {
		e, _ := whyEnv(t)
		gatingOnHead(t, e, "h1", true, oldHead, "")
		d := snapTask(t, snapshot(t, e), "h1")
		if d.GateVerdict == nil {
			t.Error("verdict hidden by a gate start that names no head")
		}
	})
	t.Run("UI-31_why_says_the_gate_runs_on_the_new_head", func(t *testing.T) {
		e, _ := whyEnv(t)
		gatingOnHead(t, e, "h1", true, oldHead, newHead)
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(context.Background(), "h1")
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		want := "task h1 waits for the gate, which runs on the new head bbbbbbb of PR #7; the verdict of head aaaaaaa is old."
		if got.Sentence != want {
			t.Errorf("sentence = %q, want %q", got.Sentence, want)
		}
	})
}

func TestUI31StaleVerdictHelper(t *testing.T) {
	v := model.GateVerdict{Head: oldHead}
	ev := func(seq int64) model.Event { return model.Event{Seq: seq} }
	start := model.Event{Seq: 5, Detail: "#7 at " + newHead}
	for _, tc := range []struct {
		name    string
		verdict model.GateVerdict
		started model.Event
		ok      bool
		want    bool
	}{
		{"UI-31_no_gate_start", v, model.Event{}, false, false},
		{"UI-31_newer_head", v, start, true, true},
		{"UI-31_start_before_the_verdict", v, model.Event{Seq: 1, Detail: "#7 at " + newHead}, true, false},
		{"UI-31_empty_verdict_head", model.GateVerdict{}, start, true, true},
		{"UI-31_headless_start", v, model.Event{Seq: 5, Detail: "#7"}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := verdictStale(ev(2), tc.verdict, tc.started, tc.ok); got != tc.want {
				t.Errorf("verdictStale = %v, want %v", got, tc.want)
			}
		})
	}
}
