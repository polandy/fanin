package sched

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/quota"
)

// usageBoard is the last usage reading of each kind, copied off the loop for the stats cost answer.
type usageBoard struct {
	mu    sync.Mutex
	reads map[string]model.UsageReading
}

// UsageReadings answers the last usage reading of each worker kind the scheduler read, by kind (SCENARIOS SF-58).
func (s *Scheduler) UsageReadings() []model.UsageReading {
	s.queueView.usage.mu.Lock()
	defer s.queueView.usage.mu.Unlock()
	out := slices.Collect(maps.Values(s.queueView.usage.reads))
	slices.SortFunc(out, func(a, b model.UsageReading) int { return strings.Compare(a.Kind, b.Kind) })
	return out
}

// publishUsage stores kind's reading taken at at; an unknown one carries no windows.
func (s *Scheduler) publishUsage(kind string, r quota.Reading, unknown bool, at time.Time) {
	v := model.UsageReading{Kind: kind, At: at, Unknown: unknown, Windows: []model.UsageWindow{}}
	if !unknown {
		for _, w := range r.Windows {
			v.Windows = append(v.Windows, model.UsageWindow{Name: w.Name, UsedPct: w.UsedPct, ResetsAt: w.ResetsAt,
				Model: w.Model})
		}
	}
	s.queueView.usage.mu.Lock()
	defer s.queueView.usage.mu.Unlock()
	if s.queueView.usage.reads == nil {
		s.queueView.usage.reads = map[string]model.UsageReading{}
	}
	s.queueView.usage.reads[kind] = v
}
