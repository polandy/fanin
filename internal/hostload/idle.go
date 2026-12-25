package hostload

import (
	"cmp"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// IdleAfter is how long a host has free places while work waits there before fanind records it (SCENARIOS LD-22).
const IdleAfter = 15 * time.Minute

// IdleTask is one queued task that may run on a host. Wait is its published wait, nil when nothing holds it.
type IdleTask struct {
	ID      model.TaskID
	Project string
	// Queued is since when the task waits.
	Queued time.Time
	Wait   *model.Waiting
}

// IdleHost is what the idle rule reads of one host (docs/dev/spec/placement.md, The idle watch).
type IdleHost struct {
	MaxWorkers int
	// Slots counts the runs on the host that hold a slot.
	Slots int
	// Open is false for a host that takes no start: not up, or full or unknown by load while placement.load watches.
	Open bool
	// Projects holds, for each project that lists the host, its queued tasks allowed there in the scheduler's pick
	// order.
	Projects [][]IdleTask
}

// IdleKey is a cause: the kind of a wait and its root task, empty without one.
type IdleKey struct {
	Kind model.WaitKind
	Root model.TaskID
}

// IdleCause is the free places and waiting work of a host and the key that holds the most of that work back.
type IdleCause struct {
	Free, Waiting int
	Key           IdleKey
	// Behind counts the waiting tasks whose wait has Key.
	Behind int
	// First is the first task of a project whose wait has Key, the one of them that waits longest.
	First IdleTask
}

// Wait is the published wait of the cause's first task; the zero wait of kind ready without one.
func (c IdleCause) Wait() model.Waiting {
	if c.First.Wait == nil {
		return model.Waiting{Kind: model.WaitReady}
	}
	return *c.First.Wait
}

// Free is the free places of h: its max_workers less the runs that hold a slot, zero on a host that takes no start.
func (h IdleHost) Free() int {
	if !h.Open {
		return 0
	}
	return max(h.MaxWorkers-h.Slots, 0)
}

// KeyOf is the cause key of t's wait; a task without a wait is ready.
func KeyOf(t IdleTask) IdleKey {
	if t.Wait == nil {
		return IdleKey{Kind: model.WaitReady}
	}
	return IdleKey{Kind: t.Wait.Kind, Root: t.Wait.Root}
}

// Idle is the cause of h, and whether h has free places while work waits there (SCENARIOS LD-22, LD-23). Each project's
// first task names a key; the key with the most waiting tasks wins, on a tie the one whose first task waits longest,
// then the lower task ID.
func Idle(h IdleHost) (IdleCause, bool) {
	c := IdleCause{Free: h.Free()}
	counts := map[IdleKey]int{}
	for _, tasks := range h.Projects {
		for _, t := range tasks {
			counts[KeyOf(t)]++
			c.Waiting++
		}
	}
	found := false
	for _, tasks := range h.Projects {
		if len(tasks) == 0 {
			continue
		}
		first := tasks[0]
		k := KeyOf(first)
		if !found || better(counts[k], first, c.Behind, c.First) {
			c.Key, c.Behind, c.First, found = k, counts[k], first, true
		}
	}
	return c, c.Free > 0 && c.Waiting > 0
}

// better reports whether a first task t with n tasks behind its key beats the best so far.
func better(n int, t IdleTask, bestN int, best IdleTask) bool {
	return cmp.Or(cmp.Compare(bestN, n), t.Queued.Compare(best.Queued), cmp.Compare(t.ID, best.ID)) < 0
}
