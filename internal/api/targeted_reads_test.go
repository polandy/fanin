package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// runSecret is a seeded report token (fillTaskRead); no new endpoint may print it.
const runSecret = "run-secret"

// The query strings, paths and failure names the targeted read tests repeat.
const (
	qLimitZero         = "limit=0"
	qLimitX            = "limit=x"
	qProjectNope       = "project=nope"
	nope               = "nope"
	pathT1Runs         = "/api/v1/tasks/t1/runs"
	pathT1EventsAfter  = "/api/v1/tasks/t1/events?after=0"
	pathTasksRunning   = "/api/v1/tasks?status=running"
	pathRun1           = "/api/v1/runs/r1"
	pathQuestionsAlpha = "/api/v1/questions?project=alpha"
	failTask           = "task"
	failRuns           = "runs"
	failQuestions      = "questions"
	failTaskEvents     = "task_events"
)

// fillTargeted is fillTaskRead plus a queued gamma task t2 with an open question q3.
func fillTargeted(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	fillTaskRead(t, e, "tail")
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t2", Project: projGamma, Title: "second", Shape: model.ShapePR}); err != nil {
			return err
		}
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q3", TaskID: "t2", Question: "gamma: which?",
			Options: []model.Option{{Label: "a"}, {Label: "b"}}})
		return err
	})
	return e
}

func ids[T any](xs []T, id func(T) string) []string {
	out := []string{}
	for _, x := range xs {
		out = append(out, id(x))
	}
	return out
}

// get answers the status and decoded body of an owner GET; into may be nil.
func (e *env) get(t *testing.T, path string, into any, hdr map[string]string) reply {
	t.Helper()
	r := e.do(t, http.MethodGet, path, ownerToken, hdr)
	if into != nil && r.StatusCode == http.StatusOK {
		if err := json.Unmarshal(r.Body, into); err != nil {
			t.Fatalf("GET %s: decode %s: %v", path, r.Body, err)
		}
	}
	return r
}

// wantBad checks r is a 400 bad_request whose message names every part.
func wantBad(t *testing.T, r reply, parts ...string) {
	t.Helper()
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", r.StatusCode, r.Body)
	}
	got := decodeError(t, r)
	if got.Code != wire.CodeBadRequest {
		t.Errorf("code = %q, want bad_request", got.Code)
	}
	for _, p := range parts {
		if !strings.Contains(got.Message, p) {
			t.Errorf("message %q does not name %q", got.Message, p)
		}
	}
}

// see SCENARIOS AC-24: GET /tasks/{id}/runs lists a task's runs by number; unknown 404, bad id 400.
func TestAC24TaskRuns(t *testing.T) {
	e := fillTargeted(t)
	var got wire.Runs
	if r := e.get(t, pathT1Runs, &got, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", r.StatusCode, r.Body)
	}
	if d := cmp.Diff([]string{"r1", "r2"}, ids(got.Runs, func(r wire.Run) string { return r.ID })); d != "" {
		t.Errorf("runs (-want +got):\n%s", d)
	}
	if r := e.get(t, "/api/v1/tasks/t2/runs", &got, nil); r.StatusCode != http.StatusOK || len(got.Runs) != 0 {
		t.Errorf("task without runs = %d %+v, want 200 and none", r.StatusCode, got)
	}
	if r := e.get(t, "/api/v1/tasks/ghost/runs", nil, nil); r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown task = %d, want 404", r.StatusCode)
	}
	wantBad(t, e.get(t, "/api/v1/tasks/a%20b/runs", nil, nil), "task id")
}

// see SCENARIOS AC-25: GET /runs/{id} answers one run and never its report token; unknown 404.
func TestAC25RunRead(t *testing.T) {
	e := fillTargeted(t)
	var got wire.Run
	r := e.get(t, pathRun1, &got, nil)
	if r.StatusCode != http.StatusOK || got.ID != "r1" || got.TaskID != "t1" || got.Number != 1 {
		t.Fatalf("run = %d %+v, want r1 of t1", r.StatusCode, got)
	}
	if strings.Contains(string(r.Body), runSecret) {
		t.Errorf("body %s holds the report token", r.Body)
	}
	if r := e.get(t, "/api/v1/runs/ghost", nil, nil); r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown run = %d, want 404", r.StatusCode)
	}
	wantBad(t, e.get(t, "/api/v1/runs/a%20b", nil, nil), "id")
}

