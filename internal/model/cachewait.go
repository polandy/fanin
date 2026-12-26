package model

import (
	"maps"
	"slices"
	"time"
)

// CacheWaitKind says what a run idled on.
type CacheWaitKind string

// The idle waits that can outlive the prompt cache.
const (
	// WaitOwner is a real question open until its answer.
	WaitOwner CacheWaitKind = "owner"
	// WaitCI is a gating stretch that ends with the same run back at work: the idle session is woken.
	WaitCI CacheWaitKind = "ci"
	// WaitBackoff is a requeue gap between a running stretch and the next one.
	WaitBackoff CacheWaitKind = "backoff"
)

// Default and long prompt cache TTLs.
const (
	CacheTTLShort = 5 * time.Minute
	CacheTTLLong  = time.Hour
	// CacheTTLLongName is the config spelling of CacheTTLLong.
	CacheTTLLongName = "1h"
)

// CacheLoss is one run's idle waits and the part of them that outlived the cache TTL (SCENARIOS SF-45).
type CacheLoss struct {
	RunID   RunID
	TaskID  TaskID
	Project string
	Model   string
	// Waits and WaitSeconds count every closed idle wait of the run.
	Waits       int
	WaitSeconds int64
	// Lost counts the waits longer than the TTL; LostKinds names them in order.
	Lost      int
	LostKinds []CacheWaitKind
	// USD estimates the extra cost of the lost waits: the run's mean context per call, rewritten at the cache write
	// price instead of read at the cache read price. Nil when the model has no price or the calls are unknown.
	USD *float64
}

type idleWait struct {
	kind CacheWaitKind
	run  RunID
	at   time.Time
	dur  time.Duration
}

// idleWaits lists the closed idle waits of a task, each attributed to the run that was latest when it began. A
// gating stretch counts only when it wakes that run's session: one ending in a merge or a handover calls none.
func idleWaits(events []Event) []idleWait {
	var (
		out    []idleWait
		open   []openQuestion
		latest RunID
		state  TaskState
		since  time.Time
		ended  = map[RunID]bool{}
	)
	for _, ev := range events {
		switch ev.Type {
		case EventRunStarted:
			latest = ev.RunID
		case EventRunState:
			if ev.Attrs[AttrRunState] == string(RunRolledOver) {
				ended[ev.RunID] = true
			}
		case EventQuestionAsked:
			class := QuestionClass(ev.Attrs[AttrKind])
			if class == "" {
				class = legacyQuestionClass(ev)
			}
			open = append(open, openQuestion{at: ev.At, class: class})
		case EventQuestionAnswered:
			var wait time.Duration
			var real bool
			var asked time.Time
			if i := slices.IndexFunc(open, func(q openQuestion) bool {
				c := QuestionClass(ev.Attrs[AttrKind])
				return c == "" || q.class == c
			}); i >= 0 {
				asked = open[i].at
			}
			if open, wait, real = closeQuestion(ev, open); real && latest != "" {
				out = append(out, idleWait{WaitOwner, latest, asked, wait})
			}
		case EventTaskState:
			if latest != "" && !since.IsZero() {
				switch {
				case state == TaskGating && ev.To == TaskRunning && !ended[latest]:
					out = append(out, idleWait{WaitCI, latest, since, ev.At.Sub(since)})
				case state == TaskQueued && ev.To == TaskRunning:
					out = append(out, idleWait{WaitBackoff, latest, since, ev.At.Sub(since)})
				}
			}
			state, since = ev.To, ev.At
		}
	}
	return out
}

// CacheLosses reports, per run with an idle wait, the waits longer than ttl and an estimate of what rewriting the
// cache cost at the model's list price (SCENARIOS SF-45). Waits still open count nothing.
func CacheLosses(in Input, ttl time.Duration, prices CostTable) []CacheLoss {
	return cacheLosses(in, ttl, prices, func(idleWait) bool { return true })
}

