package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	listFew, listMany = 5, 50
	otherEvents       = 2000
	pagesPerTask      = 3

	headSHA         = "abc123"
	classFlaky      = "flaky"
	classCapability = "capability"
)

// listCost seeds n gating tasks with a verdict, a triage and otherEvents other events each, reopens the store with a
// cold page cache and counts what one task list reads.
func listCost(t *testing.T, n int) (queries, pages int64) {
	t.Helper()
	clk := clock.NewManual(t0)
	path := storetest.Path(t)
	seed := &env{st: storetest.OpenFile(t, path, clk, nil, store.WithoutSync())}
	for i := range n {
		id := "t" + strconv.Itoa(i)
		gatingWith(t, seed, projAlpha, id, "ready #17: GREEN code fix")
		seed.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTriaged, Project: projAlpha,
				TaskID: model.TaskID(id), Attrs: map[string]string{model.AttrTriageClass: "brief"}}); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha,
				TaskID: model.TaskID(id), Detail: "still working"})
			return err
		})
	}
	if err := seed.st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	fillTaskEvents(t, path, otherEvents-1)

	st := storetest.OpenFile(t, path, clk, nil, store.WithPageCount())
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clk, Registry: reg, Projects: fixed(configured)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	e := &env{st: st, clk: clk, srv: srv, reg: reg}
	q, p := st.Queries(), st.PageReads()
	if got := len(openTasks(t, e)); got != n {
		t.Fatalf("listed %d tasks, want %d", got, n)
	}
	queries, pages = st.Queries()-q, st.PageReads()-p
	return queries, pages
}

// fillTaskEvents copies each task's newest progress event n times.
func fillTaskEvents(t *testing.T, path string, n int) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	}()
	if _, err := db.ExecContext(context.Background(), `
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO events (type_id, project_id, task_id, run_no, at, detail)
		SELECT e.type_id, e.project_id, e.task_id, e.run_no, e.at, e.detail FROM n CROSS JOIN
		(SELECT * FROM events WHERE seq IN (SELECT MAX(seq) FROM events GROUP BY task_id)) e`, n); err != nil {
		t.Fatalf("fill the event log: %v", err)
	}
}

// see SCENARIOS AC-37: the list makes the same queries for any number of tasks and reads no event it does not show.
func TestAC37ListReadsItsEventFactsOnce(t *testing.T) {
	fewQ, fewP := listCost(t, listFew)
	manyQ, manyP := listCost(t, listMany)
	t.Logf("list: %d tasks %d queries %d pages; %d tasks %d queries %d pages", listFew, fewQ, fewP, listMany, manyQ, manyP)
	if fewQ != manyQ {
		t.Errorf("queries = %d for %d tasks and %d for %d, want the same", fewQ, listFew, manyQ, listMany)
	}
	if grew, most := manyP-fewP, int64(pagesPerTask*(listMany-listFew)); manyP == 0 || grew > most {
		t.Errorf("PageReads = %d then %d, grew %d; want at most %d", fewP, manyP, grew, most)
	}
}

// see SCENARIOS AC-37: the list shows the newest verdict and triage class, as the task's whole event log gives them.
func TestAC37ListBodyMatchesTheEventLog(t *testing.T) {
	e, _ := newVerdictEnv(t, testLinks)
	seedTasks(t, e, "none", "triaged")
	green := structured(t, model.GateVerdict{Gate: forgeGH, State: model.VerdictGreen, Ready: true, PR: 42,
		Repo: verdictRepo, Head: headSHA, Summary: "GREEN", At: t0})
	gatingWith(t, e, projAlpha, "verdict", "ready #1: GREEN old")
	gatingWith(t, e, projAlpha, "both", green)
	gatingWith(t, e, projAlpha, "bad", "ready #abc: GREEN")
	for _, ev := range []struct{ id, detail, class string }{
		{"verdict", green, ""}, {"both", "", "environment"}, {"both", "", classFlaky}, {"triaged", "", classCapability},
	} {
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			v := model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: model.TaskID(ev.id), Detail: ev.detail}
			if ev.class != "" {
				v.Type, v.Attrs = model.EventTriaged, map[string]string{model.AttrTriageClass: ev.class}
			}
			_, err := tx.AppendEvent(ctx, v)
			return err
		})
	}
	open, err := e.st.OpenTasks(context.Background())
	if err != nil {
		t.Fatalf("OpenTasks: %v", err)
	}
	s := &Server{cfg: Config{PRLinks: testLinks, Logger: slog.New(slog.DiscardHandler)}, unparsed: map[int64]bool{}}
	want := wire.Tasks{Tasks: []wire.Task{}}
	for _, task := range open {
		dto := taskDTO(task)
		evs, err := e.st.Events(context.Background(), task.ID)
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		for _, ev := range evs {
			switch ev.Type {
			case model.EventTriaged:
				dto.Triage = ev.Attrs[model.AttrTriageClass]
			case model.EventGateVerdict:
				dto.PRURL = ""
				s.applyVerdict(context.Background(), task, &dto, ev, model.Event{})
			}
		}
		want.Tasks = append(want.Tasks, dto)
	}
	wantBody, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	got := e.do(t, http.MethodGet, "/api/v1/tasks", ownerToken, nil)
	if diff := cmp.Diff(string(wantBody)+"\n", string(got.Body)); diff != "" {
		t.Errorf("list body (-want +got):\n%s", diff)
	}
}