// see SCENARIOS AC-26: GET /tasks/{id}/events?after=&limit= pages the task's events by seq.
func TestAC26TaskEventsAfter(t *testing.T) {
	e := fillTargeted(t)
	var all wire.TaskEvents
	e.get(t, "/api/v1/tasks/t1/events", &all, jsonAccept)
	if len(all.Events) < 3 {
		t.Fatalf("seeded %d events, want at least 3", len(all.Events))
	}
	first := all.Events[0].Seq
	for _, tc := range []struct {
		name, query string
		wantLen     int
		wantLimit   int
	}{
		{"AC-26_after_is_exclusive", "after=" + strconv.FormatInt(first, 10), len(all.Events) - 1, wire.ListPageSize},
		{"AC-26_after_zero_is_everything", "after=0", len(all.Events), wire.ListPageSize},
		{"AC-26_limit_one", "limit=1", 1, 1},
		{"AC-26_limit_max", "limit=" + strconv.Itoa(wire.ListPageMax), len(all.Events), wire.ListPageMax},
		{"AC-26_limit_over_max_is_clamped", "limit=" + strconv.Itoa(wire.ListPageMax+1), len(all.Events), wire.ListPageMax},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p wire.TaskEvents
			if r := e.get(t, "/api/v1/tasks/t1/events?"+tc.query, &p, jsonAccept); r.StatusCode != http.StatusOK {
				t.Fatalf("status = %d: %s", r.StatusCode, r.Body)
			}
			if len(p.Events) != tc.wantLen || p.Limit != tc.wantLimit {
				t.Errorf("page = %d events, limit %d; want %d, %d", len(p.Events), p.Limit, tc.wantLen, tc.wantLimit)
			}
		})
	}
	for _, tc := range []struct{ name, query, key string }{
		{"AC-26_after_not_a_number", "after=x", keyAfter},
		{"AC-26_after_negative", "after=-1", keyAfter},
		{"AC-26_limit_zero", qLimitZero, paramLimit},
		{"AC-26_limit_not_a_number", qLimitX, paramLimit},
		{"AC-26_after_and_cursor", "after=1&cursor=" + eventsCursor(1), keyAfter},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantBad(t, e.get(t, "/api/v1/tasks/t1/events?"+tc.query, nil, jsonAccept), tc.key)
		})
	}
	var p wire.TaskEvents
	e.get(t, "/api/v1/tasks/t1/events?limit=1", &p, jsonAccept)
	if p.NextCursor == "" {
		t.Errorf("a cut page has no next_cursor")
	}
}

// see SCENARIOS AC-27: GET /tasks filters by project and status and cuts at limit; a bad value is a 400 with the options.
func TestAC27TaskListFilters(t *testing.T) {
	e := fillTargeted(t)
	for _, tc := range []struct {
		name, query string
		want        []string
		notice      bool
	}{
		{"AC-27_no_filter", "", []string{"t1", "t2"}, false},
		{"AC-27_project", "project=gamma", []string{"t2"}, false},
		{"AC-27_status_running", "status=running", []string{"t1"}, false},
		{"AC-27_status_queued", "status=queued", []string{"t2"}, false},
		{"AC-27_status_without_match", "status=paused", []string{}, false},
		{"AC-27_project_and_status", "project=gamma&status=running", []string{}, false},
		{"AC-27_limit_one", "limit=1", []string{"t1"}, false},
		{"AC-27_limit_max", "limit=" + strconv.Itoa(wire.ListPageMax), []string{"t1", "t2"}, false},
		{"AC-27_limit_over_max_is_clamped", "limit=" + strconv.Itoa(wire.ListPageMax+1), []string{"t1", "t2"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got wire.Tasks
			if r := e.get(t, "/api/v1/tasks?"+tc.query, &got, nil); r.StatusCode != http.StatusOK {
				t.Fatalf("status = %d: %s", r.StatusCode, r.Body)
			}
			if d := cmp.Diff(tc.want, ids(got.Tasks, func(x wire.Task) string { return x.ID })); d != "" {
				t.Errorf("tasks (-want +got):\n%s", d)
			}
			if (got.Notice != "") != tc.notice {
				t.Errorf("notice = %q, want one: %v", got.Notice, tc.notice)
			}
		})
	}
	for _, tc := range []struct {
		name, query string
		parts       []string
	}{
		{"AC-27_unknown_status", "status=bogus", []string{"status", "bogus", string(model.TaskQueued), string(model.TaskRunning)}},
		{"AC-27_ended_status", "status=done", []string{"status", string(model.TaskDone), "state=done"}},
		{"AC-27_unknown_project", qProjectNope, []string{keyProject, nope, projAlpha, projGamma}},
		{"AC-27_limit_zero", qLimitZero, []string{paramLimit, "0"}},
		{"AC-27_limit_negative", "limit=-3", []string{paramLimit, "-3"}},
		{"AC-27_limit_not_a_number", qLimitX, []string{paramLimit, "x"}},
	} {
		t.Run(tc.name, func(t *testing.T) { wantBad(t, e.get(t, "/api/v1/tasks?"+tc.query, nil, nil), tc.parts...) })
	}
}

