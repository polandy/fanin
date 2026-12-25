package gate

import (
	"fmt"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/forge"
)

// Jobs counts the checks in one phase and says how long the oldest has been in it.
type Jobs struct {
	Count int
	// Oldest is zero when the forge gave no time or the gate has no clock.
	Oldest time.Duration
}

// String renders j as "2 queued, oldest 3m0s" with the phase name.
func (j Jobs) String() string {
	if j.Oldest <= 0 {
		return strconv.Itoa(j.Count)
	}
	return fmt.Sprintf("%d, oldest %s", j.Count, j.Oldest)
}

func (j *Jobs) add(c forge.Check, now time.Time) {
	j.Count++
	if c.UpdatedAt.IsZero() || now.IsZero() {
		return
	}
	j.Oldest = max(j.Oldest, now.Sub(c.UpdatedAt))
}
