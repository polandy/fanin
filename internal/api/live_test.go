package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	liveTask     = "t1"
	liveRun      = "r1"
	liveRunToken = "run-secret"
	livePath     = "/api/v1/tasks/" + liveTask + "/live"
)

// fakeScreens counts its reads and answers the current text or error; each read is signalled on reads.
type fakeScreens struct {
	mu    sync.Mutex
	n     int
	text  string
	err   error
	runs  []model.RunID
	reads chan int
}

func newFakeScreens(text string) *fakeScreens {
	return &fakeScreens{text: text, reads: make(chan int, 64)}
}

func (f *fakeScreens) Screen(_ context.Context, project string, run model.Run) (string, error) {
	f.mu.Lock()
	f.n++
	n, text, err := f.n, f.text, f.err
	f.runs = append(f.runs, run.ID)
	f.mu.Unlock()
	f.reads <- n
	if project != projAlpha {
		return "", errors.New("wrong project " + project)
	}
	return text, err
}

func (f *fakeScreens) set(text string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.text, f.err = text, err
}

func (f *fakeScreens) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

// fakeTicker is one live view's ticker: the test sends each tick, stop closes stopped.
type fakeTicker struct {
	ticks   chan time.Time
	stopped chan struct{}
}

// fakeTickers hands each opened live view its own fakeTicker on opened.
type fakeTickers struct{ opened chan *fakeTicker }

func newFakeTickers() *fakeTickers { return &fakeTickers{opened: make(chan *fakeTicker, 8)} }

func (f *fakeTickers) ticker(context.Context) (<-chan time.Time, func()) {
	ft := &fakeTicker{ticks: make(chan time.Time), stopped: make(chan struct{})}
	f.opened <- ft
	return ft.ticks, func() { close(ft.stopped) }
}

// liveEnv is an API over a store file with task t1 running r1 in pane p1, the fake screens and tickers.
type liveEnv struct {
	*env
	screens *fakeScreens
	tickers *fakeTickers
	wc      *storetest.WriteCount
	runsDir string
}

func newLiveEnv(t *testing.T, set func(*Config)) *liveEnv {
	t.Helper()
	clk := clock.NewManual(t0)
	path := storetest.Path(t)
	wc := storetest.NewWriteCount(t, path)
	st := storetest.OpenFile(t, path, clk, wc.Hook)
	le := &liveEnv{screens: newFakeScreens("hello\n"), tickers: newFakeTickers(), wc: wc, runsDir: t.TempDir()}
	reg := NewRegistry()
	RegisterBuiltins(reg)
	cfg := Config{Source: st, OwnerToken: ownerToken, Clock: clk, Registry: reg, Projects: fixed(configured),
		Screens: le.screens, LiveTicker: le.tickers.ticker, RunsDir: le.runsDir}
	if set != nil {
		set(&cfg)
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	le.env = &env{st: st, clk: clk, srv: srv, reg: reg}
	le.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: liveTask, Project: projAlpha, Title: titleFirst, Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, liveTask, model.TaskRunning, "dispatched"); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: liveRun, TaskID: liveTask, Number: 1, Token: liveRunToken, State: model.RunWorking,
			Worker: model.Worker{Host: hostNUC, Agent: "t1-r1", Pane: "p1"}})
	})
	return le
}

// liveView is one open live view: its frames, the ticker the server took and the cancel that closes it.
type liveView struct {
	frames <-chan sseEvent
	ticker *fakeTicker
	cancel context.CancelFunc
}

