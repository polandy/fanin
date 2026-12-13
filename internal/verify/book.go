package verify

import (
	"slices"
	"sync"

	"github.com/polandy/fanin/internal/forge"
)

// BookHeads bounds the heads a Book remembers; the oldest goes first.
const BookHeads = 256

// StepStatus is the outcome of one verify entry on a head, posted as fanin/verify/<Name> (SCENARIOS GT-14).
type StepStatus struct {
	Name    string
	State   forge.StatusState
	Summary string
}

type bookKey struct{ project, head string }

type bookEntry struct {
	steps  []StepStatus
	posted bool
}

// Book remembers the verify outcomes of clean heads until fanind posts them on the forge; the zero value is not
// usable, build it with NewBook.
type Book struct {
	mu      sync.Mutex
	entries map[bookKey]*bookEntry
	order   []bookKey
}

// NewBook returns an empty Book.
func NewBook() *Book { return &Book{entries: map[bookKey]*bookEntry{}} }

// Record sets the outcomes of head of project, replacing an earlier record of it, unposted.
func (b *Book) Record(project, head string, steps []StepStatus) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := bookKey{project, head}
	if _, ok := b.entries[k]; ok {
		b.order = slices.DeleteFunc(b.order, func(o bookKey) bool { return o == k })
	}
	b.entries[k] = &bookEntry{steps: slices.Clone(steps)}
	b.order = append(b.order, k)
	for len(b.order) > BookHeads {
		delete(b.entries, b.order[0])
		b.order = b.order[1:]
	}
}

// Unposted returns the outcomes of head of project not posted yet; nil when there are none.
func (b *Book) Unposted(project, head string) []StepStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.entries[bookKey{project, head}]
	if !ok || e.posted {
		return nil
	}
	return slices.Clone(e.steps)
}

// HasUnposted reports whether project has a head whose outcomes are not posted yet.
func (b *Book) HasUnposted(project string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, e := range b.entries {
		if k.project == project && !e.posted {
			return true
		}
	}
	return false
}

// MarkPosted records that the outcomes of head of project are on the forge.
func (b *Book) MarkPosted(project, head string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e, ok := b.entries[bookKey{project, head}]; ok {
		e.posted = true
	}
}

func (b *Book) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.entries)
}
