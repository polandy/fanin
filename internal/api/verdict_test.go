package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const verdictRepo = "o/r"

// syncBuf is a log sink the handlers write while the test reads it.
type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// testLinks is a PRLinker that links alpha's PRs and knows no base URL for any other project.
func testLinks(project, repo string, pr int) string {
	if project != projAlpha || repo == "" {
		return ""
	}
	return "https://forge.example/" + repo + "/pull/" + itoa(int64(pr))
}

func newVerdictEnv(t *testing.T, links PRLinker) (*env, *syncBuf) {
	t.Helper()
	clk := clock.NewManual(t0)
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	logs := &syncBuf{}
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clk, Registry: reg, Projects: configured,
		Logger: slog.New(slog.NewTextHandler(logs, nil)), PRLinks: links})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &env{st: st, clk: clk, srv: srv, reg: reg}, logs
}

// gatingWith puts task id of project into gating with one gate_verdict of detail.
func gatingWith(t *testing.T, e *env, project, id, detail string) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: model.TaskID(id), Project: project, Title: "title " + id,
			Shape: model.ShapePR}); err != nil {
			return err
		}
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating} {
			if err := tx.SetTaskState(ctx, model.TaskID(id), st, ""); err != nil {
				return err
			}
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: project,
			TaskID: model.TaskID(id), Detail: detail})
		return err
	})
}

func structured(t *testing.T, v model.GateVerdict) string {
	t.Helper()
	d, err := v.Detail()
	if err != nil {
		t.Fatalf("Detail: %v", err)
	}
	return d
}

func boardOf(t *testing.T, snap wire.Snapshot, project string) wire.BoardProject {
	t.Helper()
	for _, b := range snap.Board {
		if b.Project == project {
			return b
		}
	}
	t.Fatalf("no board of %s in %v", project, snap.Projects)
	return wire.BoardProject{}
}

func taskOf(t *testing.T, tasks []wire.Task, id string) wire.Task {
	t.Helper()
	for _, x := range tasks {
		if x.ID == id {
			return x
		}
	}
	t.Fatalf("no task %s in %d tasks", id, len(tasks))
	return wire.Task{}
}

func openTasks(t *testing.T, e *env) []wire.Task {
	t.Helper()
	resp := e.do(t, http.MethodGet, "/api/v1/tasks", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/tasks = %d, want 200", resp.StatusCode)
	}
	var out wire.Tasks
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out.Tasks
}

