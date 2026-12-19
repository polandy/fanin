package runtime

import (
	"context"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// DefaultAckWait is how long a worker has to acknowledge fanin's text before it is re-sent, and the re-send before
// it is a stall (SCENARIOS AW-62).
const DefaultAckWait = 5 * time.Minute

// The log messages of the acknowledgement check.
const (
	AckedLog       = "message acknowledged"
	AckResentLog   = "message re-sent, no acknowledgement"
	AckUnreadLog   = "acknowledgement unreadable, looking again"
	AckResendFails = "re-send of an unacknowledged message failed"
)

// Acks reads a run's newest liveness beat, a heartbeat or a tool call; *store.Store is the real one (SCENARIOS OB-16).
type Acks interface {
	LastSeen(ctx context.Context, run model.RunID, kinds ...model.TelemetryKind) (time.Time, bool, error)
}

// AckCheck follows whether a worker acknowledged fanin's last pasted text: a beat at or after the send. One observer
// owns it; a nil Acks checks nothing (SCENARIOS AW-62).
type AckCheck struct {
	Acks Acks
	Wait time.Duration
	// sends is the paste count last seen, sentAt the time of that paste and waitFrom the caller's now when it was
	// seen; open says it waits for its beat.
	sends    int
	sentAt   time.Time
	waitFrom time.Time
	open     bool
	resent   bool
}

// Look checks the last paste at now, on the caller's own time scale (hc counts heartbeats): sent answers the
// runtime's paste count and the last paste's clock time, resend pastes the text again. It re-sends once when Wait
// passed without a beat since the paste was first seen and reports true once, when the re-send also went
// unacknowledged for Wait or failed. A run without any beat, or an unreadable beat, is no verdict.
func (c *AckCheck) Look(ctx context.Context, h RunHandle, now time.Time, sent func() (int, time.Time),
	resend func(context.Context) error, log *slog.Logger) bool {
	if c.Acks == nil {
		return false
	}
	if n, at := sent(); n != c.sends {
		c.sends, c.sentAt, c.waitFrom, c.open, c.resent = n, at, now, true, false
	}
	if !c.open {
		return false
	}
	log = log.With("task_id", h.TaskID, "run_id", h.RunID, "project", h.Project, "agent", h.Agent)
	beat, ok, err := c.Acks.LastSeen(ctx, h.RunID)
	if err != nil {
		log.WarnContext(ctx, AckUnreadLog, "error", err)
		return false
	}
	if !ok {
		return false
	}
	if !beat.Before(c.sentAt) {
		c.open = false
		log.DebugContext(ctx, AckedLog)
		return false
	}
	if now.Sub(c.waitFrom) < c.Wait {
		return false
	}
	if c.resent {
		c.open = false
		return true
	}
	err = resend(ctx)
	c.sends, c.sentAt = sent()
	c.waitFrom = now
	if err != nil {
		c.open = false
		log.WarnContext(ctx, AckResendFails, "error", err)
		return true
	}
	c.resent = true
	log.InfoContext(ctx, AckResentLog, "waited", c.Wait)
	return false
}
