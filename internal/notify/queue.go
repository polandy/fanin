package notify

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

// Backoff between two sends of a note that failed: it doubles from the minimum up to the maximum.
const (
	QueueBackoffMin = 5 * time.Second
	QueueBackoffMax = 5 * time.Minute
)

// Queue delivers notes to inner in the background: Notify only enqueues, so a down channel never blocks the
// caller; a failed send is logged and retried with backoff until it succeeds. A repeat of a Key and State already
// queued is dropped.
type Queue struct {
	inner Notifier
	clock clock.Clock
	log   *slog.Logger

	mu    sync.Mutex
	items []Note
	last  map[string]string
	wake  chan struct{}
}

// NewQueue returns a Queue over inner; log may be nil. Run starts the delivery.
func NewQueue(inner Notifier, log *slog.Logger, opts ...Option) *Queue {
	if log == nil {
		log = slog.Default()
	}
	return &Queue{inner: inner, clock: newOptions(opts).clock, log: log, last: map[string]string{}, wake: make(chan struct{}, 1)}
}

// Notify queues n and returns at once; a repeat of the same open item and state is not queued again.
func (q *Queue) Notify(_ context.Context, n Note) error {
	q.mu.Lock()
	if n.Key != "" {
		if s, ok := q.last[n.Key]; ok && s == n.State {
			q.mu.Unlock()
			return nil
		}
		q.last[n.Key] = n.State
	}
	q.items = append(q.items, n)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return nil
}

// Run delivers the queued notes in order until ctx ends.
func (q *Queue) Run(ctx context.Context) {
	for {
		n, ok := q.next()
		if !ok {
			select {
			case <-q.wake:
				continue
			case <-ctx.Done():
				return
			}
		}
		if !q.deliver(ctx, n) {
			return
		}
		q.pop()
	}
}

func (q *Queue) next() (Note, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return Note{}, false
	}
	return q.items[0], true
}

func (q *Queue) pop() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.items = q.items[1:]
}

// deliver sends n until it succeeds; it reports false when ctx ended first.
func (q *Queue) deliver(ctx context.Context, n Note) bool {
	delay := QueueBackoffMin
	for {
		err := q.inner.Notify(ctx, n)
		if err == nil || errors.Is(err, ErrForeignRecipient) {
			if err != nil {
				q.log.ErrorContext(ctx, "notify: note refused", "project", n.Project, "task_id", n.TaskID, "err", err)
			}
			return true
		}
		q.log.ErrorContext(ctx, "notify: send failed; retrying", "project", n.Project, "task_id", n.TaskID,
			"retry_in", delay, "err", err)
		select {
		case <-q.clock.After(delay):
		case <-ctx.Done():
			return false
		}
		delay = min(2*delay, QueueBackoffMax)
	}
}
