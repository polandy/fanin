package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The task, check and head the gate view tests use.
const (
	histTask  = "old"
	gateCheck = "test"
	gateHead  = "abc123def"
)

// gatingTask stores a PR task of alpha in gating and, when rec is set, its gate record.
func gatingTask(t *testing.T, e *env, id string, pr int, rec *model.GateRecord) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: model.TaskID(id), Project: projAlpha, Title: "title " + id,
			Shape: model.ShapePR, PR: pr}); err != nil {
			return err
		}
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating} {
			if err := tx.SetTaskState(ctx, model.TaskID(id), st, ""); err != nil {
				return err
			}
		}
		if rec == nil {
			return nil
		}
		rec.TaskID = model.TaskID(id)
		return tx.SetGateRecord(ctx, *rec)
	})
}

// greenRecord is the gate record of a green, reviewed head read at.
func greenRecord(head string, at time.Time) *model.GateRecord {
	return &model.GateRecord{Phase: model.GatePhaseMerging, Since: at, ReadAt: at, Reading: model.GateReading{
		Head: head, BaseBranch: "main", Base: model.GateBaseUpToDate, CI: model.GateCIGreen, Green: 2, Total: 2,
		Review: model.GateReviewReady}}
}

// greenHistory stores n green CI heads of alpha that each took d.
func greenHistory(t *testing.T, e *env, n int, d time.Duration) {
	t.Helper()
	for i := range n {
		head := histTask + string(rune('a'+i))
		start := t0.Add(-time.Duration(i+1) * time.Hour)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.RecordCI(ctx, model.CIObservation{Project: projAlpha, TaskID: histTask, PR: 1, Head: head,
				Title: "feat: old", Runs: []model.CIRun{{Check: gateCheck, Head: head, Conclusion: model.CIConclusionSuccess,
					Reason: model.ClassifyCI(gateCheck, model.CIConclusionSuccess), Branch: model.CIBranchPR,
					StartedAt: start, FinishedAt: start.Add(d), Duration: d}}})
		})
	}
}

func gatesOf(snap wire.Snapshot) map[string]*wire.Gate {
	out := map[string]*wire.Gate{}
	for _, t := range snap.Tasks {
		out[t.ID] = t.Gate
	}
	return out
}

// see SCENARIOS GH-84
// TestGH84SnapshotGate: every gating task carries its gate object, computed from the stored reading, the merge line
// and the CI history; a task that is not gating carries none.
func TestGH84SnapshotGate(t *testing.T) {
	e := newEnv(t)
	greenHistory(t, e, 3, 13*time.Minute)
	running := &model.GateRecord{Phase: model.GatePhaseCI, Since: t0.Add(-5 * time.Minute), ReadAt: t0,
		Reading: model.GateReading{Head: gateHead, BaseBranch: "main", Base: model.GateBaseUpToDate,
			CI: model.GateCIRunning, Green: 9, Total: 12, Open: []string{gateCheck, "e2e"}, CIStarted: t0.Add(-7 * time.Minute),
			Review: model.GateReviewNone}}
	gatingTask(t, e, "g1", 11, running)
	gatingTask(t, e, "g2", 12, nil)
	gatingTask(t, e, "g3", 13, greenRecord("c3", t0.Add(-3*time.Minute)))
	gatingTask(t, e, "g4", 14, greenRecord("c4", t0.Add(-2*time.Minute)))
	gatingTask(t, e, "g5", 15, greenRecord("c5", t0.Add(-time.Minute)))
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "q1", Project: projAlpha, Title: "a queued task", Shape: model.ShapePR})
	})
	if _, err := e.st.TakeLease(t.Context(), store.LeaseRequest{Project: projAlpha, TaskID: "g4",
		Kind: model.LeaseMerge, Subject: "#14", Term: time.Hour}); err != nil {
		t.Fatal(err)
	}
	gates := gatesOf(snapshot(t, e))
	eta := t0.Add(6 * time.Minute)
	want := map[string]*wire.Gate{
		"g1": {Phase: string(model.GatePhaseCI), Word: "CI runs", WaitsOn: gate.WaitsOnCI, Since: t0.Add(-5 * time.Minute),
			Sentence: "CI runs on abc123d: 9 of 12 green, test and e2e still running. Usually green after 13 min, about 6 min left.",
			Head:     gateHead, Base: wire.GateBase{State: string(model.GateBaseUpToDate)},
			CI:     wire.GateCI{State: string(model.GateCIRunning), Green: 9, Total: 12, Open: []string{gateCheck, "e2e"}, UsualMinutes: 13},
			Review: wire.GateReview{State: string(model.GateReviewNone)}, Turn: wire.GateTurn{State: string(model.GateTurnNone)}, ETA: &eta},
		"g2": {Phase: string(model.GatePhaseUnreadable), Word: "Gate unreadable", WaitsOn: gate.WaitsOnForge,
			Sentence: "The gate of #12 has not been read yet.", Base: wire.GateBase{State: string(model.GateBaseUnknown)},
			CI: wire.GateCI{State: string(model.GateCIUnknown)}, Review: wire.GateReview{State: string(model.GateReviewUnknown)}, Turn: wire.GateTurn{State: string(model.GateTurnNone)}},
		"g3": {Phase: string(model.GatePhaseTurn), Word: "Waits for merge turn", WaitsOn: gate.WaitsOnTurn,
			Since: t0.Add(-3 * time.Minute), Sentence: "Green on c3; place 2 in the merge line, g4 merges first.", Head: "c3",
			Base: wire.GateBase{State: string(model.GateBaseUpToDate)}, CI: wire.GateCI{State: string(model.GateCIGreen), Green: 2, Total: 2},
			Review: wire.GateReview{State: string(model.GateReviewReady)}, Turn: wire.GateTurn{State: string(model.GateTurnQueued), Position: 2, Ahead: "g4"}},
		"g4": {Phase: string(model.GatePhaseMerging), Word: "Merging", WaitsOn: gate.WaitsOnFanin,
			Since: t0.Add(-2 * time.Minute), Sentence: "fanin merges #14 at c4.", Head: "c4",
			Base: wire.GateBase{State: string(model.GateBaseUpToDate)}, CI: wire.GateCI{State: string(model.GateCIGreen), Green: 2, Total: 2},
			Review: wire.GateReview{State: string(model.GateReviewReady)}, Turn: wire.GateTurn{State: string(model.GateTurnMerging)}},
		"g5": {Phase: string(model.GatePhaseTurn), Word: "Waits for merge turn", WaitsOn: gate.WaitsOnTurn,
			Since: t0.Add(-time.Minute), Sentence: "Green on c5; place 3 in the merge line, g3 merges first.", Head: "c5",
			Base: wire.GateBase{State: string(model.GateBaseUpToDate)}, CI: wire.GateCI{State: string(model.GateCIGreen), Green: 2, Total: 2},
			Review: wire.GateReview{State: string(model.GateReviewReady)}, Turn: wire.GateTurn{State: string(model.GateTurnQueued), Position: 3, Ahead: "g3"}},
		"q1": nil,
	}
	if diff := cmp.Diff(want, gates); diff != "" {
		t.Errorf("GH-84: gates (-want +got):\n%s", diff)
	}
}

