package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/storetest"
)

// The calls recWriter records, in order.
const (
	opDeadline = "deadline"
	opWrite    = "write"
	opFlush    = "flush"
)

var errBrokenPipe = errors.New("broken pipe")

// recWriter is a ResponseWriter that records every write, flush and write deadline; failWrite makes Write fail.
type recWriter struct {
	header    http.Header
	status    int
	body      bytes.Buffer
	ops       []string
	deadlines []time.Time
	failWrite error
}

func newRecWriter() *recWriter { return &recWriter{header: http.Header{}} }

func (f *recWriter) Header() http.Header { return f.header }

func (f *recWriter) WriteHeader(code int) {
	if f.status == 0 {
		f.status = code
	}
}

func (f *recWriter) Write(b []byte) (int, error) {
	if f.status == 0 {
		f.status = http.StatusOK
	}
	f.ops = append(f.ops, opWrite)
	if f.failWrite != nil {
		return 0, f.failWrite
	}
	return f.body.Write(b)
}

func (f *recWriter) Flush() { _ = f.FlushError() }

func (f *recWriter) FlushError() error {
	f.ops = append(f.ops, opFlush)
	return nil
}

func (f *recWriter) SetWriteDeadline(t time.Time) error {
	f.ops = append(f.ops, opDeadline)
	f.deadlines = append(f.deadlines, t)
	return nil
}

// streamHandler is the API handler over a store with two tasks, its clock, and the streams counter it reports to.
func streamHandler(t *testing.T, set func(*Config)) (http.Handler, *clock.Manual, *metrics.Streams) {
	t.Helper()
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	seedTasks(t, &env{st: st, clk: clk}, "t1", "t2")
	reg := NewRegistry()
	RegisterBuiltins(reg)
	streams := &metrics.Streams{}
	cfg := Config{Source: st, OwnerToken: ownerToken, Clock: clk, DeadlineClock: clk, Registry: reg, Streams: streams}
	if set != nil {
		set(&cfg)
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h, clk, streams
}

// AC-11: every write and flush of the event stream and of the long-poll wait follows a write deadline of
// now + api.stream_write_timeout, and the stream clears the deadline when it ends.
func TestAC11EveryStreamWriteHasADeadline(t *testing.T) {
	for _, c := range []struct {
		name    string
		path    string
		timeout time.Duration
		want    time.Duration
	}{
		{"AC-11_sse_replay_default_timeout", "/api/v1/events?after=0&limit=1", 0, 30 * time.Second},
		{"AC-11_sse_replay_configured_timeout", "/api/v1/events?after=0&limit=1", 45 * time.Second, 45 * time.Second},
		{"AC-11_wait_answer", "/api/v1/wait?after=0", 45 * time.Second, 45 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, clk, _ := streamHandler(t, func(cfg *Config) { cfg.StreamWriteTimeout = c.timeout })
			w := newRecWriter()
			h.ServeHTTP(w, bearerGet(c.path, ownerToken))
			if w.status != http.StatusOK {
				t.Fatalf("GET %s = %d %s, want 200", c.path, w.status, w.body.String())
			}
			writes := 0
			for i, op := range w.ops {
				if op == opDeadline {
					continue
				}
				writes++
				if i == 0 || w.ops[i-1] != opDeadline {
					t.Fatalf("ops = %v: %s at %d has no write deadline right before it", w.ops, op, i)
				}
			}
			if writes == 0 {
				t.Fatalf("ops = %v, want at least one write", w.ops)
			}
			last := len(w.deadlines) - 1
			if last < 0 || !w.deadlines[last].IsZero() || w.ops[len(w.ops)-1] != opDeadline {
				t.Fatalf("ops = %v, deadlines = %v: want a cleared deadline last", w.ops, w.deadlines)
			}
			for _, d := range w.deadlines[:last] {
				if want := clk.Now().Add(c.want); !d.Equal(want) {
					t.Errorf("deadline = %v, want now + %v = %v", d, c.want, want)
				}
			}
		})
	}
}

// AC-12: a stream whose write fails ends at once and gives its slot back, so the next stream is served.
func TestAC12FailedWriteEndsTheStreamAndFreesTheSlot(t *testing.T) {
	for _, path := range []string{"/api/v1/events?after=0", "/api/v1/wait?after=0"} {
		t.Run("AC-12_"+strings.TrimPrefix(path, "/api/v1/"), func(t *testing.T) {
			h, _, streams := streamHandler(t, func(cfg *Config) { cfg.MaxStreams = 1 })
			for i := range 2 {
				w := newRecWriter()
				w.failWrite = errBrokenPipe
				// ServeHTTP returning at all is the signal: the stream ended on the failed write.
				h.ServeHTTP(w, bearerGet(path, ownerToken))
				if w.status == http.StatusServiceUnavailable {
					t.Fatalf("stream %d = 503: the failed stream before it kept its slot", i+1)
				}
				if len(w.deadlines) == 0 {
					t.Errorf("stream %d set no write deadline before its write", i+1)
				}
			}
			if streams.Open() != 0 || streams.RefusedTotal() != 0 {
				t.Errorf("streams open %d, refused %d; want 0 and 0", streams.Open(), streams.RefusedTotal())
			}
		})
	}
}

// AC-10: api.max_streams (default 32) caps SSE streams and waits together; the next one is a 503 with Retry-After
// naming the key.
func TestAC10StreamCap(t *testing.T) {
	streams := &metrics.Streams{}
	e := newEnvConfig(t, func(c *Config) { c.Streams = streams })
	for range DefaultMaxStreams {
		// openStream returns once the headers arrived, so the handler holds its slot.
		openStream(t, e, "/api/v1/events")
	}
	for _, path := range []string{"/api/v1/events", "/api/v1/wait"} {
		t.Run("AC-10_stream_over_the_cap_"+strings.TrimPrefix(path, "/api/v1/"), func(t *testing.T) {
			got := e.do(t, http.MethodGet, path, ownerToken, nil)
			if got.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("GET %s = %d %s, want 503", path, got.StatusCode, got.Body)
			}
			if ra := got.Header.Get("Retry-After"); ra != "5" {
				t.Errorf("Retry-After = %q, want 5", ra)
			}
			var body wire.ErrorBody
			if err := json.Unmarshal(got.Body, &body); err != nil {
				t.Fatalf("decode %s: %v", got.Body, err)
			}
			if body.Error.Code != wire.CodeBusy || !strings.Contains(body.Error.Message, "api.max_streams") {
				t.Errorf("error = %+v, want busy naming api.max_streams", body.Error)
			}
		})
	}
	if streams.Open() != DefaultMaxStreams || streams.RefusedTotal() != 2 {
		t.Errorf("streams open %d, refused %d; want %d and 2", streams.Open(), streams.RefusedTotal(), DefaultMaxStreams)
	}
}

// AC-11: a writer that takes no write deadline, such as a recorder, is still served.
func TestAC11WriterWithoutDeadlineStillServed(t *testing.T) {
	h, _, _ := streamHandler(t, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, bearerGet("/api/v1/wait?after=0", ownerToken))
	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/v1/wait = %d %s, want 200", rec.Code, rec.Body.String())
	}
}
