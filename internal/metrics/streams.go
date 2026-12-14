package metrics

import "sync/atomic"

// Streams counts the API's open SSE streams and waits and the ones refused over api.max_streams (SCENARIOS AC-10).
// Every method takes a nil receiver.
type Streams struct {
	open, refused atomic.Int64
}

// Opened counts a stream that took a slot.
func (s *Streams) Opened() {
	if s != nil {
		s.open.Add(1)
	}
}

// Closed counts a stream that gave its slot back.
func (s *Streams) Closed() {
	if s != nil {
		s.open.Add(-1)
	}
}

// Refused counts a stream refused over the cap.
func (s *Streams) Refused() {
	if s != nil {
		s.refused.Add(1)
	}
}

// Open is the number of streams holding a slot now.
func (s *Streams) Open() int64 {
	if s == nil {
		return 0
	}
	return s.open.Load()
}

// RefusedTotal is the number of streams refused since the process started.
func (s *Streams) RefusedTotal() int64 {
	if s == nil {
		return 0
	}
	return s.refused.Load()
}

// WithStreams reports the API's stream counts.
func WithStreams(s *Streams) Option { return func(o *options) { o.streams = s } }
