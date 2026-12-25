package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/sched"
)

// Choose is the host of hosts with the lowest charged load (sched.LoadWatch): of those with room when one has it, else
// of those that admit a start of class, else of those with a reading. It names none with placement.load off and when
// no host has a reading.
func (k *hostLoads) Choose(ctx context.Context, hosts []string, picking map[string]int,
	class hostload.Class) (sched.LoadChoice, error) {
	cfg := k.d.Config.Current()
	if !cfg.Placement.Watches() {
		return sched.LoadChoice{}, nil
	}
	workers, err := k.liveWorkers(ctx, cfg)
	if err != nil {
		return sched.LoadChoice{}, fmt.Errorf("choose among the hosts %s by their load: %w", strings.Join(hosts, ", "), err)
	}
	now := k.d.Clock.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	loads := make([]hostload.Load, len(hosts))
	for i, host := range hosts {
		e := k.entry(host)
		e.workers = workers[host]
		l := k.judged(cfg, host, e)
		// A start that waits for its picker is charged as if it were made now.
		l.Workers += picking[host]
		l.Starts = slices.Concat(l.Starts, slices.Repeat([]hostload.Start{{At: now}}, picking[host]))
		loads[i] = l
	}
	best := hostload.Choose(loads, now)
	if best < 0 && class != hostload.ClassOrdinary {
		best = hostload.ChooseFor(loads, class, now)
	}
	if best < 0 {
		best = hostload.LeastLoaded(loads, now)
	}
	if best < 0 {
		return sched.LoadChoice{}, nil
	}
	out := sched.LoadChoice{Host: hosts[best], Others: map[string]sched.PlaceReason{}}
	bestLoad, _ := loads[best].PerCore(now)
	for i, host := range hosts {
		if i == best {
			continue
		}
		if a := loads[i].Admit(hostload.ClassOrdinary, now); !a.Start {
			out.Others[host] = sched.LoadReason(host, k.entry(host).explain(a.Verdict))
			continue
		}
		load, _ := loads[i].PerCore(now)
		out.Others[host] = sched.PlaceReason{Kind: sched.PlaceNotBest, Text: fmt.Sprintf("%s has load %.2f per core and %d live, %s has %.2f and %d",
			host, load, loads[i].Workers, hosts[best], bestLoad, loads[best].Workers)}
	}
	return out, nil
}
