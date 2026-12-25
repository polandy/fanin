package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
)

// FullNoteAfter is how long a host is full, with a task waiting for it, before the owner gets a note (LD-8).
const FullNoteAfter = 30 * time.Minute

// fullNoteKey keys the note of a host for the notify queue.
const fullNoteKey = "host_full:"

// fullNote is a note the keeper owes the owner.
type fullNote struct {
	host  string
	since time.Time
	note  notify.Note
}

// noteFull sends one note for each host that has been without room for FullNoteAfter while it holds a task, with
// placement.load enforce. A host that has room again may get a note again. A note that cannot be sent is tried again on
// the next tick; one that was sent is never sent again for the same time without room.
func (k *hostLoads) noteFull(ctx context.Context) {
	for _, n := range k.dueNotes() {
		if k.d.Notify == nil {
			return
		}
		if err := k.d.Notify.Notify(ctx, n.note); err != nil {
			k.d.Log.ErrorContext(ctx, "fanind: the note of a full host is not sent; it is tried again on the next tick",
				"host", n.host, "err", err)
			continue
		}
		k.mu.Lock()
		if e := k.entry(n.host); e.fullSince.Equal(n.since) {
			e.noted = true
		}
		k.mu.Unlock()
	}
}

// dueNotes updates when each host was last without room and returns the notes that are due.
func (k *hostLoads) dueNotes() []fullNote {
	cfg, now := k.d.Config.Current(), k.d.Clock.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []fullNote
	for _, host := range slices.Sorted(maps.Keys(k.hosts)) {
		e := k.hosts[host]
		v := e.explain(k.judged(cfg, host, e).Judge(now))
		if v.State == model.HostLoadRoom {
			e.fullSince, e.noted = time.Time{}, false
			continue
		}
		if e.fullSince.IsZero() {
			e.fullSince = now
		}
		waiting := e.waiting(now)
		if cfg.Placement.Load != config.PlacementEnforce || e.noted || now.Sub(e.fullSince) < FullNoteAfter || len(waiting) == 0 {
			continue
		}
		out = append(out, fullNote{host: host, since: e.fullSince, note: notify.Note{
			Text: fullNoteText(host, int(now.Sub(e.fullSince)/time.Minute), v.State, v.Words(), waiting),
			Key:  fullNoteKey + host, State: e.fullSince.UTC().Format(time.RFC3339)}})
	}
	return out
}

// waiting are the tasks e held within the settling time, by id.
func (e *hostEntry) waiting(now time.Time) []string {
	var out []string
	for _, id := range slices.Sorted(maps.Keys(e.held)) {
		if now.Sub(e.held[id].seen) <= hostload.SettleTime {
			out = append(out, string(id))
		}
	}
	return out
}

// fullNoteText is the note of host without room for mins minutes in state, its verdict in words, while waiting wait.
func fullNoteText(host string, mins int, state model.HostLoadState, words string, waiting []string) string {
	was := "has been full"
	if state == model.HostLoadUnknown {
		was = "has had no usable load reading"
	}
	tasks := fmt.Sprintf("%d tasks wait", len(waiting))
	if len(waiting) == 1 {
		tasks = "1 task waits"
	}
	return fmt.Sprintf("host %s %s for %d min (%s); %s for it: %s. Load from outside fanin does not clear by waiting.",
		host, was, mins, words, tasks, strings.Join(waiting, ", "))
}
