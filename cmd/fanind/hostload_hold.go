package main

import (
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
)

// Holds reports whether a start the judge does not admit waits (sched.LoadWatch): placement.load enforce.
func (k *hostLoads) Holds() bool {
	return k.d.Config.Current().Placement.Load == config.PlacementEnforce
}

// charged is l with the starts in picking booked at now, each with the pass its class would use.
func charged(l hostload.Load, picking []hostload.Class, now time.Time) hostload.Load {
	l.Starts = slices.Clone(l.Starts)
	for _, c := range picking {
		l.Starts = append(l.Starts, hostload.Start{At: now, Passed: l.Admit(c, now).Passes})
		l.Workers++
	}
	return l
}

// aged adds the age of the last reading to an unknown verdict that names a field the reading lacks (LD-5).
func (e *hostEntry) aged(v hostload.Verdict, now time.Time) hostload.Verdict {
	if v.State == model.HostLoadUnknown && v.Measure != model.HostMeasureReading && !e.lastAt.IsZero() {
		v.Reason = fmt.Sprintf("%s; the reading is %s old", v.Reason, now.Sub(e.lastAt).Round(time.Second))
	}
	return v
}

// ahead counts the tasks of top-ranked projects that e holds and serves before task of p, a task of a normal project
// outside the fix lane (LD-18).
func (k *hostLoads) ahead(cfg config.Config, e *hostEntry, task model.Task, p config.Project, now time.Time) int {
	if task.FixLane || p.Rank == model.RankTop {
		return 0
	}
	n := 0
	for id, h := range e.held {
		if q, ok := cfg.Project(h.project); ok && id != task.ID && q.Rank == model.RankTop && now.Sub(h.seen) <= hostload.SettleTime {
			n++
		}
	}
	return n
}

func (k *hostLoads) ask(a *askedStart) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked = a
}