func (le *liveEnv) open(t *testing.T) liveView {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, le.srv.URL+livePath, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", livePath, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != contentTypeSSE {
		t.Fatalf("GET %s = %d %q, want 200 and an event stream", livePath, resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	out := make(chan sseEvent, 16)
	safego.Go(ctx, slog.Default(), func(context.Context) { readEvents(bufio.NewScanner(resp.Body), out) })
	return liveView{frames: out, ticker: <-le.tickers.opened, cancel: cancel}
}

func nextFrame(t *testing.T, v liveView) (sseEvent, wire.LiveScreen) {
	t.Helper()
	ev, ok := <-v.frames
	if !ok {
		t.Fatal("the live view ended, want a frame")
	}
	var f wire.LiveScreen
	if ev.event == wire.LiveScreenEvent {
		if err := json.Unmarshal([]byte(ev.data), &f); err != nil {
			t.Fatalf("decode frame %q: %v", ev.data, err)
		}
	}
	return ev, f
}

func wantScreen(t *testing.T, v liveView, text string, viewers int) {
	t.Helper()
	ev, f := nextFrame(t, v)
	if ev.event != wire.LiveScreenEvent || f.Text != text || f.Viewers != viewers || f.RunID != liveRun {
		t.Fatalf("frame = %s %+v, want screen %q of %s with %d viewers", ev.event, f, text, liveRun, viewers)
	}
}

// the screen is read only while a view is open, once per tick, and sent only on change (see SCENARIOS AC-20).
func TestAC20LiveReadsOnlyWhileOpen(t *testing.T) {
	le := newLiveEnv(t, nil)
	if n := le.screens.count(); n != 0 {
		t.Fatalf("reads before any view = %d, want 0", n)
	}
	v := le.open(t)
	wantScreen(t, v, "hello", 1)
	if n := <-le.screens.reads; n != 1 {
		t.Fatalf("read on open = %d, want 1", n)
	}
	v.ticker.ticks <- t0
	if n := <-le.screens.reads; n != 2 {
		t.Fatalf("read after the first tick = %d, want 2", n)
	}
	le.screens.set("hello\nworld\n", nil)
	v.ticker.ticks <- t0
	if n := <-le.screens.reads; n != 3 {
		t.Fatalf("read after the second tick = %d, want 3", n)
	}
	// The unchanged second read sent nothing: the next frame is the changed screen.
	wantScreen(t, v, "hello\nworld", 1)
	v.cancel()
	<-v.ticker.stopped
	select {
	case v.ticker.ticks <- t0:
		t.Fatal("a closed view still takes ticks")
	default:
	}
	if n := le.screens.count(); n != 3 {
		t.Errorf("reads after the view closed = %d, want 3", n)
	}
}

// the screen text is cleaned of terminal escapes before it is sent (see SCENARIOS AC-20).
func TestAC20LiveStripsEscapes(t *testing.T) {
	le := newLiveEnv(t, nil)
	le.screens.set("\x1b[1;32m⏺ Bash\x1b[0m(go test)\r\n\x1b]0;title\x07  + added   \n\n\n", nil)
	v := le.open(t)
	wantScreen(t, v, "⏺ Bash(go test)\n  + added", 1)
}

// a live session writes nothing: no store row, no event, no change signal, nothing in the run directory (see SCENARIOS AC-21).
func TestAC21LiveStoresNothing(t *testing.T) {
	le := newLiveEnv(t, nil)
	le.wc.Mark(t, le.st)
	v := le.open(t)
	wantScreen(t, v, "hello", 1)
	le.screens.set("next\n", nil)
	v.ticker.ticks <- t0
	wantScreen(t, v, "next", 1)
	v.cancel()
	<-v.ticker.stopped
	if w := le.wc.Since(t); !w.Empty() {
		t.Errorf("a live session wrote %s, want nothing", w)
	}
	entries, err := os.ReadDir(le.runsDir)
	if err != nil {
		t.Fatalf("read the runs dir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("the runs dir holds %d entries after a live session, want none", len(entries))
	}
}

// at most api.live_viewers views are open at once; the next one is 503 busy and a closed one frees its place (see SCENARIOS AC-22).
func TestAC22LiveViewerCap(t *testing.T) {
	le := newLiveEnv(t, func(c *Config) { c.MaxLiveViewers = 2 })
	a := le.open(t)
	wantScreen(t, a, "hello", 1)
	b := le.open(t)
	wantScreen(t, b, "hello", 2)
	resp := le.do(t, http.MethodGet, livePath, ownerToken, nil)
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("third view = %d (Retry-After %q), want 503 with Retry-After", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	if e := decodeError(t, resp); e.Code != wire.CodeBusy || !strings.Contains(e.Message, "api.live_viewers") {
		t.Errorf("error = %+v, want busy naming api.live_viewers", e)
	}
	// The viewer count changed, so the next tick sends the same screen with one viewer.
	a.cancel()
	<-a.ticker.stopped
	b.ticker.ticks <- t0
	wantScreen(t, b, "hello", 1)
	c := le.open(t)
	wantScreen(t, c, "hello", 2)
}

// the view ends with an ended frame once the run ended, and with an error frame on a failed read (see SCENARIOS AC-22).
func TestAC22LiveEnds(t *testing.T) {
	t.Run("run_ended", func(t *testing.T) {
		le := newLiveEnv(t, nil)
		v := le.open(t)
		wantScreen(t, v, "hello", 1)
		le.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, liveRun, model.RunFailed, "test")
		})
		v.ticker.ticks <- t0
		ev, _ := nextFrame(t, v)
		var end wire.LiveEnd
		if err := json.Unmarshal([]byte(ev.data), &end); err != nil || ev.event != wire.LiveEndedEvent {
			t.Fatalf("frame = %+v (%v), want an ended frame", ev, err)
		}
		if end.RunID != liveRun || end.State != string(model.RunFailed) {
			t.Errorf("ended = %+v, want r1 failed", end)
		}
		if _, ok := <-v.frames; ok {
			t.Error("the view stays open after the run ended")
		}
		<-v.ticker.stopped
		if n := le.screens.count(); n != 1 {
			t.Errorf("reads = %d, want 1: an ended run's screen is not read", n)
		}
	})
	t.Run("read_failed", func(t *testing.T) {
		le := newLiveEnv(t, nil)
		v := le.open(t)
		wantScreen(t, v, "hello", 1)
		le.screens.set("", errors.New("pane gone"))
		v.ticker.ticks <- t0
		ev, _ := nextFrame(t, v)
		var e wire.Error
		if err := json.Unmarshal([]byte(ev.data), &e); err != nil || ev.event != wire.LiveErrorEvent ||
			!strings.Contains(e.Message, "pane gone") {
			t.Fatalf("frame = %+v (%v), want an error frame naming the cause", ev, err)
		}
		if _, ok := <-v.frames; ok {
			t.Error("the view stays open after a failed read")
		}
	})
}

