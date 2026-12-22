package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtail"
	"github.com/polandy/fanin/internal/store"
)

// serveSource serves the builtin routes over src and returns a client for them.
func serveSource(t *testing.T, src Source) *client.Client {
	t.Helper()
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: src, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return client.New(srv.URL, ownerToken, nil)
}

// fillTaskRead stores task t1 with two runs, an answered and an open question, a gate verdict, and writes tail as
// the tail file of r1 when the env has a runs directory.
func fillTaskRead(t *testing.T, e *env, tail string) {
	t.Helper()
	if e.runsDir != "" {
		dir := runtail.RunDir(e.runsDir, "r1")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := runtail.Write(dir, tail); err != nil {
			t.Fatal(err)
		}
	}
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "read me", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, "dispatched"); err != nil {
			return err
		}
		for _, r := range []model.Run{
			{ID: "r1", TaskID: "t1", Number: 1, Branch: "feat/read", Token: "run-secret", State: model.RunStarting},
			{ID: "r2", TaskID: "t1", Number: 2, Branch: "feat/read", Token: "run-secret-2", State: model.RunStarting},
		} {
			if err := tx.CreateRun(ctx, r); err != nil {
				return err
			}
		}
		if _, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q1", TaskID: "t1", RunID: "r1",
			Question: "alpha: which?", Options: []model.Option{{Label: "a"}, {Label: "b"}}}); err != nil {
			return err
		}
		if err := tx.AnswerQuestion(ctx, "q1", "a", model.AnsweredByOwner); err != nil {
			return err
		}
		if _, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q2", TaskID: "t1", RunID: "r2",
			Question: "alpha: again?", Options: []model.Option{{Label: "again"}, {Label: "stop"}}}); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "t1",
			Detail: model.ReadyVerdictPrefix + "#7: ready"})
		return err
	})
}

// TestTaskReadAnswersTheWholeTask: runs with tail, question history, verdicts, events (see SCENARIOS UI-10).
func TestTaskReadAnswersTheWholeTask(t *testing.T) {
	e := tailEnv(t)
	fillTaskRead(t, e, "line one\nline two")
	got, err := client.New(e.srv.URL, ownerToken, nil).Task(context.Background(), "t1")
	if err != nil {
		t.Fatalf("Task: %v", err)
	}
	if got.Task.ID != "t1" || got.Task.State != string(model.TaskRunning) {
		t.Errorf("task = %+v, want t1 running", got.Task)
	}
	var runs []string
	for _, r := range got.Runs {
		runs = append(runs, r.ID+":"+r.Tail)
	}
	if d := cmp.Diff([]string{"r1:line one\nline two", "r2:"}, runs); d != "" {
		t.Errorf("UI-10 runs with tail (-want +got):\n%s", d)
	}
	if len(got.Questions) != 2 {
		t.Fatalf("questions = %+v, want q1 and q2", got.Questions)
	}
	q1, q2 := got.Questions[0], got.Questions[1]
	if q1.ID != "q1" || q1.Answer != "a" || q1.AnsweredBy != string(model.AnsweredByOwner) || q1.AnsweredAt.IsZero() {
		t.Errorf("q1 = %+v, want answered a by owner", q1)
	}
	if q2.ID != "q2" || q2.Answer != "" || q2.AnsweredBy != "" || !q2.AnsweredAt.IsZero() {
		t.Errorf("q2 = %+v, want open", q2)
	}
	if len(got.Verdicts) != 1 || got.Verdicts[0].Type != string(model.EventGateVerdict) {
		t.Errorf("verdicts = %+v, want the one gate verdict", got.Verdicts)
	}
	if len(got.Events) < 5 || got.Events[0].Type != string(model.EventTaskCreated) {
		t.Errorf("events = %+v, want the task's whole log from task_created", got.Events)
	}
	snap := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil)
	if strings.Contains(string(snap.Body), `"tail"`) || strings.Contains(string(snap.Body), "line one") {
		t.Errorf("UI-10 snapshot carries a tail: %s", snap.Body)
	}
	raw := e.do(t, http.MethodGet, "/api/v1/tasks/t1", ownerToken, nil)
	if strings.Contains(string(raw.Body), "run-secret") {
		t.Error("task read leaks a run token")
	}
}

// TestTaskReadCapsTheTail keeps the newest MaxTailBytes, flagged as cut (see SCENARIOS UI-10).
func TestTaskReadCapsTheTail(t *testing.T) {
	e := tailEnv(t)
	tail := strings.Repeat("old line ü\n", MaxTailBytes/5) + "newest line"
	fillTaskRead(t, e, tail)
	got, err := client.New(e.srv.URL, ownerToken, nil).Task(context.Background(), "t1")
	if err != nil {
		t.Fatalf("Task: %v", err)
	}
	r1 := got.Runs[0]
	if len(r1.Tail) > MaxTailBytes || !r1.TailTruncated {
		t.Errorf("tail is %d bytes, truncated %v; want at most %d and truncated", len(r1.Tail), r1.TailTruncated,
			MaxTailBytes)
	}
	if !strings.HasSuffix(r1.Tail, "newest line") || !strings.HasPrefix(r1.Tail, "old line") || !utf8.ValidString(r1.Tail) {
		t.Errorf("tail = %q..., want whole lines up to the newest", r1.Tail[:40])
	}
	if got.Runs[1].TailTruncated {
		t.Error("run without a tail is marked truncated")
	}
}