// see SCENARIOS AC-28: GET /questions filters the open ones by project and task; a bad value is a 400.
func TestAC28QuestionFilters(t *testing.T) {
	e := fillTargeted(t)
	for _, tc := range []struct {
		name, query string
		want        []string
	}{
		{"AC-28_no_filter", "", []string{"q2", "q3"}},
		{"AC-28_project", "project=alpha", []string{"q2"}},
		{"AC-28_task", "task=t2", []string{"q3"}},
		{"AC-28_project_and_task", "project=alpha&task=t1", []string{"q2"}},
		{"AC-28_project_and_other_task", "project=alpha&task=t2", []string{}},
		{"AC-28_unknown_but_wellformed_task", "task=ghost", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got wire.Questions
			if r := e.get(t, "/api/v1/questions?"+tc.query, &got, nil); r.StatusCode != http.StatusOK {
				t.Fatalf("status = %d: %s", r.StatusCode, r.Body)
			}
			if d := cmp.Diff(tc.want, ids(got.Questions, func(x wire.Question) string { return x.ID })); d != "" {
				t.Errorf("questions (-want +got):\n%s", d)
			}
		})
	}
	wantBad(t, e.get(t, "/api/v1/questions?project=nope", nil, nil), "project", "nope", "alpha", "gamma")
	wantBad(t, e.get(t, "/api/v1/questions?task=a%20b", nil, nil), "task")
}

// see SCENARIOS AC-29: GET /events/log is a JSON page of the log with filters, a limit and a next cursor.
func TestAC29EventLog(t *testing.T) {
	e := fillTargeted(t)
	var all wire.EventLog
	if r := e.get(t, "/api/v1/events/log", &all, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", r.StatusCode, r.Body)
	}
	if len(all.Events) < 4 || all.Limit != wire.EventLogSize || all.NextCursor != "" {
		t.Fatalf("log = %d events, limit %d, next %q; want the whole log at the default limit", len(all.Events),
			all.Limit, all.NextCursor)
	}
	seq := func(i int) string { return strconv.FormatInt(all.Events[i].Seq, 10) }
	t.Run("AC-29_after_is_exclusive", func(t *testing.T) {
		var p wire.EventLog
		e.get(t, "/api/v1/events/log?after="+seq(0), &p, nil)
		if len(p.Events) != len(all.Events)-1 || p.Events[0].Seq != all.Events[1].Seq {
			t.Errorf("after first = %d events, want %d from the second", len(p.Events), len(all.Events)-1)
		}
	})
	t.Run("AC-29_filters", func(t *testing.T) {
		for q, ok := range map[string]func(wire.Event) bool{
			"task=t2":           func(ev wire.Event) bool { return ev.TaskID == "t2" },
			"project=gamma":     func(ev wire.Event) bool { return ev.Project == projGamma },
			"type=gate_verdict": func(ev wire.Event) bool { return ev.Type == string(model.EventGateVerdict) },
		} {
			var p wire.EventLog
			e.get(t, "/api/v1/events/log?"+q, &p, nil)
			if len(p.Events) == 0 {
				t.Errorf("%s: no events, want some", q)
			}
			for _, ev := range p.Events {
				if !ok(ev) {
					t.Errorf("%s: event %+v does not match", q, ev)
				}
			}
		}
	})
	t.Run("AC-29_paging_returns_each_event_once", func(t *testing.T) {
		var got []int64
		after := "0"
		for range 100 {
			var p wire.EventLog
			e.get(t, "/api/v1/events/log?limit=2&after="+after, &p, nil)
			for _, ev := range p.Events {
				got = append(got, ev.Seq)
			}
			if p.NextCursor == "" {
				break
			}
			after = p.NextCursor
		}
		if len(got) != len(all.Events) {
			t.Errorf("paged %d events, want %d", len(got), len(all.Events))
		}
	})
	t.Run("AC-29_limit_boundaries", func(t *testing.T) {
		for _, tc := range []struct {
			limit     int
			wantLimit int
			notice    bool
		}{{1, 1, false}, {wire.EventLogMax, wire.EventLogMax, false}, {wire.EventLogMax + 1, wire.EventLogMax, true}} {
			var p wire.EventLog
			e.get(t, "/api/v1/events/log?limit="+strconv.Itoa(tc.limit), &p, nil)
			if p.Limit != tc.wantLimit || (p.Notice != "") != tc.notice {
				t.Errorf("limit %d = limit %d notice %q; want %d, notice %v", tc.limit, p.Limit, p.Notice, tc.wantLimit, tc.notice)
			}
		}
	})
	for _, tc := range []struct {
		name, query string
		parts       []string
	}{
		{"AC-29_after_not_a_number", "after=x", []string{keyAfter, "x"}},
		{"AC-29_after_negative", "after=-1", []string{keyAfter, "-1"}},
		{"AC-29_limit_zero", qLimitZero, []string{paramLimit, "0"}},
		{"AC-29_limit_not_a_number", qLimitX, []string{paramLimit, "x"}},
		{"AC-29_unknown_type", "type=nope", []string{"type", "nope", string(model.EventTaskState)}},
		{"AC-29_unknown_project", qProjectNope, []string{keyProject, nope, projAlpha, projGamma}},
		{"AC-29_bad_task", "task=a%20b", []string{keyTask}},
	} {
		t.Run(tc.name, func(t *testing.T) { wantBad(t, e.get(t, "/api/v1/events/log?"+tc.query, nil, nil), tc.parts...) })
	}
}

