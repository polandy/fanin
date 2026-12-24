package api

import (
	"context"
	"encoding/json"
	"net/http"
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
	attrs := model.Attrs{model.AttrGate: forgeGH, model.AttrVerdict: string(model.VerdictGreen), model.AttrPR: "7"}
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

// recordGo appends the owner's go of task id.
func recordGo(t *testing.T, e *env, id model.TaskID) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerGo, Project: projAlpha, TaskID: id, Detail: "go #7"})
		return err
	})
}

// readyAgain appends a newer ready verdict of task id.
func readyAgain(t *testing.T, e *env, id model.TaskID) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: id,
			Detail: "GREEN docs", Attrs: model.Attrs{model.AttrGate: forgeGH, model.AttrVerdict: string(model.VerdictGreen),
				model.AttrPR: "7", model.AttrHead: newHead, model.AttrReady: model.AttrTrue}})
		return err
	})
}

// TestUIR13TheGoEndsOnTheRecordedGo: from the recorded owner_go on, no reader shows the task as ready for the go.
func TestUIR13TheGoEndsOnTheRecordedGo(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after []func(*testing.T, *env, model.TaskID)
		ready bool
	}{
		{"UI-R13_a_ready_verdict_waits_for_the_go", nil, true},
		{"UI-R13_the_recorded_go_ends_the_wait", []func(*testing.T, *env, model.TaskID){recordGo}, false},
		{"UI-R13_a_newer_ready_verdict_asks_again", []func(*testing.T, *env, model.TaskID){recordGo, readyAgain}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := whyEnv(t)
			gatingOnHead(t, e, "h1", true, oldHead)
			for _, step := range tc.after {
				step(t, e, "h1")
			}
			c := client.New(e.srv.URL, ownerToken, nil)
			detail, err := c.Task(context.Background(), "h1")
			if err != nil {
				t.Fatalf("Task: %v", err)
			}
			snap := snapshot(t, e)
			d := snapTask(t, snap, "h1")
			var list wire.Tasks
			if err := json.Unmarshal(e.do(t, http.MethodGet, tasksPath, ownerToken, nil).Body, &list); err != nil || len(list.Tasks) != 1 {
				t.Fatalf("task list = %+v, %v, want the one task", list.Tasks, err)
			}
			for i, g := range []*wire.GateVerdict{d.GateVerdict, detail.Task.GateVerdict, list.Tasks[0].GateVerdict} {
				if g == nil || g.Ready != tc.ready {
					t.Errorf("reader %d verdict = %+v, want ready %v (0 snapshot, 1 task read, 2 task list)", i, g, tc.ready)
				}
			}
			owner := d.Attention != nil && d.Attention.Owner
			if owner != tc.ready || (owner && d.Attention.Kind != wire.AttentionGo) {
				t.Errorf("attention = %+v, want the go %v", d.Attention, tc.ready)
			}
			if d.Stage != wire.StageGating {
				t.Errorf("stage = %q, want %q", d.Stage, wire.StageGating)
			}
			why, err := c.Why(context.Background(), "h1")
			if err != nil {
				t.Fatalf("Why: %v", err)
			}
			if d.Gate == nil || (d.Gate.Phase == string(model.GatePhaseGo)) != tc.ready || why.Sentence != d.Gate.Sentence {
				t.Errorf("gate %+v, why %q, want the gate's sentence and the go %v", d.Gate, why.Sentence, tc.ready)
			}
		})
	}
}

func TestUIR13AFailedReadOfTheGoFailsTheSnapshot(t *testing.T) {
	t.Run("UI-R13_no_answer_is_never_no_go", func(t *testing.T) {
		b := brokenSource{latestOf: model.EventOwnerGo}
		e := newEnvConfig(t, func(cfg *Config) {
			b.Source = cfg.Source
			cfg.Source = &b
		})
		gatingWith(t, e, projAlpha, "t1", "ready #17: GREEN code fix")
		for _, path := range []string{snapshotPath, tasksPath, tasksPath + "/t1", whyT1Path} {
			if got := e.do(t, http.MethodGet, path, ownerToken, nil); got.StatusCode != http.StatusInternalServerError {
				t.Errorf("GET %s = %d %s, want 500", path, got.StatusCode, got.Body)
			}
		}
	})
}