// TestTaskReadAClosedTaskAfterARestart reads a task closed before a restart (see SCENARIOS UI-10).
func TestTaskReadAClosedTaskAfterARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fanin.db")
	ctx := context.Background()
	st, err := store.Open(ctx, path, clock.NewManual(t0))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "old", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, "dispatched"); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Token: "x", State: model.RunStarting}); err != nil {
			return err
		}
		if err := tx.SetRunState(ctx, "r1", model.RunFailed, "gone"); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "t1", model.TaskDone, "merged")
	}); err != nil {
		t.Fatalf("Transition: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	again, err := store.Open(ctx, path, clock.NewManual(t0))
	if err != nil {
		t.Fatalf("store.Open again: %v", err)
	}
	t.Cleanup(func() {
		if err := again.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	got, err := serveSource(t, again).Task(ctx, "t1")
	if err != nil {
		t.Fatalf("Task: %v", err)
	}
	if got.Task.State != string(model.TaskDone) || len(got.Runs) != 1 || got.Runs[0].State != string(model.RunFailed) {
		t.Errorf("task read = %+v, want t1 done with its failed run", got)
	}
}

// TestTaskReadWithoutRuns answers empty lists, never null (see SCENARIOS UI-10).
func TestTaskReadWithoutRuns(t *testing.T) {
	e := newEnv(t)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "fresh", Shape: model.ShapePR})
	})
	resp := e.do(t, http.MethodGet, "/api/v1/tasks/t1", ownerToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, resp.Body)
	}
	for _, want := range []string{`"runs":[]`, `"questions":[]`, `"verdicts":[]`} {
		if !strings.Contains(string(resp.Body), want) {
			t.Errorf("body = %s, want %s", resp.Body, want)
		}
	}
}

// TestTaskReadFailures checks the 400 and 404 answers (see SCENARIOS UI-10).
func TestTaskReadFailures(t *testing.T) {
	e := newEnv(t)
	tests := []struct {
		name, path string
		status     int
		code       string
	}{
		{"unknown id", "/api/v1/tasks/nope", http.StatusNotFound, wire.CodeNotFound},
		{"whitespace", "/api/v1/tasks/a%20b", http.StatusBadRequest, wire.CodeBadRequest},
		{"control character", "/api/v1/tasks/a%01b", http.StatusBadRequest, wire.CodeBadRequest},
		{"no utf-8", "/api/v1/tasks/a%FFb", http.StatusBadRequest, wire.CodeBadRequest},
		{"too long", "/api/v1/tasks/" + strings.Repeat("a", MaxTaskIDBytes+1), http.StatusBadRequest, wire.CodeBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := e.do(t, http.MethodGet, tt.path, ownerToken, nil)
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d: %s", resp.StatusCode, tt.status, resp.Body)
			}
			if got := decodeError(t, resp); got.Code != tt.code || got.Message == "" {
				t.Errorf("error = %+v, want code %q with a message", got, tt.code)
			}
		})
	}
	_, err := client.New(e.srv.URL, ownerToken, nil).Task(context.Background(), "nope")
	var apiErr *client.Error
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
		t.Errorf("client Task(nope): %v, want a 404 *client.Error", err)
	}
}

// failingReads is a store whose reads after the task fail; failAt names the read that fails.
type failingReads struct {
	*store.Store
	failAt string
}

func (f failingReads) Task(ctx context.Context, id model.TaskID) (model.Task, error) {
	if f.failAt == "task" {
		return model.Task{}, errStore
	}
	return f.Store.Task(ctx, id)
}

func (f failingReads) Runs(ctx context.Context, id model.TaskID) ([]model.Run, error) {
	if f.failAt == "runs" {
		return nil, errStore
	}
	return f.Store.Runs(ctx, id)
}

func (f failingReads) TaskQuestions(ctx context.Context, id model.TaskID) ([]model.OwnerQuestion, error) {
	if f.failAt == "questions" {
		return nil, errStore
	}
	return f.Store.TaskQuestions(ctx, id)
}

func (f failingReads) LastTaskEvents(ctx context.Context, id model.TaskID, limit int) ([]model.Event, error) {
	if f.failAt == "events" {
		return nil, errStore
	}
	return f.Store.LastTaskEvents(ctx, id, limit)
}

func (f failingReads) TaskEventsOfType(ctx context.Context, id model.TaskID, typ model.EventType) ([]model.Event, error) {
	if f.failAt == "verdicts" {
		return nil, errStore
	}
	return f.Store.TaskEventsOfType(ctx, id, typ)
}

func (f failingReads) NudgeCounts(ctx context.Context, id model.TaskID) (map[model.RunID]map[string]int, error) {
	if f.failAt == "nudges" {
		return nil, errStore
	}
	return f.Store.NudgeCounts(ctx, id)
}

