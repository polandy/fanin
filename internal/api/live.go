package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// DefaultMaxLiveViewers is api.live_viewers when unset (SCENARIOS AC-22).
const DefaultMaxLiveViewers = 3

// LiveEvery is how often an open live view reads the worker's screen (SCENARIOS AC-20).
const LiveEvery = time.Second

// LiveScreens reads the current screen of a running run with the pane read of its runtime; nothing is kept.
type LiveScreens interface {
	Screen(ctx context.Context, project string, run model.Run) (string, error)
}

// LiveTicker returns the ticks of one live view and the function that stops them; tests inject their own.
type LiveTicker func(ctx context.Context) (<-chan time.Time, func())

// errNoLiveRun is a task without a running run that has a pane.
var errNoLiveRun = errors.New("no live run")

func init() { RegisterBuiltin(registerLive) }

func registerLive(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/tasks/{id}/live", Handler: func(s *Server) http.Handler {
		return s.stream(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveLive(s, w, r) }))
	}})
}

// serveLive streams the task's running run's screen while the client stays (SCENARIOS AC-20..AC-23): one read per tick,
// a frame only on change, nothing written anywhere; the stream ends with the run, a failed read or the client.
func serveLive(s *Server, w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if msg := checkTaskID(id); msg != "" {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
		return
	}
	if s.cfg.Screens == nil {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
			"the live view needs the worker runtime; fanind runs without a scheduler, so no worker can be watched")
		return
	}
	ctx := r.Context()
	t, run, err := runningRun(ctx, s.Source(), model.TaskID(id))
	switch {
	case errors.Is(err, store.ErrNotFound):
		WriteError(w, http.StatusNotFound, wire.CodeNotFound, fmt.Sprintf("no task %q; GET /api/v1/tasks lists the open ones", id))
		return
	case errors.Is(err, errNoLiveRun):
		WriteError(w, http.StatusConflict, wire.CodeConflict, fmt.Sprintf(
			"task %q has no running worker with a pane; the live view opens only while a run works", id))
		return
	case err != nil:
		s.Logger().ErrorContext(ctx, "api: live view", "task_id", id, "err", err)
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "the store could not be read: "+err.Error())
		return
	}
	select {
	case s.live <- struct{}{}:
	default:
		w.Header().Set("Retry-After", strconv.Itoa(int(StreamRetryAfter/time.Second)))
		WriteError(w, http.StatusServiceUnavailable, wire.CodeBusy, fmt.Sprintf(
			"all %d live views of api.live_viewers are open; close one or retry later", cap(s.live)))
		return
	}
	ticks, stop := s.liveTicks(ctx)
	// The place is given back before the ticker stops, so a stopped ticker means a free place.
	defer func() {
		<-s.live
		stop()
	}()
	w.Header().Set("Content-Type", contentTypeSSE)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(headerAccelBuffering, "no")
	w.WriteHeader(http.StatusOK)
	if flush(w) != nil {
		return
	}
	liveLoop(ctx, s, w, t, run.ID, ticks)
}

