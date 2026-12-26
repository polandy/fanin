package metrics_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/metrics"
)

func ptr[T any](v T) *T { return &v }

// see SCENARIOS LD-9
func TestLD9HostMetrics(t *testing.T) {
	hosts := func() []metrics.HostLoad {
		return []metrics.HostLoad{
			{Host: "a", LoadPerCore: ptr(1.25), MemoryAvailable: ptr(uint64(4096)), Full: true, WouldHold: 2},
			{Host: "b"},
		}
	}
	body := scrapeWith(t, openStore(t), metrics.WithHosts(hosts))
	for _, want := range []string{
		"# TYPE fanin_host_load_per_core gauge", `fanin_host_load_per_core{host="a"} 1.25`,
		"# TYPE fanin_host_memory_available_bytes gauge", `fanin_host_memory_available_bytes{host="a"} 4096`,
		"# TYPE fanin_host_full gauge", `fanin_host_full{host="a"} 1`, `fanin_host_full{host="b"} 0`,
		"# TYPE fanin_host_would_hold_total counter", `fanin_host_would_hold_total{host="a"} 2`, `fanin_host_would_hold_total{host="b"} 0`,
	} {
		if !hasLine(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	for _, absent := range []string{`fanin_host_load_per_core{host="b"}`, `fanin_host_memory_available_bytes{host="b"}`} {
		if strings.Contains(body, absent) {
			t.Errorf("a host without a reading has %q", absent)
		}
	}
	if body := scrapeWith(t, openStore(t)); strings.Contains(body, "fanin_host_") {
		t.Error("host metrics without a source")
	}
}

// see SCENARIOS LD-22: fanin_host_idle_places is the free places of an idle host and 0 for the others.
func TestLD22HostIdlePlaces(t *testing.T) {
	hosts := func() []metrics.HostLoad { return []metrics.HostLoad{{Host: "a", IdlePlaces: 3}, {Host: "b"}} }
	body := scrapeWith(t, openStore(t), metrics.WithHosts(hosts))
	for _, want := range []string{"# TYPE fanin_host_idle_places gauge", `fanin_host_idle_places{host="a"} 3`,
		`fanin_host_idle_places{host="b"} 0`} {
		if !hasLine(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
}