func (f failingReads) RunProgress(ctx context.Context, id model.RunID) (store.RunProgress, bool, error) {
	if f.failAt == "progress" {
		return store.RunProgress{}, false, errStore
	}
	return f.Store.RunProgress(ctx, id)
}

// noteFixing and stepLint are a run's progress notes in the task read.
const (
	noteFixing = "fixing"
	stepLint   = "lint"
)

// TestTaskReadCarriesTheProgressRecord: a run's current note comes from its record, not from an event (OB-15).
func TestTaskReadCarriesTheProgressRecord(t *testing.T) {
	e := newEnv(t)
	fillTaskRead(t, e, "tail")
	for _, n := range []string{"verify: lint", noteFixing} {
		if err := e.st.Quiet(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			run, err := tx.Run(ctx, "r2")
			if err != nil {
				return err
			}
			return tx.NoteProgress(ctx, run, projAlpha, n, nil)
		}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := serveSource(t, e.st).Task(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	var got *wire.RunProgress
	for _, r := range d.Runs {
		if r.ID == "r1" && r.Progress != nil {
			t.Errorf("run r1 progress = %+v, want none: it sent no note", r.Progress)
		}
		if r.ID == "r2" {
			got = r.Progress
		}
	}
	want := &wire.RunProgress{At: t0, Note: noteFixing, VerifyStep: stepLint, Notes: 2, Recent: []wire.ProgressNote{
		{At: t0, Note: "verify: lint"}, {At: t0, Note: noteFixing}}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("run r2 progress (-want +got):\n%s", diff)
	}
}

// TestTaskReadFailsClosedOnAnUnreadableStore answers 500 with only the error body (see SCENARIOS UI-10).
func TestTaskReadFailsClosedOnAnUnreadableStore(t *testing.T) {
	e := newEnv(t)
	fillTaskRead(t, e, "tail")
	for _, at := range []string{"task", "runs", "questions", "events", "verdicts", "nudges", "progress"} {
		t.Run(at, func(t *testing.T) {
			c := serveSource(t, failingReads{Store: e.st, failAt: at})
			_, err := c.Task(context.Background(), "t1")
			var apiErr *client.Error
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusInternalServerError || apiErr.Code != wire.CodeInternal {
				t.Fatalf("Task with %s unreadable: %v, want a 500 internal", at, err)
			}
			reg := NewRegistry()
			RegisterBuiltins(reg)
			h, err := New(Config{Source: failingReads{Store: e.st, failAt: at}, OwnerToken: ownerToken,
				Clock: clock.NewManual(t0), Registry: reg})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, ownerGet("/api/v1/tasks/t1"))
			var body map[string]json.RawMessage
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body) != 1 || body["error"] == nil {
				t.Errorf("body = %s, %v; want only the error, no part of the task", rec.Body.String(), err)
			}
		})
	}
}

// tailEnv is newEnv with a runs directory the task read takes the tails from (SCENARIOS SQ-41).
func tailEnv(t *testing.T) *env {
	t.Helper()
	runs := t.TempDir()
	return newEnvConfig(t, func(c *Config) { c.RunsDir = runs })
}

// TestTaskReadTailFile: the task read shows the tail file of a live run and an empty tail without one (SQ-41).
func TestTaskReadTailFile(t *testing.T) {
	t.Run("SQ-41_the_task_read_shows_the_tail_file_of_a_live_run", func(t *testing.T) {
		e := tailEnv(t)
		fillTaskRead(t, e, "⏺ working\nscreen")
		got, err := client.New(e.srv.URL, ownerToken, nil).Task(context.Background(), "t1")
		if err != nil {
			t.Fatalf("Task: %v", err)
		}
		if got.Runs[0].Tail != "⏺ working\nscreen" || got.Runs[1].Tail != "" {
			t.Errorf("tails = %q, %q; want the file of r1 and none for r2", got.Runs[0].Tail, got.Runs[1].Tail)
		}
	})

	t.Run("SQ-41_without_a_runs_directory_every_tail_is_empty", func(t *testing.T) {
		e := newEnv(t)
		fillTaskRead(t, e, "screen")
		got, err := client.New(e.srv.URL, ownerToken, nil).Task(context.Background(), "t1")
		if err != nil || got.Runs[0].Tail != "" {
			t.Errorf("Task = %v, tail %q; want an empty tail", err, got.Runs[0].Tail)
		}
	})

	t.Run("SQ-41_an_unreadable_tail_file_is_an_empty_tail_and_the_rest_answers", func(t *testing.T) {
		e := tailEnv(t)
		fillTaskRead(t, e, "screen")
		path := runtail.Path(runtail.RunDir(e.runsDir, "r1"))
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		got, err := client.New(e.srv.URL, ownerToken, nil).Task(context.Background(), "t1")
		if err != nil || got.Runs[0].Tail != "" || len(got.Runs) != 2 {
			t.Errorf("Task = %v, %d runs, tail %q; want both runs and an empty tail", err, len(got.Runs), got.Runs[0].Tail)
		}
	})
}
