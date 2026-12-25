package api

import (
	"time"

	"github.com/polandy/fanin/internal/api/wire"
)

// hostLoad adds each host's capacity, used slots, projects and reachability, and remembers when a host was read
// (SCENARIOS UI-9). An unreachable host keeps its load and gets the later of the fleet's and our last read.
func (s *Server) hostLoad(hosts []wire.Host, used map[string]int, now time.Time) []wire.Host {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	for i := range hosts {
		h := &hosts[i]
		h.Projects = []string{}
		h.Capacity = 0
		for _, p := range s.placement() {
			if p.Host == h.Name {
				h.Projects = append(h.Projects, p.Project)
				h.Capacity += p.MaxParallel
			}
		}
		h.Used = used[h.Name]
		h.Reachable = h.Warning == ""
		if h.Reachable {
			s.seen[h.Name] = now
		}
		if s.cfg.HostLoads != nil {
			if l, ok := s.cfg.HostLoads(h.Name); ok {
				h.Load = &l
			}
		}
		if s.cfg.HostIdle != nil {
			if idle, ok := s.cfg.HostIdle(h.Name); ok {
				h.Idle = &idle
			}
		}
		if at, ok := s.seen[h.Name]; ok && (h.LastSeen == nil || at.After(*h.LastSeen)) {
			h.LastSeen = &at
		}
	}
	return hosts
}
