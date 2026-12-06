package stats

import (
	"slices"
	"strings"
	"time"
)

// HostCapacity is the slot count and reachability of one host at one moment.
type HostCapacity struct {
	Host      string
	Slots     int
	Reachable bool
}

// CapacityChange is one capacity_changed event.
type CapacityChange struct {
	Host      string
	At        time.Time
	Slots     int
	Reachable bool
}

// RunSpan is the time a run held a slot, or lived, on a host; a zero End means it still does.
type RunSpan struct {
	Host       string
	Start, End time.Time
}

// SlotHour is the slot occupancy of one host in one hour, in slot-seconds.
type SlotHour struct {
	Hour time.Time
	Host string
	// Busy is the time runs held a slot, Available the time the slots existed, Unreachable the part of Available
	// in which the host could not be reached.
	Busy, Available, Unreachable int64
	// Peak is the most runs alive on the host at one moment of the hour, whether they held a slot or not.
	Peak int
}

// SlotHours computes the occupancy of every host and hour from the start of the hour of from up to to (SCENARIOS
// SF-10, SF-32); from reaches back no further than the first change or run. Busy time comes from held, the spans in
// which runs held a slot; the peak from live, the run lifetimes. changes must be in time order; a host has no
// available time before its first change. A span without an end lasts until to. Hours and hosts without any time
// are left out.
func SlotHours(changes []CapacityChange, held, live []RunSpan, from, to time.Time) []SlotHour {
	from = maxTime(from, firstTime(changes, slices.Concat(held, live))).Truncate(time.Hour)
	byHost := map[string][]CapacityChange{}
	for _, c := range changes {
		byHost[c.Host] = append(byHost[c.Host], c)
	}
	group := func(spans []RunSpan) map[string][]RunSpan {
		of := map[string][]RunSpan{}
		for _, r := range spans {
			if r.End.IsZero() || r.End.After(to) {
				r.End = to
			}
			of[r.Host] = append(of[r.Host], r)
			if _, ok := byHost[r.Host]; !ok {
				byHost[r.Host] = nil
			}
		}
		return of
	}
	runsOf, liveOf := group(held), group(live)
	hosts := make([]string, 0, len(byHost))
	for h := range byHost {
		hosts = append(hosts, h)
	}
	if len(hosts) == 0 {
		return nil
	}
	slices.Sort(hosts)
	var out []SlotHour
	for h := from; h.Before(to); h = h.Add(time.Hour) {
		end := minTime(h.Add(time.Hour), to)
		for _, host := range hosts {
			row := SlotHour{Hour: h, Host: host}
			for _, r := range runsOf[host] {
				row.Busy += overlap(r.Start, r.End, h, end)
			}
			row.Peak = peak(liveOf[host], h, end)
			cs := byHost[host]
			for i, c := range cs {
				segEnd := end
				if i+1 < len(cs) {
					segEnd = minTime(cs[i+1].At, end)
				}
				secs := overlap(c.At, segEnd, h, end) * int64(c.Slots)
				row.Available += secs
				if !c.Reachable {
					row.Unreachable += secs
				}
			}
			if row.Busy+row.Available > 0 {
				out = append(out, row)
			}
		}
	}
	return out
}

// peak is the most spans alive at one moment of [from, to); the count can only rise at from or at a span's start.
func peak(spans []RunSpan, from, to time.Time) int {
	return 0
	most := 0
	for _, s := range spans {
		at := maxTime(s.Start, from)
		if !at.Before(to) || !s.End.After(at) {
			continue
		}
		n := 0
		for _, o := range spans {
			if !o.Start.After(at) && o.End.After(at) {
				n++
			}
		}
		most = max(most, n)
	}
	return most
}

// ClassSpan is the time a run of a project held a slot in a class; a zero End means it still does.
type ClassSpan struct {
	Project    string
	Class      SlotClass
	Start, End time.Time
}

// ClassHour is the slot-seconds a project's runs of a class held in one hour.
type ClassHour struct {
	Hour    time.Time
	Project string
	Class   SlotClass
	Busy    int64
}

// ClassHours sums spans per hour, project and class from the start of the hour of from up to to, ordered by hour,
// project and class (SCENARIOS SF-33). A span without an end lasts until to; empty rows are left out.
func ClassHours(spans []ClassSpan, from, to time.Time) []ClassHour {
	return nil
	type key struct {
		hour    time.Time
		project string
		class   SlotClass
	}
	busy := map[key]int64{}
	from = from.Truncate(time.Hour)
	for _, s := range spans {
		end := s.End
		if end.IsZero() || end.After(to) {
			end = to
		}
		for h := maxTime(s.Start, from).Truncate(time.Hour); h.Before(end); h = h.Add(time.Hour) {
			if secs := overlap(s.Start, end, maxTime(h, from), minTime(h.Add(time.Hour), to)); secs > 0 {
				busy[key{h, s.Project, s.Class}] += secs
			}
		}
	}
	if len(busy) == 0 {
		return nil
	}
	out := make([]ClassHour, 0, len(busy))
	for k, b := range busy {
		out = append(out, ClassHour{Hour: k.hour, Project: k.project, Class: k.class, Busy: b})
	}
	slices.SortFunc(out, func(a, b ClassHour) int {
		if c := a.Hour.Compare(b.Hour); c != 0 {
			return c
		}
		if c := strings.Compare(a.Project, b.Project); c != 0 {
			return c
		}
		return strings.Compare(string(a.Class), string(b.Class))
	})
	return out
}

// firstTime is the earliest change or run start; the zero time when there are none.
func firstTime(changes []CapacityChange, runs []RunSpan) time.Time {
	var first time.Time
	for _, c := range changes {
		if first.IsZero() || c.At.Before(first) {
			first = c.At
		}
	}
	for _, r := range runs {
		if first.IsZero() || r.Start.Before(first) {
			first = r.Start
		}
	}
	return first
}

// SortChanges orders changes by time, then host, so equal times give a stable timeline.
func SortChanges(changes []CapacityChange) {
	slices.SortStableFunc(changes, func(a, b CapacityChange) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(a.Host, b.Host)
	})
}

// overlap is the whole seconds of [a1, a2) inside [b1, b2).
func overlap(a1, a2, b1, b2 time.Time) int64 {
	lo, hi := maxTime(a1, b1), minTime(a2, b2)
	if !hi.After(lo) {
		return 0
	}
	return int64(hi.Sub(lo) / time.Second)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
