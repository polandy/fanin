package api

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// openStreamWith is openStream with request headers.
func openStreamWith(t *testing.T, e *env, path string, hdr map[string]string) <-chan sseEvent {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.srv.URL+path, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	out := make(chan sseEvent)
	safego.Go(ctx, slog.Default(), func(context.Context) { readEvents(bufio.NewScanner(resp.Body), out) })
	return out
}

// UI-R08: on a reconnect the Last-Event-ID header wins over the ?after= of the first connect.
func TestUIR08LastEventIDWinsOverAfter(t *testing.T) {
	e := newEnv(t)
	evs := seedTasks(t, e, "t1", "t2", "t3")
	stream := openStreamWith(t, e, "/api/v1/events?after=0", map[string]string{"Last-Event-ID": strconv.FormatInt(evs[1].Seq, 10)})
	if ev := <-stream; ev.id != strconv.FormatInt(evs[2].Seq, 10) {
		t.Errorf("first event id = %q, want %d (the header, not after=0)", ev.id, evs[2].Seq)
	}
}

func appendFor(t *testing.T, e *env, id string) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: model.TaskID(id)})
		return err
	})
}

// UI-R08: /events?task=<id> and GET /tasks/{id}/events stream only that task's events, replay and live.
func TestUIR08TaskStream(t *testing.T) {
	for _, path := range []string{"/api/v1/events?task=t1&after=0", "/api/v1/tasks/t1/events?after=0"} {
		t.Run(path, func(t *testing.T) {
			e := newEnv(t)
			seedTasks(t, e, "t1", "t2")
			appendFor(t, e, "t2")
			appendFor(t, e, "t1")
			stream := openStream(t, e, path)
			if ev := <-stream; ev.event != string(model.EventTaskCreated) {
				t.Fatalf("first event = %+v, want t1's task_created", ev)
			}
			if ev := <-stream; ev.event != string(model.EventProgress) {
				t.Fatalf("second event = %+v, want t1's progress, not t2's events", ev)
			}
			appendFor(t, e, "t2")
			appendFor(t, e, "t1")
			ev := <-stream
			if ev.event != string(model.EventProgress) {
				t.Fatalf("live event = %+v, want t1's progress", ev)
			}
		})
	}
}

// UI-R08: a task stream carries the task's events only; the page cap and the next cursor count those.
func TestUIR08TaskStreamPagesOverTheTaskEvents(t *testing.T) {
	e := newEnv(t)
	seedTasks(t, e, "t1", "t2")
	appendFor(t, e, "t2")
	appendFor(t, e, "t1")
	stream := openStream(t, e, "/api/v1/events?task=t1&after=0&limit=1")
	var got []sseEvent
	for ev := range stream {
		got = append(got, ev)
	}
	if len(got) != 2 || got[1].event != "page" {
		t.Errorf("stream = %+v, want one event and a page event", got)
	}
}

// UI-R08: the snapshot carries an ETag from last_seq and answers 304 to a matching If-None-Match.
func TestUIR08SnapshotETag(t *testing.T) {
	e := newEnv(t)
	seedTasks(t, e, "t1")
	first := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil)
	tag := first.Header.Get("ETag")
	if first.StatusCode != http.StatusOK || tag == "" {
		t.Fatalf("first snapshot = %d ETag %q, want 200 and an ETag", first.StatusCode, tag)
	}
	again := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, map[string]string{headerIfNoneMatch: tag})
	if again.StatusCode != http.StatusNotModified || len(again.Body) != 0 || again.Header.Get("ETag") != tag {
		t.Errorf("repeat = %d, %d body bytes, ETag %q; want 304, no body, the same ETag", again.StatusCode, len(again.Body), again.Header.Get("ETag"))
	}
	appendFor(t, e, "t1")
	next := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, map[string]string{headerIfNoneMatch: tag})
	if next.StatusCode != http.StatusOK || next.Header.Get("ETag") == tag {
		t.Errorf("after a new event = %d ETag %q, want 200 and a new ETag", next.StatusCode, next.Header.Get("ETag"))
	}
}