// see SCENARIOS GH-90
// TestGH90SnapshotGateWithoutHistory: CI without the project's history of green heads has no ETA field.
func TestGH90SnapshotGateWithoutHistory(t *testing.T) {
	e := newEnv(t)
	greenHistory(t, e, gate.UsualMinHeads-1, 13*time.Minute)
	gatingTask(t, e, "g1", 11, &model.GateRecord{Phase: model.GatePhaseCI, Since: t0, ReadAt: t0,
		Reading: model.GateReading{Head: gateHead, Base: model.GateBaseUpToDate, CI: model.GateCIRunning, Total: 1,
			Open: []string{gateCheck}, CIStarted: t0.Add(-time.Minute), Review: model.GateReviewReady}})
	g := gatesOf(snapshot(t, e))["g1"]
	if g == nil || g.ETA != nil || g.CI.UsualMinutes != 0 || g.Sentence != "CI runs on abc123d: test is not done yet." {
		t.Errorf("GH-90: gate without history = %+v, want no ETA", g)
	}
}

// failingSpans is a store whose CI history cannot be read.
type failingSpans struct {
	*store.Store
}

var errSpans = errors.New("ci history unreadable")

func (failingSpans) CIGreenSpans(context.Context, string, int) ([]time.Duration, error) {
	return nil, errSpans
}

// see SCENARIOS GH-90
// TestGH90SnapshotGateHistoryUnreadable: an unreadable CI history fails the snapshot, never a gate without it.
func TestGH90SnapshotGateHistoryUnreadable(t *testing.T) {
	var st *store.Store
	e := newEnvConfig(t, func(c *Config) {
		st = c.Source.(*store.Store)
		c.Source = failingSpans{st}
	})
	gatingTask(t, e, "g1", 11, &model.GateRecord{Phase: model.GatePhaseCI, Since: t0, ReadAt: t0,
		Reading: model.GateReading{Head: "h", Base: model.GateBaseUpToDate, CI: model.GateCIRunning, Total: 1,
			Open: []string{gateCheck}, Review: model.GateReviewReady}})
	if resp := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil); resp.StatusCode == http.StatusOK {
		t.Errorf("GH-90: snapshot with an unreadable CI history = %d, want an error", resp.StatusCode)
	}
}