// see SCENARIOS AC-30: no new endpoint answers a run report token, and each needs the owner.
func TestAC30NewReadsHideTheTokenAndNeedTheOwner(t *testing.T) {
	e := fillTargeted(t)
	for _, path := range []string{pathT1Runs, pathRun1, "/api/v1/runs/r2",
		pathT1EventsAfter, pathTasksRunning, pathQuestionsAlpha,
		"/api/v1/events/log"} {
		t.Run(path, func(t *testing.T) {
			r := e.get(t, path, nil, jsonAccept)
			if r.StatusCode != http.StatusOK || strings.Contains(string(r.Body), "run-secret") {
				t.Errorf("status %d, body %s; want 200 without a token", r.StatusCode, r.Body)
			}
			if r := e.do(t, http.MethodGet, path, "", jsonAccept); r.StatusCode != http.StatusUnauthorized {
				t.Errorf("no token = %d, want 401", r.StatusCode)
			}
			if r := e.do(t, http.MethodGet, path, "run-secret", jsonAccept); r.StatusCode != http.StatusUnauthorized {
				t.Errorf("run token = %d, want 401", r.StatusCode)
			}
		})
	}
}

// failingTargeted fails the reads of the new routes; failAt names the one.
type failingTargeted struct {
	*store.Store
	failAt string
}

func (f failingTargeted) Task(ctx context.Context, id model.TaskID) (model.Task, error) {
	if f.failAt == failTask {
		return model.Task{}, errStore
	}
	return f.Store.Task(ctx, id)
}

func (f failingTargeted) Runs(ctx context.Context, id model.TaskID) ([]model.Run, error) {
	if f.failAt == failRuns {
		return nil, errStore
	}
	return f.Store.Runs(ctx, id)
}

func (f failingTargeted) Run(ctx context.Context, id model.RunID) (model.Run, error) {
	if f.failAt == "run" {
		return model.Run{}, errStore
	}
	return f.Store.Run(ctx, id)
}

func (f failingTargeted) OpenTasks(ctx context.Context) ([]model.Task, error) {
	if f.failAt == "open" {
		return nil, errStore
	}
	return f.Store.OpenTasks(ctx)
}

func (f failingTargeted) OpenQuestions(ctx context.Context) ([]model.OwnerQuestion, error) {
	if f.failAt == failQuestions {
		return nil, errStore
	}
	return f.Store.OpenQuestions(ctx)
}

func (f failingTargeted) TaskEventsAfter(ctx context.Context, id model.TaskID, seq int64, n int) ([]model.Event, error) {
	if f.failAt == failTaskEvents {
		return nil, errStore
	}
	return f.Store.TaskEventsAfter(ctx, id, seq, n)
}

