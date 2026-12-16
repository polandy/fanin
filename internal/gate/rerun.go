package gate

import (
	"time"

	"github.com/polandy/fanin/internal/forge"
)

// EarlierRed is a red CI verdict recorded for Head at At.
type EarlierRed struct {
	Head string
	At   time.Time
}

// staleRed reports whether every failed check of bad ran no later than a red CI verdict recorded on head.
func (t Target) staleRed(head string, bad []forge.Check) bool {
	var at time.Time
	for _, e := range t.EarlierReds {
		if e.Head == head && e.At.After(at) {
			at = e.At
		}
	}
	if at.IsZero() || len(bad) == 0 {
		return false
	}
	for _, c := range bad {
		ran := c.UpdatedAt
		if ran.IsZero() || ran.After(at) {
			return false
		}
	}
	return true
}