// liveLoop reads and sends until the run ends, a read or write fails, or ctx ends.
func liveLoop(ctx context.Context, s *Server, w http.ResponseWriter, t model.Task, id model.RunID, ticks <-chan time.Time) {
	project := t.Project
	log := s.Logger().With("project", project, "task_id", string(t.ID), "run_id", string(id))
	keepAlive := s.Clock().After(KeepAliveEvery)
	var last *wire.LiveScreen
	for {
		run, err := runOf(ctx, s.Source(), t.ID, id)
		if err != nil {
			if ctx.Err() == nil {
				log.ErrorContext(ctx, "api: live view: read the run", "err", err)
				_ = writeLive(w, wire.LiveErrorEvent, wire.Error{Code: wire.CodeInternal, Message: "the store could not be read: " + err.Error()})
			}
			return
		}
		if run.State.Terminal() {
			_ = writeLive(w, wire.LiveEndedEvent, wire.LiveEnd{RunID: string(id), State: string(run.State)})
			return
		}
		text, err := s.cfg.Screens.Screen(ctx, project, run)
		if err != nil {
			if ctx.Err() == nil {
				log.WarnContext(ctx, "api: live view: read the screen", "err", err)
				_ = writeLive(w, wire.LiveErrorEvent, wire.Error{Code: wire.CodeInternal,
					Message: "the worker's screen could not be read: " + err.Error()})
			}
			return
		}
		f := wire.LiveScreen{RunID: string(id), At: s.Clock().Now(), Viewers: len(s.live)}
		f.Text, f.Truncated = capTail(cleanScreen(text))
		if last == nil || f.Text != last.Text || f.Viewers != last.Viewers {
			if writeLive(w, wire.LiveScreenEvent, f) != nil {
				return
			}
			last = &f
		}
		for wait := true; wait; {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
				wait = false
			case <-keepAlive:
				if _, err := fmt.Fprint(w, heartbeatFrame); err != nil || flush(w) != nil {
					return
				}
				keepAlive = s.Clock().After(KeepAliveEvery)
			}
		}
	}
}

// runningRun is task id and its newest run when that run still works in a pane; otherwise errNoLiveRun.
func runningRun(ctx context.Context, src Source, id model.TaskID) (model.Task, model.Run, error) {
	t, err := src.Task(ctx, id)
	if err != nil {
		return model.Task{}, model.Run{}, fmt.Errorf("read task %q: %w", id, err)
	}
	runs, err := src.Runs(ctx, id)
	if err != nil {
		return model.Task{}, model.Run{}, fmt.Errorf("read the runs of task %q: %w", id, err)
	}
	if len(runs) == 0 {
		return t, model.Run{}, errNoLiveRun
	}
	run := slices.MaxFunc(runs, func(a, b model.Run) int { return a.Number - b.Number })
	if run.State.Terminal() || run.Worker.Pane == "" {
		return t, model.Run{}, errNoLiveRun
	}
	return t, run, nil
}

// runOf re-reads run id of task; a run the store lost is store.ErrNotFound.
func runOf(ctx context.Context, src Source, task model.TaskID, id model.RunID) (model.Run, error) {
	runs, err := src.Runs(ctx, task)
	if err != nil {
		return model.Run{}, fmt.Errorf("read the runs of task %q: %w", task, err)
	}
	for _, r := range runs {
		if r.ID == id {
			return r, nil
		}
	}
	return model.Run{}, fmt.Errorf("run %q of task %q: %w", id, task, store.ErrNotFound)
}

// liveTicks ticks every LiveEvery on the server clock until ctx ends or stop is called.
func (s *Server) liveTicks(ctx context.Context) (<-chan time.Time, func()) {
	if s.cfg.LiveTicker != nil {
		return s.cfg.LiveTicker(ctx)
	}
	ctx, cancel := context.WithCancel(ctx)
	out := make(chan time.Time)
	safego.Go(ctx, s.Logger(), func(ctx context.Context) {
		for {
			select {
			case <-ctx.Done():
				return
			case at := <-s.Clock().After(LiveEvery):
				select {
				case out <- at:
				case <-ctx.Done():
					return
				}
			}
		}
	})
	return out, cancel
}

// writeLive writes and flushes one live frame.
func writeLive(w http.ResponseWriter, event string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode the live %s frame: %w", event, err)
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return fmt.Errorf("write the live %s frame: %w", event, err)
	}
	return flush(w)
}

// ansiEscape matches the terminal escapes a pane read may carry: CSI and OSC sequences and two-byte escapes.
var ansiEscape = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-_]`)

// cleanScreen is a pane read as plain text: escapes and control characters gone, trailing blanks and blank lines trimmed.
func cleanScreen(text string) string {
	text = ansiEscape.ReplaceAllString(text, "")
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, text)
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}
