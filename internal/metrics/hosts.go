package metrics

import (
	"bytes"
	"fmt"
)

// HostLoad is what fanind knows of the load of one host; a nil field has no current reading.
type HostLoad struct {
	Host            string
	LoadPerCore     *float64
	MemoryAvailable *uint64
	// Full is the judge's full; unknown is not full.
	Full bool
	// WouldHold counts the starts that went ahead only because no hold is in force.
	WouldHold int64
	// IdlePlaces are the free places while the host is idle with work waiting, else 0 (SCENARIOS LD-22).
	IdlePlaces int
}

// WithHosts adds the load of every host, read from hosts at each scrape (SCENARIOS LD-9).
func WithHosts(hosts func() []HostLoad) Option { return func(o *options) { o.hosts = hosts } }

func writeHosts(w *bytes.Buffer, hosts []HostLoad) {
	fmt.Fprint(w, "# HELP fanin_host_load_per_core 1-minute load of a host per core.\n# TYPE fanin_host_load_per_core gauge\n")
	for _, h := range hosts {
		if h.LoadPerCore != nil {
			fmt.Fprintf(w, "fanin_host_load_per_core{host=%q} %g\n", h.Host, *h.LoadPerCore)
		}
	}
	fmt.Fprint(w, "# HELP fanin_host_memory_available_bytes Available memory of a host.\n"+
		"# TYPE fanin_host_memory_available_bytes gauge\n")
	for _, h := range hosts {
		if h.MemoryAvailable != nil {
			fmt.Fprintf(w, "fanin_host_memory_available_bytes{host=%q} %d\n", h.Host, *h.MemoryAvailable)
		}
	}
	fmt.Fprint(w, "# HELP fanin_host_full 1 while a host is over a limit, 0 with room or without a judgement.\n"+
		"# TYPE fanin_host_full gauge\n")
	for _, h := range hosts {
		full := 0
		if h.Full {
			full = 1
		}
		fmt.Fprintf(w, "fanin_host_full{host=%q} %d\n", h.Host, full)
	}
	fmt.Fprint(w, "# HELP fanin_host_would_hold_total Starts on a host that placement.load: enforce would have held.\n"+
		"# TYPE fanin_host_would_hold_total counter\n")
	for _, h := range hosts {
		fmt.Fprintf(w, "fanin_host_would_hold_total{host=%q} %d\n", h.Host, h.WouldHold)
	}
	fmt.Fprint(w, "# HELP fanin_host_idle_places Free places of a host idle for 15 minutes while work waits there, else 0.\n"+
		"# TYPE fanin_host_idle_places gauge\n")
	for _, h := range hosts {
		fmt.Fprintf(w, "fanin_host_idle_places{host=%q} %d\n", h.Host, h.IdlePlaces)
	}
}
