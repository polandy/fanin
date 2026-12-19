package reload

import (
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// TestReloadMarkerSF41: see SCENARIOS SF-41. A reload that changes a behaviour key records one config marker naming
// the keys; one that changes only stats, metrics or price keys, or nothing, records none.
func TestReloadMarkerSF41(t *testing.T) {
	e := newEnv(t)
	markers := func() []model.Marker {
		t.Helper()
		ms, err := e.st.StatsMarkers(t.Context(), time.Time{}, t0.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return ms
	}
	if _, err := e.svc.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if ms := markers(); len(ms) != 0 {
		t.Fatalf("no change made markers %+v", ms)
	}
	write(t, e.dir, map[string]string{fileAlpha: strings.Replace(alphaYAML, "max_parallel: 1", "max_parallel: 3", 1)})
	if _, err := e.svc.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	ms := markers()
	if len(ms) != 1 || ms[0].Kind != model.MarkerConfig || !strings.Contains(ms[0].Label, "projects.alpha.max_parallel") {
		t.Fatalf("markers = %+v; want one config marker naming projects.alpha.max_parallel", ms)
	}
}

// TestBehaviourKeysSF41: see SCENARIOS SF-41. Keys that only describe the stats and metrics output are no behaviour change.
func TestBehaviourKeysSF41(t *testing.T) {
	for key, want := range map[string]bool{
		"projects.alpha.max_parallel": true, "models": true, "hosts": true, "worker_kinds": true,
		"stats": false, "metrics": false, "prices": false, "telemetry_retention": false, "event_retention": false, "archive_after": false,
		"projects.alpha.color": false,
	} {
		if got := behaviourKey(key); got != want {
			t.Errorf("behaviourKey(%q) = %t; want %t", key, got, want)
		}
	}
}