// only a running task with a worker pane opens; any other answer reads nothing (see SCENARIOS AC-22).
func TestAC22LiveRefusals(t *testing.T) {
	cases := []struct {
		name   string
		path   string
		seed   func(ctx context.Context, tx *store.Tx) error
		set    func(*Config)
		status int
		code   string
	}{
		{name: "unknown_task", path: "/api/v1/tasks/nope/live", status: http.StatusNotFound, code: wire.CodeNotFound},
		{name: "run_ended", path: livePath, status: http.StatusConflict, code: wire.CodeConflict,
			seed: func(ctx context.Context, tx *store.Tx) error {
				return tx.SetRunState(ctx, liveRun, model.RunFailed, "test")
			}},
		{name: "no_pane", path: livePath, status: http.StatusConflict, code: wire.CodeConflict,
			seed: func(ctx context.Context, tx *store.Tx) error {
				return tx.SetRunWorker(ctx, liveRun, model.Worker{Host: hostNUC})
			}},
		{name: "no_runtime", path: livePath, status: http.StatusInternalServerError, code: wire.CodeInternal,
			set: func(c *Config) { c.Screens = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			le := newLiveEnv(t, tc.set)
			if tc.seed != nil {
				le.tx(t, tc.seed)
			}
			resp := le.do(t, http.MethodGet, tc.path, ownerToken, nil)
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d: %s", resp.StatusCode, tc.status, resp.Body)
			}
			if e := decodeError(t, resp); e.Code != tc.code {
				t.Errorf("code = %q, want %q", e.Code, tc.code)
			}
			if n := le.screens.count(); n != 0 {
				t.Errorf("reads = %d, want 0", n)
			}
		})
	}
}

// the live view is a read for the owner only: a run token or no token is refused, and no route takes input (see SCENARIOS AC-23).
func TestAC23LiveNeedsTheOwner(t *testing.T) {
	le := newLiveEnv(t, nil)
	for _, tc := range []struct {
		name, method, token string
		status              int
	}{
		{"run_token", http.MethodGet, liveRunToken, http.StatusUnauthorized},
		{"no_token", http.MethodGet, "", http.StatusUnauthorized},
		{"post_input", http.MethodPost, ownerToken, http.StatusNotFound},
		{"put_input", http.MethodPut, ownerToken, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := le.do(t, tc.method, livePath, tc.token, nil)
			if resp.StatusCode != tc.status {
				t.Errorf("%s %s = %d, want %d", tc.method, livePath, resp.StatusCode, tc.status)
			}
		})
	}
	if n := le.screens.count(); n != 0 {
		t.Errorf("reads = %d, want 0", n)
	}
}