// TestGateVerdictAPI covers the structured verdict and the PR link of the board and the task read (see SCENARIOS
// UI-11).
func TestGateVerdictAPI(t *testing.T) {
	green := model.GateVerdict{Gate: "github", State: model.VerdictGreen, Ready: true, PR: 42, Repo: verdictRepo,
		Head: "abc123", Summary: "GREEN fix it; changes more than docs, the owner's go merges",
		Reviewer: "fanin/review", At: t0}
	wantGreen := wire.GateVerdict{Gate: "github", State: "green", Ready: true, PR: 42, Head: "abc123",
		Summary: green.Summary, Reviewer: "fanin/review", At: t0}

	t.Run("UI-11_a_structured_verdict_reaches_the_board_and_the_task_read_with_its_PR_link", func(t *testing.T) {
		e, _ := newVerdictEnv(t, testLinks)
		gatingWith(t, e, projAlpha, "r1", structured(t, green))
		snap := snapshot(t, e)
		wantURL := "https://forge.example/o/r/pull/42"
		want := []wire.BoardReady{{ID: "r1", Title: "title r1", PR: 42, Verdict: green.Summary, UpdatedAt: t0,
			GateVerdict: wantGreen, PRURL: wantURL}}
		if diff := cmp.Diff(want, boardOf(t, snap, projAlpha).Ready); diff != "" {
			t.Errorf("board ready (-want +got):\n%s", diff)
		}
		for name, tasks := range map[string][]wire.Task{"snapshot": snap.Tasks, "tasks": openTasks(t, e)} {
			got := taskOf(t, tasks, "r1")
			if got.GateVerdict == nil || !cmp.Equal(*got.GateVerdict, wantGreen) || got.PRURL != wantURL {
				t.Errorf("%s: task r1 verdict = %+v, pr_url %q; want %+v, %q", name, got.GateVerdict, got.PRURL,
					wantGreen, wantURL)
			}
		}
		for _, ev := range snap.Latest {
			if ev.Type == string(model.EventGateVerdict) && ev.Detail != green.Line() {
				t.Errorf("event detail = %q, want the verdict line %q", ev.Detail, green.Line())
			}
		}
	})

	t.Run("UI-11_an_old_ready_line_still_reaches_the_board_without_a_PR_link", func(t *testing.T) {
		e, logs := newVerdictEnv(t, testLinks)
		gatingWith(t, e, projAlpha, "r1", "ready #17: GREEN code fix; changes code")
		got := boardOf(t, snapshot(t, e), projAlpha).Ready
		want := []wire.BoardReady{{ID: "r1", Title: "title r1", PR: 17, Verdict: "GREEN code fix; changes code",
			UpdatedAt: t0, GateVerdict: wire.GateVerdict{State: "green", Ready: true, PR: 17,
				Summary: "GREEN code fix; changes code", At: t0}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("board ready (-want +got):\n%s", diff)
		}
		if l := logs.String(); l != "" {
			t.Errorf("logged %q, want nothing for a readable old verdict", l)
		}
	})

	t.Run("UI-11_a_malformed_verdict_is_unparsed_not_ready_and_logged_once", func(t *testing.T) {
		e, logs := newVerdictEnv(t, testLinks)
		gatingWith(t, e, projAlpha, "x", "ready #abc: GREEN")
		gatingWith(t, e, projAlpha, "ok", structured(t, green))
		snap := snapshot(t, e)
		b := boardOf(t, snap, projAlpha)
		if len(b.Ready) != 1 || b.Ready[0].ID != "ok" {
			t.Errorf("board ready = %+v, want only the readable task ok", b.Ready)
		}
		var reason string
		for _, w := range b.Waiting {
			if w.ID == "x" {
				reason = w.Reason
			}
		}
		if !strings.HasPrefix(reason, unparsedReason) {
			t.Errorf("waiting reason of x = %q, want it listed with %q", reason, unparsedReason)
		}
		got := taskOf(t, snap.Tasks, "x")
		want := &wire.GateVerdict{State: wire.VerdictUnparsed, Summary: "ready #abc: GREEN", At: t0}
		if diff := cmp.Diff(want, got.GateVerdict); diff != "" || got.PRURL != "" {
			t.Errorf("task x verdict (-want +got):\n%s pr_url %q", diff, got.PRURL)
		}
		openTasks(t, e)
		snapshot(t, e)
		if n := strings.Count(logs.String(), unparsedLog); n != 1 {
			t.Errorf("logged %q %d times, want once per event:\n%s", unparsedLog, n, logs.String())
		}
		if l := logs.String(); !strings.Contains(l, "task_id=x") || !strings.Contains(l, "project="+projAlpha) {
			t.Errorf("log = %q, want the task and project", l)
		}
	})

	t.Run("UI-11_a_forge_without_a_base_URL_leaves_pr_url_empty", func(t *testing.T) {
		e, _ := newVerdictEnv(t, testLinks)
		gatingWith(t, e, projGamma, "g1", structured(t, green))
		ready := boardOf(t, snapshot(t, e), projGamma).Ready
		if len(ready) != 1 || ready[0].PRURL != "" || ready[0].GateVerdict.PR != 42 {
			t.Errorf("gamma ready = %+v, want one ready PR 42 without pr_url", ready)
		}
	})

	t.Run("UI-11_without_PRLinks_pr_url_stays_empty", func(t *testing.T) {
		e, _ := newVerdictEnv(t, nil)
		gatingWith(t, e, projAlpha, "r1", structured(t, green))
		if got := taskOf(t, openTasks(t, e), "r1"); got.PRURL != "" || got.GateVerdict == nil {
			t.Errorf("task = %+v, want the verdict and no pr_url", got)
		}
	})

	t.Run("UI-11_a_task_without_a_verdict_has_none", func(t *testing.T) {
		e, _ := newVerdictEnv(t, testLinks)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "q1", Project: projAlpha, Shape: model.ShapePR})
		})
		if got := taskOf(t, openTasks(t, e), "q1"); got.GateVerdict != nil || got.PRURL != "" {
			t.Errorf("task = %+v, want no verdict and no pr_url", got)
		}
	})
}
