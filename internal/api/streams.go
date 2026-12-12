package api

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
)

// Defaults of api.max_streams and api.stream_write_timeout when unset (SCENARIOS AC-10, AC-11).
const (
	DefaultMaxStreams         = 32
	DefaultStreamWriteTimeout = 30 * time.Second
)

// StreamRetryAfter is the Retry-After of a stream refused over the cap.
const StreamRetryAfter = 5 * time.Second

// streamDefaults fills the unset stream bounds of cfg.
func streamDefaults(cfg *Config) {
	cfg.MaxStreams = cmp.Or(cfg.MaxStreams, DefaultMaxStreams)
	cfg.StreamWriteTimeout = cmp.Or(cfg.StreamWriteTimeout, DefaultStreamWriteTimeout)
	cfg.MaxLiveViewers = cmp.Or(cfg.MaxLiveViewers, DefaultMaxLiveViewers)
	if cfg.DeadlineClock == nil {
		cfg.DeadlineClock = clock.Real{}
	}
}

// stream takes a slot of api.max_streams for next and bounds each of its writes with a write deadline; over the
// cap it answers 503 (SCENARIOS AC-10..AC-12).
func (s *Server) stream(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case s.slots <- struct{}{}:
		default:
			s.cfg.Streams.Refused()
			w.Header().Set("Retry-After", strconv.Itoa(int(StreamRetryAfter/time.Second)))
			WriteError(w, http.StatusServiceUnavailable, wire.CodeBusy, fmt.Sprintf(
				"all %d streams of api.max_streams are open; retry later or raise api.max_streams", cap(s.slots)))
			return
		}
		s.cfg.Streams.Opened()
		defer func() {
			<-s.slots
			s.cfg.Streams.Closed()
		}()
		dw := &deadlineWriter{ResponseWriter: w, clk: s.cfg.DeadlineClock, timeout: s.cfg.StreamWriteTimeout}
		next.ServeHTTP(dw, r)
		if err := dw.end(); err != nil {
			s.cfg.Logger.Debug("stream end", "path", r.URL.Path, "err", err)
		}
	})
}

// deadlineWriter sets the connection's write deadline to now + timeout before every write and flush.
type deadlineWriter struct {
	http.ResponseWriter
	clk     clock.Clock
	timeout time.Duration
}

// deadline sets the write deadline; a writer that takes none (a test recorder) is written without one.
func (d *deadlineWriter) deadline() error {
	err := http.NewResponseController(d.ResponseWriter).SetWriteDeadline(d.clk.Now().Add(d.timeout))
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		return fmt.Errorf("set the stream write deadline: %w", err)
	}
	return nil
}

func (d *deadlineWriter) Write(b []byte) (int, error) {
	if err := d.deadline(); err != nil {
		return 0, err
	}
	return d.ResponseWriter.Write(b)
}

// FlushError flushes under a fresh deadline and reports a failed write to the connection.
func (d *deadlineWriter) FlushError() error {
	if err := d.deadline(); err != nil {
		return err
	}
	return http.NewResponseController(d.ResponseWriter).Flush()
}

// end flushes what the handler left under a deadline, then clears the deadline so a reused connection has none.
func (d *deadlineWriter) end() error {
	ferr := d.FlushError()
	if errors.Is(ferr, http.ErrNotSupported) {
		ferr = nil
	}
	cerr := http.NewResponseController(d.ResponseWriter).SetWriteDeadline(time.Time{})
	if errors.Is(cerr, http.ErrNotSupported) {
		cerr = nil
	} else if cerr != nil {
		cerr = fmt.Errorf("clear the stream write deadline: %w", cerr)
	}
	return errors.Join(ferr, cerr)
}

// Flush is FlushError for callers that only know http.Flusher.
func (d *deadlineWriter) Flush() { _ = d.FlushError() }

// Unwrap lets http.ResponseController reach the connection.
func (d *deadlineWriter) Unwrap() http.ResponseWriter { return d.ResponseWriter }