// see SCENARIOS GH-85
// TestGH85GateFacts: the undriven episode, the go, an open question and a hold that stops the merge reach the facts.
func TestGH85GateFacts(t *testing.T) {
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	f := snapFacts{gateLine: gateLine{gates: map[model.TaskID]model.GateRecord{"g1": *greenRecord("c1", at(1))}},
		holds: []model.Hold{
			{Project: projBeta, Kind: model.HoldMerge, CreatedAt: at(2)},
			{Project: projAlpha, Kind: model.HoldCI, FixTask: "g1", CreatedAt: at(3)},
			{Project: projAlpha, Kind: model.HoldMerge, Reason: "release first", CreatedAt: at(4)},
		}}
	task := wire.Task{ID: "g1", Project: projAlpha, State: string(model.TaskGating), PR: 7,
		Undriven:    &wire.Undriven{Since: at(5)},
		GateVerdict: &wire.GateVerdict{Ready: true, At: at(6)}}
	q := []wire.Question{{TaskID: "g1", Question: "Merge it?\nmore", AskedAt: at(7)}, {TaskID: "g9", AskedAt: at(8)}}
	got := gateFacts(task, f, q, at(9))
	want := gate.Facts{PR: 7, Read: true, Reading: greenRecord("c1", at(1)).Reading, ReadPhase: model.GatePhaseMerging,
		ReadSince: at(1), Undriven: "no driver found", UndrivenSince: at(5), Go: true, Question: "Merge it?",
		GoSince: at(7), Held: "merge hold (release first)", HeldSince: at(4), Turn: model.GateTurnNone, Now: at(9)}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("GH-85: facts (-want +got):\n%s", diff)
	}
	if p := gate.PhaseOf(got); p != model.GatePhaseUndriven {
		t.Errorf("GH-85: phase = %s, want %s", p, model.GatePhaseUndriven)
	}
}

// see SCENARIOS MG-48
// TestMG48SnapshotMergeLine: the stored line decides the places: the task with the turn is next through its catch-up
// CI, the waiting ones follow by position whatever their phase start, a parked one has no place, a green one neither.
func TestMG48SnapshotMergeLine(t *testing.T) {
	e := newEnv(t)
	catchUp := greenRecord("c1", t0)
	catchUp.Phase, catchUp.Reading.CI = model.GatePhaseCI, model.GateCIRunning
	gatingTask(t, e, "g1", 11, catchUp)
	gatingTask(t, e, "g2", 12, greenRecord("c2", t0.Add(-time.Minute)))
	gatingTask(t, e, "g3", 13, greenRecord("c3", t0.Add(-3*time.Minute)))
	parked := greenRecord("c4", t0)
	parked.Phase, parked.Reading.CI = model.GatePhaseCI, model.GateCIRunning
	gatingTask(t, e, "g4", 14, parked)
	gatingTask(t, e, "g5", 15, greenRecord("c5", t0.Add(-2*time.Minute)))
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		for _, id := range []model.TaskID{"g4", "g5", "g1", "g2", "g3"} {
			if err := tx.EnterMergeLine(ctx, projAlpha, id); err != nil {
				return err
			}
		}
		for _, id := range []model.TaskID{"g4", "g5"} {
			if err := tx.ParkMergeTurn(ctx, id); err != nil {
				return err
			}
		}
		return tx.TakeMergeTurn(ctx, "g1")
	})
	gates := gatesOf(snapshot(t, e))
	want := map[string]wire.GateTurn{
		"g1": {State: string(model.GateTurnNext)},
		"g2": {State: string(model.GateTurnQueued), Position: 2, Ahead: "g1"},
		"g3": {State: string(model.GateTurnQueued), Position: 3, Ahead: "g2"},
		"g4": {State: string(model.GateTurnNone)},
		"g5": {State: string(model.GateTurnNone)},
	}
	for id, w := range want {
		if diff := cmp.Diff(w, gates[id].Turn); diff != "" {
			t.Errorf("MG-48: turn of %s (-want +got):\n%s", id, diff)
		}
	}
	if got := gates["g1"].Phase; got != string(model.GatePhaseCI) {
		t.Errorf("MG-48: phase of the first = %s, want %s: its catch-up CI runs", got, model.GatePhaseCI)
	}
	if got := gates["g2"].Phase; got != string(model.GatePhaseTurn) {
		t.Errorf("MG-48: phase of the second = %s, want %s", got, model.GatePhaseTurn)
	}
}

// failingTurns is a store whose merge lines cannot be read.
type failingTurns struct {
	*store.Store
}

var errTurns = errors.New("merge lines unreadable")

func (failingTurns) MergeTurns(context.Context) ([]model.MergeTurn, error) { return nil, errTurns }

// see SCENARIOS MG-48
// TestMG48SnapshotMergeLineUnreadable: an unreadable merge line fails the snapshot, never a guessed place.
func TestMG48SnapshotMergeLineUnreadable(t *testing.T) {
	e := newEnvConfig(t, func(c *Config) { c.Source = failingTurns{c.Source.(*store.Store)} })
	if resp := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil); resp.StatusCode == http.StatusOK {
		t.Errorf("MG-48: snapshot with an unreadable merge line = %d, want an error", resp.StatusCode)
	}
}