func cacheLosses(in Input, ttl time.Duration, prices CostTable, keep func(idleWait) bool) []CacheLoss {
	waits := slices.DeleteFunc(idleWaits(in.Events), func(w idleWait) bool { return !keep(w) })
	byRun := map[RunID]*CacheLoss{}
	lost := map[RunID][]idleWait{}
	var order []RunID
	for _, w := range waits {
		l := byRun[w.run]
		if l == nil {
			l = &CacheLoss{RunID: w.run, TaskID: in.Task}
			byRun[w.run] = l
			order = append(order, w.run)
		}
		l.Waits++
		l.WaitSeconds += int64(w.dur / time.Second)
		if w.dur > ttl {
			l.Lost++
			l.LostKinds = append(l.LostKinds, w.kind)
			lost[w.run] = append(lost[w.run], w)
		}
	}
	var out []CacheLoss
	for _, id := range order {
		l := byRun[id]
		for _, e := range in.Events {
			if l.Project == "" && e.Project != "" {
				l.Project = e.Project
			}
		}
		count, calls, mdl := runContext(in.Ledger, id)
		l.Model = mdl
		l.USD = lostCost(l.Model, count, calls, prices, lost[id])
		out = append(out, *l)
	}
	return out
}

// runContext sums the run's ledger rows; the model is the one with the most billable tokens.
func runContext(ledger []LedgerRow, id RunID) (TokenCount, int64, string) {
	var total TokenCount
	var calls int64
	byModel := map[string]int64{}
	for _, r := range ledger {
		if r.RunID != id {
			continue
		}
		total = total.Add(r.Count)
		calls += r.Calls
		byModel[r.Model] += r.Count.Billable()
	}
	best := ""
	for _, m := range slices.Sorted(maps.Keys(byModel)) {
		if best == "" || byModel[m] > byModel[best] {
			best = m
		}
	}
	return total, calls, best
}

// lostCost prices the lost waits of one run; no lost wait costs 0, unknown calls or a missing price cost nil.
func lostCost(name string, c TokenCount, calls int64, prices CostTable, lost []idleWait) *float64 {
	sum := 0.0
	if len(lost) == 0 {
		return &sum
	}
	if calls <= 0 {
		return nil
	}
	ctx := float64(c.CacheCreation+c.CacheRead) / float64(calls)
	for _, w := range lost {
		p, ok := prices.PriceAt(name, w.at)
		if !ok {
			return nil
		}
		sum += ctx * (p.CacheWrite - p.CacheRead) / perMillion
	}
	return &sum
}

// CacheLossSum is the cache losses of many runs added up.
type CacheLossSum struct {
	RunsWithWaits, RunsLost, Waits, Lost int
	WaitSeconds                          int64
	// ByKind counts the lost waits by kind; nil without any.
	ByKind map[CacheWaitKind]int
	// USD is the estimate over the priced runs; Unpriced counts the lost runs it leaves out.
	USD      float64
	Unpriced int
}

// SumCacheLosses adds the rows up.
func SumCacheLosses(rows []CacheLoss) CacheLossSum {
	var s CacheLossSum
	for _, r := range rows {
		s.RunsWithWaits++
		s.Waits += r.Waits
		s.Lost += r.Lost
		s.WaitSeconds += r.WaitSeconds
		if r.Lost == 0 {
			continue
		}
		s.RunsLost++
		for _, k := range r.LostKinds {
			if s.ByKind == nil {
				s.ByKind = map[CacheWaitKind]int{}
			}
			s.ByKind[k]++
		}
		if r.USD == nil {
			s.Unpriced++
		} else {
			s.USD += *r.USD
		}
	}
	return s
}

// CacheLossesIn is CacheLosses over the waits that ended in (from, to].
func CacheLossesIn(in Input, ttl time.Duration, prices CostTable, from, to time.Time) []CacheLoss {
	return cacheLosses(in, ttl, prices, func(w idleWait) bool {
		end := w.at.Add(w.dur)
		return end.After(from) && !end.After(to)
	})
}
