package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const (
	refV1 = "v1 abc"
	refV2 = "v2 def"
)

// TestStatsMarkersSF38: see SCENARIOS SF-38. A marker without a time takes the store clock; the list is a window
// (from, to] oldest first; an unknown kind or an empty label is refused; an unknown ID is ErrNotFound.
func TestStatsMarkersSF38(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	first, err := s.AddStatsMarker(ctx, model.Marker{Kind: model.MarkerManual, Label: "soft task cap"})
	if err != nil {
		t.Fatal(err)
	}
	if !first.At.Equal(t0) || first.ID == 0 {
		t.Errorf("first = %+v; want At %v and an ID", first, t0)
	}
	clk.Advance(time.Hour)
	second, err := s.AddStatsMarker(ctx, model.Marker{Kind: model.MarkerConfig, Label: "max_parallel", At: t0.Add(30 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.StatsMarkers(ctx, time.Time{}, t0.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]model.Marker{first, second}, all); diff != "" {
		t.Errorf("markers (-want +got):\n%s", diff)
	}
	inRange, err := s.StatsMarkers(ctx, t0, t0.Add(time.Hour))
	if err != nil || len(inRange) != 1 || inRange[0].ID != second.ID {
		t.Errorf("(t0, t0+1h] = %+v, %v; want only the second", inRange, err)
	}
	got, err := s.StatsMarker(ctx, second.ID)
	if err != nil || got != second {
		t.Errorf("StatsMarker = %+v, %v; want %+v", got, err, second)
	}
	if _, err := s.StatsMarker(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown ID err = %v; want ErrNotFound", err)
	}
	for _, bad := range []model.Marker{{Kind: "deploy", Label: "x"}, {Kind: model.MarkerManual, Label: " "}} {
		if _, err := s.AddStatsMarker(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("AddStatsMarker(%+v) err = %v; want ErrInvalid", bad, err)
		}
	}
}

// TestEnsureReleaseMarkerSF40: see SCENARIOS SF-40. A new build ref makes a release marker at the store clock; the
// same ref again makes none; going back to an earlier ref is a change and makes one.
func TestEnsureReleaseMarkerSF40(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	for i, step := range []struct {
		ref  string
		want bool
	}{{refV1, true}, {refV1, false}, {refV2, true}, {refV1, true}} {
		clk.Advance(time.Minute)
		added, err := s.EnsureReleaseMarker(ctx, step.ref, "fanind "+step.ref)
		if err != nil || added != step.want {
			t.Fatalf("step %d (%s): added = %t, %v; want %t", i, step.ref, added, err, step.want)
		}
	}
	ms, err := s.StatsMarkers(ctx, time.Time{}, clk.Now())
	if err != nil || len(ms) != 3 {
		t.Fatalf("markers = %+v, %v; want 3", ms, err)
	}
	for _, m := range ms {
		if m.Kind != model.MarkerRelease {
			t.Errorf("marker %+v: kind = %q; want release", m, m.Kind)
		}
	}
	if ms[0].Label != "fanind v1 abc" {
		t.Errorf("label = %q", ms[0].Label)
	}
}