func (f failingTargeted) EventsFiltered(ctx context.Context, q store.EventsQuery) ([]model.Event, error) {
	if f.failAt == "log" {
		return nil, errStore
	}
	return f.Store.EventsFiltered(ctx, q)
}

// see SCENARIOS AC-31: an unreadable store is a 500 internal on every new read, never a short answer.
func TestAC31NewReadsFailClosed(t *testing.T) {
	e := fillTargeted(t)
	for _, tc := range []struct{ failAt, path string }{
		{failTask, pathT1Runs}, {failRuns, pathT1Runs}, {"run", pathRun1},
		{"open", pathTasksRunning}, {failQuestions, pathQuestionsAlpha},
		{failTaskEvents, pathT1EventsAfter}, {"log", "/api/v1/events/log"},
	} {
		t.Run(tc.failAt+" "+tc.path, func(t *testing.T) {
			reg := NewRegistry()
			RegisterBuiltins(reg)
			h, err := New(Config{Source: failingTargeted{Store: e.st, failAt: tc.failAt}, OwnerToken: ownerToken,
				Clock: clock.NewManual(t0), Registry: reg, Projects: fixed(configured)})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			req := ownerGet(tc.path)
			req.Header.Set("Accept", contentTypeJSON)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			var body struct{ Error wire.Error }
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusInternalServerError ||
				body.Error.Code != wire.CodeInternal {
				t.Errorf("GET %s with %s unreadable: %d %s, want a 500 internal", tc.path, tc.failAt, rec.Code, rec.Body)
			}
		})
	}
}

// see SCENARIOS AC-32: the client has a method for each new read.
func TestAC32ClientMethods(t *testing.T) {
	e := fillTargeted(t)
	c := client.New(e.srv.URL, ownerToken, nil)
	ctx := context.Background()
	if runs, err := c.TaskRuns(ctx, "t1"); err != nil || len(runs.Runs) != 2 {
		t.Errorf("TaskRuns = %+v, %v; want 2 runs", runs, err)
	}
	if run, err := c.Run(ctx, "r2"); err != nil || run.ID != "r2" {
		t.Errorf("Run = %+v, %v; want r2", run, err)
	}
	if ts, err := c.OpenTasks(ctx, client.OpenTasksQuery{Project: projGamma, Status: string(model.TaskQueued), Limit: 5}); err != nil ||
		len(ts.Tasks) != 1 {
		t.Errorf("OpenTasks = %+v, %v; want t2", ts, err)
	}
	if qs, err := c.QuestionsFor(ctx, projAlpha, "t1"); err != nil || len(qs.Questions) != 1 {
		t.Errorf("QuestionsFor = %+v, %v; want q2", qs, err)
	}
	if p, err := c.EventLog(ctx, client.EventLogQuery{Task: "t2", Limit: 1}); err != nil || len(p.Events) != 1 {
		t.Errorf("EventLog = %+v, %v; want one event", p, err)
	}
	if p, err := c.TaskEventsAfter(ctx, "t1", 0, 1); err != nil || len(p.Events) != 1 {
		t.Errorf("TaskEventsAfter = %+v, %v; want one event", p, err)
	}
	if _, err := c.Run(ctx, "ghost"); err == nil || !strings.Contains(err.Error(), "404") && !strings.Contains(err.Error(), "not_found") {
		t.Errorf("Run(ghost) = %v, want a not found error", err)
	}
}

// see SCENARIOS AC-33: the answers of the new reads validate against the spec's schemas.
func TestAC33NewReadsMatchSchemas(t *testing.T) {
	e := fillTargeted(t)
	schemas := specSchemas(t)
	for path, schema := range map[string]string{
		pathT1Runs:                           "Runs",
		pathRun1:                             "Run",
		pathT1EventsAfter:                    "TaskEvents",
		pathTasksRunning:                     "Tasks",
		pathQuestionsAlpha:                   "Questions",
		"/api/v1/events/log?limit=2":         "EventLog",
		"/api/v1/events/log?type=task_state": "EventLog",
	} {
		t.Run(path, func(t *testing.T) {
			r := e.get(t, path, nil, jsonAccept)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("GET %s = %d: %s", path, r.StatusCode, r.Body)
			}
			var v any
			if err := json.Unmarshal(r.Body, &v); err != nil {
				t.Fatal(err)
			}
			if msg := validate(schemas, map[string]any{refKey: schemaPre + schema}, v, "$"); msg != "" {
				t.Errorf("GET %s against %s: %s", path, schema, msg)
			}
		})
	}
}
