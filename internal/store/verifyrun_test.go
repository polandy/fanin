package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const (
	vuHead3 = "head3"
	vuHead2 = "head2"
)

func vuRun(t *testing.T, n int, evidence string, features ...model.FeatureResult) model.VerifyRun {
	t.Helper()
	return model.VerifyRun{Project: project, TaskID: "a1", RunID: model.RunID(fmt.Sprintf("r-%d", n)), PR: 7,
		Head: fmt.Sprintf("head%d", n), BaseSHA: "base0", Verdict: model.VerifyPass, Features: features,
		EvidenceDir: evidence}
}

func vuFeat(name string, v model.FeatureVerdict) model.FeatureResult {
	return model.FeatureResult{Name: name, Verdict: v, Reasons: []string{name + " reason"}}
}

func record(t *testing.T, s *Store, clk interface{ Advance(time.Duration) }, r model.VerifyRun) {
	t.Helper()
	clk.Advance(time.Minute)
	if err := s.RecordVerifyRun(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

// see SCENARIOS VU-4: a stored run reads back whole by project, by task and by feature.
func TestVU4VerifyRunRoundTrip(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	dir := t.TempDir()
	in := vuRun(t, 1, dir, vuFeat("login", model.FeaturePass), vuFeat("billing", model.FeatureSkipped))
	record(t, s, clk, in)
	in.CreatedAt = clk.Now()
	for name, get := range map[string]func() ([]model.VerifyRun, error){
		"project": func() ([]model.VerifyRun, error) { return s.VerifyRunsByProject(ctx, project, 10) },
		"task":    func() ([]model.VerifyRun, error) { return s.VerifyRunsByTask(ctx, "a1", 10) },
		"feature": func() ([]model.VerifyRun, error) { return s.VerifyRunsByFeature(ctx, project, "billing", 10) },
	} {
		got, err := get()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) != 1 {
			t.Fatalf("%s: %d rows, want 1", name, len(got))
		}
		got[0].ID = 0
		if diff := cmp.Diff(in, got[0]); diff != "" {
			t.Errorf("%s (-want +got):\n%s", name, diff)
		}
	}
	other, err := s.VerifyRunsByFeature(ctx, project, "nope", 10)
	if err != nil || len(other) != 0 {
		t.Errorf("unknown feature: %v, %v; want none", other, err)
	}
	if other, err = s.VerifyRunsByProject(ctx, projectB, 10); err != nil || len(other) != 0 {
		t.Errorf("other project: %v, %v; want none", other, err)
	}
}

// see SCENARIOS VU-5: lists are newest first and bounded; a limit above the cap is cut to it.
func TestVU5VerifyRunListsNewestFirstAndBounded(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	for n := 1; n <= 5; n++ {
		record(t, s, clk, vuRun(t, n, "", vuFeat("login", model.FeaturePass)))
	}
	record(t, s, clk, vuRun(t, 6, "", vuFeat("billing", model.FeaturePass)))
	heads := func(rs []model.VerifyRun) (out []string) {
		for _, r := range rs {
			out = append(out, r.Head)
		}
		return out
	}
	got, err := s.VerifyRunsByFeature(ctx, project, "login", 3)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"head5", "head4", vuHead3}, heads(got)); diff != "" {
		t.Errorf("by feature, limit 3 (-want +got):\n%s", diff)
	}
	all, err := s.VerifyRunsByProject(ctx, project, model.VerifyRunsMax+50)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"head6", "head5", "head4", vuHead3, vuHead2, "head1"}, heads(all)); diff != "" {
		t.Errorf("by project (-want +got):\n%s", diff)
	}
	for n := 7; n < model.VerifyRunsMax+10; n++ {
		record(t, s, clk, vuRun(t, n, ""))
	}
	if all, err = s.VerifyRunsByProject(ctx, project, model.VerifyRunsMax+50); err != nil || len(all) != model.VerifyRunsMax {
		t.Errorf("over the cap: %d rows, %v; want %d", len(all), err, model.VerifyRunsMax)
	}
	byTask, err := s.VerifyRunsByTask(ctx, "a1", 2)
	if err != nil || len(byTask) != 2 || byTask[0].CreatedAt.Before(byTask[1].CreatedAt) {
		t.Errorf("by task: %v, %v; want 2 newest first", byTask, err)
	}
}

// see SCENARIOS VU-6: a row whose evidence directory is gone is flagged when read; the row stays.
func TestVU6EvidenceGoneFlaggedAtRead(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	kept, swept := t.TempDir(), filepath.Join(t.TempDir(), "evidence", "1")
	if err := os.MkdirAll(swept, 0o755); err != nil {
		t.Fatal(err)
	}
	record(t, s, clk, vuRun(t, 1, swept))
	record(t, s, clk, vuRun(t, 2, kept))
	record(t, s, clk, vuRun(t, 3, ""))
	if err := os.RemoveAll(swept); err != nil {
		t.Fatal(err)
	}
	got, err := s.VerifyRunsByProject(ctx, project, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("%d rows, want 3", len(got))
	}
	gone := map[string]bool{}
	for _, r := range got {
		gone[r.Head] = r.EvidenceGone
	}
	if diff := cmp.Diff(map[string]bool{"head1": true, "head2": false, vuHead3: false}, gone); diff != "" {
		t.Errorf("EvidenceGone (-want +got):\n%s", diff)
	}
}

// see SCENARIOS VU-8: an incomplete row or a bad limit is ErrInvalid; a failed write is an error and stores nothing.
func TestVU8VerifyRunFailurePaths(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	good := vuRun(t, 1, "")
	for name, mut := range map[string]func(*model.VerifyRun){
		"no project name": func(r *model.VerifyRun) { r.Project = "" },
		"no run":          func(r *model.VerifyRun) { r.RunID = "" },
		"no head":         func(r *model.VerifyRun) { r.Head = "" },
		"bad verdict":     func(r *model.VerifyRun) { r.Verdict = "maybe" },
		"bad feature":     func(r *model.VerifyRun) { r.Features = []model.FeatureResult{{Name: "x", Verdict: "meh"}} },
		"unnamed feature": func(r *model.VerifyRun) { r.Features = []model.FeatureResult{{Verdict: model.FeaturePass}} },
	} {
		r := good
		mut(&r)
		if err := s.RecordVerifyRun(ctx, r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	for _, limit := range []int{0, -1} {
		if _, err := s.VerifyRunsByProject(ctx, project, limit); !errors.Is(err, ErrInvalid) {
			t.Errorf("limit %d: err = %v, want ErrInvalid", limit, err)
		}
	}
	if _, err := s.VerifyRunsByFeature(ctx, project, "", 5); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty feature: err = %v, want ErrInvalid", err)
	}
	if _, err := s.db.ExecContext(ctx, `DROP TABLE verify_runs`); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Minute)
	if err := s.RecordVerifyRun(ctx, good); err == nil {
		t.Error("write into a missing table succeeded, want an error")
	}
}

// see SCENARIOS VU-19: the rows of one run read newest first; another run's rows stay out.
func TestVU19VerifyRunsByRun(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	record(t, s, clk, vuRun(t, 1, ""))
	first := vuRun(t, 2, "")
	record(t, s, clk, first)
	second := first
	second.Head = "head2b"
	record(t, s, clk, second)
	got, err := s.VerifyRunsByRun(ctx, "r-2", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Head != "head2b" || got[1].Head != "head2" {
		t.Fatalf("rows = %+v, want the two rows of r-2, newest first", got)
	}
	if _, err := s.VerifyRunsByRun(ctx, "", 10); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty run err = %v, want ErrInvalid", err)
	}
}
