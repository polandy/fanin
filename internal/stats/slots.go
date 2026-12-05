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

// RunSpan is the time a run held a slot on a host; a zero End means it still does.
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
}

// SlotHours computes the occupancy of every host and hour from the start of the hour of from up to to (SCENARIOS
// SF-10); from reaches back no further than the first change or run. changes must be in time order; a host has no available time before its first change. A run without an
// end lasts until to. Hours and hosts without any time are left out.
func SlotHours(changes []CapacityChange, runs []RunSpan, from, to time.Time) []SlotHour {
	from = maxTime(from, firstTime(changes, runs)).Truncate(time.Hour)
	byHost := map[string][]CapacityChange{}
	for _, c := range changes {
		byHost[c.Host] = append(byHost[c.Host], c)
	}
	runsOf := map[string][]RunSpan{}
	for _, r := range runs {
		if r.End.IsZero() || r.End.After(to) {
			r.End = to
		}
		runsOf[r.Host] = append(runsOf[r.Host], r)
		if _, ok := byHost[r.Host]; !ok {
			byHost[r.Host] = nil
		}
	}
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
