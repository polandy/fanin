package store

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// budgetKey is what the write budget counts per: one event type of one task (SCENARIOS SQ-22).
type budgetKey struct {
	typ     model.EventType
	project string
	task    model.TaskID
}

// budgetState is the sliding window of one budgetKey.
type budgetState struct {
	// accepted holds the times of the events appended inside the window, oldest first, at most the limit.
	accepted []time.Time
	// dropped counts the events dropped since the last event_suppressed of the key.
	dropped int
	// quietUntil ends the window of the last event_suppressed; drops before it append none.
	quietUntil time.Time
}

func (b budgetState) clone() budgetState {
	b.accepted = append([]time.Time(nil), b.accepted...)
	return b
}

// idle reports whether the state holds nothing a later append at or after now would read.
func (b budgetState) idle(now time.Time, window time.Duration) bool {
	return b.dropped == 0 && now.After(b.quietUntil) &&
		(len(b.accepted) == 0 || !b.accepted[len(b.accepted)-1].After(now.Add(-window)))
}

// eventBudget is the committed budget state of the store. Transactions run one at a time on the one write
// connection, so a Tx stages its changes and Transition applies them only after the commit.
type eventBudget struct {
	mu    sync.Mutex
	keys  map[budgetKey]budgetState
	swept time.Time
	// suppressed counts the dropped events per type since the store opened.
	suppressed map[model.EventType]int64
}

func newEventBudget() *eventBudget {
	return &eventBudget{keys: map[budgetKey]budgetState{}, suppressed: map[model.EventType]int64{}}
}

func (b *eventBudget) state(k budgetKey) budgetState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.keys[k].clone()
}

// apply stores the staged states of a committed transaction and drops idle keys once per window.
func (b *eventBudget) apply(now time.Time, staged map[budgetKey]budgetState, dropped map[model.EventType]int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, st := range staged {
		b.keys[k] = st
	}
	for typ, n := range dropped {
		b.suppressed[typ] += n
	}
	if now.Sub(b.swept) < model.EventBudgetWindow {
		return
	}
	b.swept = now
	for k, st := range b.keys {
		if st.idle(now, model.EventBudgetWindow) {
			delete(b.keys, k)
		}
	}
}

// SuppressedCounts returns how many events the write budget dropped per type since the store opened.
func (s *Store) SuppressedCounts() map[model.EventType]int64 {
	s.budget.mu.Lock()
	defer s.budget.mu.Unlock()
	out := make(map[model.EventType]int64, len(s.budget.suppressed))
	for typ, n := range s.budget.suppressed {
		out[typ] = n
	}
	return out
}

// admit charges ev to the write budget at the transaction time. It reports false when ev is over the budget and
// must not be appended; then it appends the key's event_suppressed once per window.
func (t *Tx) admit(ctx context.Context, ev model.Event) (bool, error) {
	if t.budget == nil || ev.Type.Class() != model.EventClassObservation {
		return true, nil
	}
	k := budgetKey{typ: ev.Type, project: ev.Project, task: ev.TaskID}
	st, ok := t.staged[k]
	if !ok {
		st = t.budget.state(k)
	}
	cut := t.now.Add(-model.EventBudgetWindow)
	keep := 0
	for keep < len(st.accepted) && !st.accepted[keep].After(cut) {
		keep++
	}
	st.accepted = st.accepted[keep:]
	if len(st.accepted) < model.ObservationEventLimit {
		st.accepted = append(st.accepted, t.now)
		t.stage(k, st)
		return true, nil
	}
	st.dropped++
	if t.dropped == nil {
		t.dropped = map[model.EventType]int64{}
	}
	t.dropped[ev.Type]++
	if t.now.Before(st.quietUntil) {
		t.stage(k, st)
		return false, nil
	}
	n := st.dropped
	st.dropped, st.quietUntil = 0, t.now.Add(model.EventBudgetWindow)
	t.stage(k, st)
	_, err := t.AppendEvent(ctx, model.Event{Type: model.EventSuppressed, Project: ev.Project, TaskID: ev.TaskID,
		RunID: ev.RunID, Detail: fmt.Sprintf("%s over the budget of %d per %s: %d dropped; further drops until %s count in the next %s",
			ev.Type, model.ObservationEventLimit, model.EventBudgetWindow, n, st.quietUntil.UTC().Format(time.RFC3339), model.EventSuppressed),
		Attrs: model.Attrs{model.AttrSuppressedType: string(ev.Type), model.AttrDropped: strconv.Itoa(n)}})
	if err != nil {
		return false, fmt.Errorf("store: record the suppressed %s of task %q: %w", ev.Type, ev.TaskID, err)
	}
	return false, nil
}

func (t *Tx) stage(k budgetKey, st budgetState) {
	if t.staged == nil {
		t.staged = map[budgetKey]budgetState{}
	}
	t.staged[k] = st
}
