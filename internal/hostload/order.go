package hostload

import (
	"cmp"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// NearLoad is the difference in load per core up to which two hosts count as equally loaded.
const NearLoad = 0.1

// loadRounding keeps a difference of exactly NearLoad near in floating point.
const loadRounding = 1e-9

// Waiter is a task that waits for a slot of a host.
type Waiter struct {
	Project string
	Task    string
	Rank    model.ProjectRank
	FixLane bool
	// Since is when the task began to wait.
	Since time.Time
}

// Offers is the order in which waiting starts are served: one offer per project, the fix lane first, then the
// top-ranked projects, then the others, each by longest waiting. The waiters of a project come in its pick order.
func Offers(waiters []Waiter) []Waiter {
	var out []Waiter
	for _, w := range waiters {
		i := slices.IndexFunc(out, func(o Waiter) bool { return o.Project == w.Project })
		switch {
		case i < 0:
			out = append(out, w)
		case w.FixLane && !out[i].FixLane:
			out[i] = w
		}
	}
	slices.SortFunc(out, func(a, b Waiter) int {
		return cmp.Or(a.tier()-b.tier(), a.Since.Compare(b.Since), cmp.Compare(a.Project, b.Project))
	})
	return out
}

func (w Waiter) tier() int {
	switch {
	case w.FixLane:
		return 0
	case w.Rank == model.RankTop:
		return 1
	}
	return 2
}

// Choose is the index of the host an ordinary start goes to, or -1 when none takes it: the lowest charged load per
// core; among those within NearLoad of it the fewest live workers; then the first of the list.
func Choose(hosts []Load, now time.Time) int { return ChooseFor(hosts, ClassOrdinary, now) }

// ChooseFor is Choose for a start of class: among the hosts that admit it, by charged load per core; one without a
// reading only when no admitting host has one.
func ChooseFor(hosts []Load, class Class, now time.Time) int {
	if i := pickOf(hosts, func(h Load) (float64, bool) {
		if !h.Admit(class, now).Start {
			return 0, false
		}
		return h.PerCore(now)
	}); i >= 0 {
		return i
	}
	return pickOf(hosts, func(h Load) (float64, bool) { return 0, h.Admit(class, now).Start })
}

// LeastLoaded is Choose among the hosts that have a load reading, with room or not; -1 when none has one.
func LeastLoaded(hosts []Load, now time.Time) int {
	return pickOf(hosts, func(h Load) (float64, bool) { return h.PerCore(now) })
}

// PerCore is the charged load per core at now; ok is false without a reading that still counts and has it.
func (h Load) PerCore(now time.Time) (load float64, ok bool) {
	if !h.State.fresh(now) {
		return 0, false
	}
	g, missing := loadGauge(h.State.reading, h.unsettled(now))
	return g.value, missing == ""
}

// pickOf is the tie-break among the hosts for which load answers ok.
func pickOf(hosts []Load, load func(Load) (float64, bool)) int {
	type option struct {
		index, workers int
		load           float64
	}
	var options []option
	for i, h := range hosts {
		if v, ok := load(h); ok {
			options = append(options, option{index: i, workers: h.Workers, load: v})
		}
	}
	if len(options) == 0 {
		return -1
	}
	lowest := slices.MinFunc(options, func(a, b option) int { return cmp.Compare(a.load, b.load) }).load
	near := slices.DeleteFunc(options, func(o option) bool { return o.load-lowest > NearLoad+loadRounding })
	return slices.MinFunc(near, func(a, b option) int { return a.workers - b.workers }).index
}
