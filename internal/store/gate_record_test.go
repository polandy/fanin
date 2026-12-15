package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

func gateRecord(id string, phase model.GatePhase, head string) model.GateRecord {
	return model.GateRecord{TaskID: model.TaskID(id), Phase: phase, Since: t0, ReadAt: t0.Add(time.Minute),
		Reading: model.GateReading{Head: head, BaseBranch: "main", Base: model.GateBaseUpToDate, CI: model.GateCIRunning,
			Green: 9, Total: 12, Open: []string{"test", "e2e"}, CIStarted: t0, Review: model.GateReviewNone}}
}

// see SCENARIOS GH-87
// TestGH87GateRecordSurvivesRestart writes a record, replaces it and reads it back after the store reopens.
func TestGH87GateRecordSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	s := openStore(t, path, clock.NewManual(t0))
	if _, ok, err := s.GateRecord(ctx, "a1"); err != nil || ok {
		t.Fatalf("GateRecord before a write = ok %v, %v; want none", ok, err)
	}
	first := gateRecord("a1", model.GatePhaseCI, "h1")
	second := gateRecord("a1", model.GatePhaseReview, "h2")
	second.Reading.CI, second.Reading.Open = model.GateCIGreen, nil
	other := gateRecord("b2", model.GatePhaseFixing, "h3")
	for _, r := range []model.GateRecord{first, second, other} {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetGateRecord(ctx, r) })
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, path, clock.NewManual(t0))
	got, ok, err := s.GateRecord(ctx, "a1")
	if err != nil || !ok {
		t.Fatalf("GateRecord after the restart = ok %v, %v", ok, err)
	}
	if diff := cmp.Diff(second, got); diff != "" {
		t.Errorf("record after the restart (-want +got):\n%s", diff)
	}
	all, err := s.GateRecordsOf(ctx, []model.TaskID{"a1", "b2", "c3"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[model.TaskID]model.GateRecord{"a1": second, "b2": other}
	if diff := cmp.Diff(want, all); diff != "" {
		t.Errorf("GateRecordsOf (-want +got):\n%s", diff)
	}
	if none, err := s.GateRecordsOf(ctx, nil); err != nil || len(none) != 0 {
		t.Errorf("GateRecordsOf(nil) = %v, %v", none, err)
	}
}

// see SCENARIOS GH-87
// TestGH87GateRecordFailures: a record without a task or phase is refused and a stored reading that is not JSON is
// ErrCorrupt, never an empty reading.
func TestGH87GateRecordFailures(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	for _, r := range []model.GateRecord{{Phase: model.GatePhaseCI}, {TaskID: "a1"}} {
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.SetGateRecord(ctx, r) })
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("SetGateRecord(%+v) = %v, want ErrInvalid", r, err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO task_gate (task_id, head, gate_phase, since, read_at, reading)
		VALUES ('a1', 'h1', 'ci_runs', 0, 0, '{not json')`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.GateRecord(ctx, "a1"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("GateRecord of a corrupt reading = %v, want ErrCorrupt", err)
	}
	if _, err := s.GateRecordsOf(ctx, []model.TaskID{"a1"}); !errors.Is(err, ErrCorrupt) {
		t.Errorf("GateRecordsOf of a corrupt reading = %v, want ErrCorrupt", err)
	}
}

// see SCENARIOS GH-90
// TestGH90CIGreenSpans lists the CI time of each all-green head, newest first; a red head is left out.
func TestGH90CIGreenSpans(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	run := func(check, head string, c model.CIConclusion, start time.Time, d time.Duration) model.CIRun {
		return model.CIRun{Check: check, Head: head, Conclusion: c, Reason: model.ClassifyCI(check, c),
			Branch: model.CIBranchPR, StartedAt: start, FinishedAt: start.Add(d), Duration: d}
	}
	observe(t, s, "h1", ciTitle, run("test", "h1", model.CIConclusionSuccess, t0, 10*time.Minute),
		run("e2e", "h1", model.CIConclusionSuccess, t0.Add(time.Minute), 12*time.Minute))
	observe(t, s, "h2", ciTitle, run("test", "h2", model.CIConclusionFailure, t0.Add(time.Hour), time.Minute))
	observe(t, s, "h3", ciTitle, run("test", "h3", model.CIConclusionSuccess, t0.Add(2*time.Hour), 8*time.Minute))
	got, err := s.CIGreenSpans(ctx, project, 10)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]time.Duration{8 * time.Minute, 13 * time.Minute}, got); diff != "" {
		t.Errorf("CIGreenSpans (-want +got):\n%s", diff)
	}
	if got, err := s.CIGreenSpans(ctx, project, 1); err != nil || len(got) != 1 {
		t.Errorf("CIGreenSpans with limit 1 = %v, %v", got, err)
	}
	if got, err := s.CIGreenSpans(ctx, "other", 10); err != nil || len(got) != 0 {
		t.Errorf("CIGreenSpans of a project without history = %v, %v", got, err)
	}
}