// countingSource counts the per-task reads a snapshot makes.
type countingSource struct {
	Source
	runs, nudges, runsOf, nudgesOf int
}

func (c *countingSource) Runs(ctx context.Context, id model.TaskID) ([]model.Run, error) {
	c.runs++
	return c.Source.Runs(ctx, id)
}

func (c *countingSource) NudgeCounts(ctx context.Context, id model.TaskID) (map[model.RunID]map[string]int, error) {
	c.nudges++
	return c.Source.NudgeCounts(ctx, id)
}

func (c *countingSource) RunsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID][]model.Run, error) {
	c.runsOf++
	return c.Source.RunsOf(ctx, ids)
}

func (c *countingSource) NudgeCountsOf(ctx context.Context, ids []model.TaskID) (map[model.RunID]map[string]int, error) {
	c.nudgesOf++
	return c.Source.NudgeCountsOf(ctx, ids)
}

// UI-R08: the snapshot reads the runs and nudges of all tasks in one query each, not once per task.
func TestUIR08SnapshotReadsInBatches(t *testing.T) {
	var src *countingSource
	e := newEnvConfig(t, func(c *Config) { src = &countingSource{Source: c.Source}; c.Source = src })
	seedTasks(t, e, "t1", "t2", "t3")
	if resp := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("snapshot = %d: %s", resp.StatusCode, resp.Body)
	}
	if src.runs != 0 || src.nudges != 0 || src.runsOf != 1 || src.nudgesOf != 1 {
		t.Errorf("reads = Runs %d, NudgeCounts %d, RunsOf %d, NudgeCountsOf %d; want 0, 0, 1, 1", src.runs, src.nudges, src.runsOf, src.nudgesOf)
	}
}

// UI-R08: JSON answers are gzipped for a client that accepts it; the event stream is not.
func TestUIR08GzipForJSON(t *testing.T) {
	e := newEnv(t)
	seedTasks(t, e, "t1")
	plain := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil)
	zipped := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, map[string]string{"Accept-Encoding": "gzip"})
	if zipped.Header.Get("Content-Encoding") != "gzip" || zipped.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("gzip request: Content-Encoding %q, Vary %q; want gzip and Accept-Encoding", zipped.Header.Get("Content-Encoding"), zipped.Header.Get("Vary"))
	}
	zr, err := gzip.NewReader(bytes.NewReader(zipped.Body))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	body, err := io.ReadAll(zr)
	if err != nil || !bytes.Equal(body, plain.Body) {
		t.Errorf("unzipped body differs from the plain one (err %v)", err)
	}
	if plain.Header.Get("Content-Encoding") != "" {
		t.Errorf("a client without Accept-Encoding got Content-Encoding %q", plain.Header.Get("Content-Encoding"))
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, e.srv.URL+"/api/v1/events?after=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Header.Get("Content-Encoding") != "" || resp.Header.Get("Content-Type") != contentTypeSSE {
		t.Errorf("stream: Content-Encoding %q, Content-Type %q; want a plain event stream", resp.Header.Get("Content-Encoding"), resp.Header.Get("Content-Type"))
	}
}

// UI-R08: embedded static files carry an ETag of the build and answer 304 to a matching If-None-Match.
func TestUIR08StaticETag(t *testing.T) {
	e := newEnv(t)
	first := e.do(t, http.MethodGet, "/ui/app.js", "", nil)
	tag := first.Header.Get("ETag")
	if first.StatusCode != http.StatusOK || tag == "" {
		t.Fatalf("GET app.js = %d ETag %q, want 200 and an ETag", first.StatusCode, tag)
	}
	again := e.do(t, http.MethodGet, "/ui/app.js", "", map[string]string{headerIfNoneMatch: tag})
	if again.StatusCode != http.StatusNotModified || len(again.Body) != 0 {
		t.Errorf("repeat = %d with %d body bytes, want 304 and none", again.StatusCode, len(again.Body))
	}
	other := e.do(t, http.MethodGet, "/ui/style.css", "", nil)
	if other.Header.Get("ETag") != tag {
		t.Errorf("style.css ETag %q, want the build's %q", other.Header.Get("ETag"), tag)
	}
}
