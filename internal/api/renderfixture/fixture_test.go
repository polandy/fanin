package renderfixture

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/palette"
	"github.com/polandy/fanin/internal/store"
)

const fixturePath = "../testdata/render/fixture.json"

func loadTestFixture(t *testing.T) *Fixture {
	t.Helper()
	f, err := os.Open(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	fx, err := Load(f)
	if err != nil {
		t.Fatalf("Load(%s): %v", fixturePath, err)
	}
	t.Cleanup(func() {
		if err := fx.Close(); err != nil {
			t.Error(err)
		}
	})
	return fx
}

func get(t *testing.T, srv *httptest.Server, path string, out any) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("GET %s: decode: %v", path, err)
		}
	}
	return resp.StatusCode
}

// see SCENARIOS UI-1: the fixture loads and the real server serves its snapshot and the embedded UI.
func TestUI1_FixtureServesSnapshot(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	var snap wire.Snapshot
	if code := get(t, srv, "/api/v1/snapshot", &snap); code != http.StatusOK {
		t.Fatalf("snapshot status = %d, want 200", code)
	}
	if got := len(snap.Projects); got != 5 {
		t.Errorf("projects = %v, want 5", snap.Projects)
	}
	if len(snap.Questions) < 2 {
		t.Errorf("questions = %d, want at least 2 open", len(snap.Questions))
	}
	ready := 0
	for _, b := range snap.Board {
		ready += len(b.Ready)
	}
	if ready < 2 {
		t.Errorf("ready PRs = %d, want at least 2", ready)
	}
	if len(snap.Holds) < 2 {
		t.Errorf("holds = %d, want at least 2", len(snap.Holds))
	}
	if len(snap.Runs) < 3 {
		t.Errorf("runs = %d, want at least 3", len(snap.Runs))
	}
	warned := 0
	for _, host := range snap.Hosts {
		if host.Warning != "" {
			warned++
		}
	}
	if len(snap.Hosts) != 3 || warned != 1 {
		t.Errorf("hosts = %+v, want 3 hosts, 1 unreachable", snap.Hosts)
	}
	if snap.LastSeq == 0 {
		t.Error("last_seq = 0, want the fixture's events")
	}
	if code := get(t, srv, "/ui/", nil); code != http.StatusOK {
		t.Errorf("GET /ui/ = %d, want 200", code)
	}
}

// see SCENARIOS UI-1: the fixture clock is fixed, so two snapshots agree and the stream has no live changes.
func TestUI1_FixtureClockIsFixed(t *testing.T) {
	fx := loadTestFixture(t)
	if a, b := fx.Clock().Now(), fx.Clock().Now(); !a.Equal(b) || !a.Equal(fx.Now) {
		t.Errorf("clock moved: %v, %v, fixture now %v", a, b, fx.Now)
	}
	if _, err := fx.Source().OpenTasks(context.Background()); err != nil {
		t.Errorf("OpenTasks: %v", err)
	}
}

// see SCENARIOS UI-1: a malformed fixture is an error that names the problem.
func TestUI1_MalformedFixtureIsError(t *testing.T) {
	cases := []struct{ name, json, want string }{
		{"not json", `{`, "fixture"},
		{"unknown field", `{"now":"2026-11-28T12:00:00Z","projcts":[]}`, "projcts"},
		{"no time", `{"projects":["a"]}`, "now"},
		{"task without project", `{"now":"2026-11-28T12:00:00Z","projects":["a"],"tasks":[{"ID":"t1","State":"queued"}]}`, "t1"},
		{"run of an unknown task", `{"now":"2026-11-28T12:00:00Z","projects":["a"],"runs":[{"ID":"r1","TaskID":"nope"}]}`, "nope"},
		{"unknown state", `{"now":"2026-11-28T12:00:00Z","projects":["a"],"tasks":[{"ID":"t1","Project":"a","State":"sleeping"}]}`, "sleeping"},
		{"project info of an unknown project", `{"now":"2026-11-28T12:00:00Z","projects":["a"],"project_info":[{"name":"b"}]}`, `"b"`}, // see SCENARIOS UI-6
		{"project info with a colour outside the palette", `{"now":"2026-11-28T12:00:00Z","projects":["a"],"project_info":[{"name":"a","color":"pink"}]}`, "pink"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(strings.NewReader(tc.json))
			if err == nil {
				t.Fatal("Load = nil error, want one")
			}
			if !errors.Is(err, ErrFixture) {
				t.Errorf("error = %v, want ErrFixture", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

// see SCENARIOS UI-7, UI-8: the fixture's board fills every pipeline stage and the failed list.
func TestUI7_FixtureCoversEveryStage(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var snap wire.Snapshot
	if code := get(t, srv, "/api/v1/snapshot", &snap); code != http.StatusOK {
		t.Fatalf("snapshot status = %d, want 200", code)
	}
	got := map[string]int{}
	for _, b := range snap.Board {
		got["next"] += len(b.Next)
		got["waiting"] += len(b.Waiting)
		got["running section"] += len(b.Running)
		got["done section"] += b.Done.Count
		got["failed section"] += b.Failed.Count
		for _, g := range b.Gating {
			got[g.Stage]++
		}
	}
	for _, stage := range []string{"next", "waiting", "running section", wire.GateStageChecking, wire.GateStageReady,
		wire.GateStageMerging, "done section", "failed section"} {
		if got[stage] == 0 {
			t.Errorf("stage %q is empty in the fixture board: %v", stage, got)
		}
	}
}

// see SCENARIOS UI-27: the fixture has a planned and a stuck wait, on the tasks and on the board.
func TestUI27_FixtureShowsPlannedAndStuckWaits(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var snap wire.Snapshot
	if code := get(t, srv, "/api/v1/snapshot", &snap); code != http.StatusOK {
		t.Fatalf("snapshot status = %d, want 200", code)
	}
	onTasks, onBoard := map[string]int{}, map[string]int{}
	for _, task := range snap.Tasks {
		if task.Waiting != nil {
			onTasks[task.Waiting.WaitKind]++
		}
	}
	for _, b := range snap.Board {
		for _, x := range append(slices.Clone(b.Next), b.Waiting...) {
			if x.Blocked {
				onBoard[x.WaitKind]++
			}
		}
	}
	for _, c := range []model.WaitClass{model.WaitPlanned, model.WaitStuck} {
		if onTasks[string(c)] == 0 || onBoard[string(c)] == 0 {
			t.Errorf("no %s wait in the fixture: tasks %v, board %v", c, onTasks, onBoard)
		}
	}
}

// see SCENARIOS UI-1: an empty owner token is refused, never served open.
func TestUI1_EmptyTokenIsError(t *testing.T) {
	fx := loadTestFixture(t)
	if _, err := fx.Handler(""); err == nil {
		t.Fatal("Handler(\"\") = nil error, want one")
	}
}

// see SCENARIOS UI-3: the fixture's runs carry host, kind, runtime and model; a run of a project outside the
// fixture's kinds leaves kind and runtime empty.
func TestUI3_FixtureRunsCarryWhereAndHow(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var snap wire.Snapshot
	if code := get(t, srv, "/api/v1/snapshot", &snap); code != http.StatusOK {
		t.Fatalf("snapshot status = %d, want 200", code)
	}
	var withKind, withHost int
	for _, r := range snap.Runs {
		if r.Host != "" {
			withHost++
		}
		if r.Kind != "" && r.Runtime != "" {
			withKind++
		}
	}
	if withHost == 0 || withKind == 0 {
		t.Errorf("runs with host = %d, with kind and runtime = %d, want both above 0: %+v", withHost, withKind, snap.Runs)
	}
}

// see SCENARIOS UI-3: a kinds entry whose kind has no runtime, or a fixture without kinds, still loads.
func TestUI3_FixtureKindsMayBeEmpty(t *testing.T) {
	fx, err := Load(strings.NewReader(`{"now":"2026-11-28T12:00:00Z","projects":["a"]}`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if kind, rt := fx.Kind("a", ""); kind != "" || rt != "" {
		t.Errorf("Kind = %q, %q, want both empty", kind, rt)
	}
}

// see SCENARIOS UI-6: the fixture's snapshot carries project_info for every project: JIT-Pack's override colour, a
// paused project, and the host and slots of each.
func TestUI6_FixtureProjectInfo(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var snap wire.Snapshot
	if code := get(t, srv, "/api/v1/snapshot", &snap); code != http.StatusOK {
		t.Fatalf("snapshot status = %d, want 200", code)
	}
	if len(snap.ProjectInfo) != len(snap.Projects) {
		t.Fatalf("project_info = %+v, want one entry per project of %v", snap.ProjectInfo, snap.Projects)
	}
	paused := 0
	for i, p := range snap.ProjectInfo {
		if p.Name != snap.Projects[i] || p.Host == "" || p.MaxParallel == 0 || p.Color == "" || p.Error != "" {
			t.Errorf("project_info[%d] = %+v, want %q with host, slots, colour and no error", i, p, snap.Projects[i])
		}
		if p.Paused {
			paused++
		}
		if p.Name == "JIT-Pack" && (p.Color != palette.Orange || p.ColorSource != wire.ColorOverride) {
			t.Errorf("JIT-Pack colour = %q (%q), want the override %q", p.Color, p.ColorSource, palette.Orange)
		}
	}
	if paused != 1 {
		t.Errorf("paused projects = %d, want 1", paused)
	}
}

// see SCENARIOS UI-9: the fixture's hosts carry their load: a busy host, a host without projects and an unreachable
// host that keeps its load and the time it was last read.
func TestUI9_FixtureHostsCarryTheirLoad(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var snap wire.Snapshot
	if code := get(t, srv, "/api/v1/snapshot", &snap); code != http.StatusOK {
		t.Fatalf("snapshot status = %d, want 200", code)
	}
	var busy, empty, stale int
	for _, host := range snap.Hosts {
		switch {
		case !host.Reachable && host.LastSeen != nil && host.Capacity > 0 && len(host.Projects) > 0:
			stale++
		case host.Reachable && host.Capacity == 0 && len(host.Projects) == 0:
			empty++
		case host.Reachable && host.Used > 0 && host.Capacity > 0:
			busy++
		}
	}
	if busy != 1 || empty != 1 || stale != 1 {
		t.Errorf("hosts = %+v, want one busy, one without projects and one unreachable with its load", snap.Hosts)
	}
}

// see SCENARIOS UI-42, UI-43, UI-44: the fixture's idle host carries a long sentence that names its task, for the
// width checks, and the snapshot names host_idle as an event that changes it.
func TestUI42_FixtureHostIsIdle(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var snap wire.Snapshot
	if code := get(t, srv, "/api/v1/snapshot", &snap); code != http.StatusOK {
		t.Fatalf("snapshot status = %d, want 200", code)
	}
	var idle []*wire.HostIdle
	for _, host := range snap.Hosts {
		if host.Idle != nil {
			idle = append(idle, host.Idle)
		}
	}
	if len(idle) != 1 || len(idle[0].Sentence) < 200 || idle[0].Task == "" || !strings.Contains(idle[0].Sentence, idle[0].Task) {
		t.Errorf("idle blocks = %+v, want one with a sentence of 200 characters or more that names its task", idle)
	}
	if !slices.Contains(snap.Stream.RefreshTypes, string(model.EventHostIdle)) {
		t.Errorf("refresh_types = %v, want %s", snap.Stream.RefreshTypes, model.EventHostIdle)
	}
}

// post sends an empty POST with the fixture token as the given client ("" for none) and returns the status and the
// error code of the answer.
func post(t *testing.T, srv *httptest.Server, path, client string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+path, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+Token)
	if client != "" {
		req.Header.Set(ClientHeader, client)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body wire.ErrorBody
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body.Error.Code
}

// arm arms the switch with answer for client and returns the status and the error code of the answer.
func arm(t *testing.T, srv *httptest.Server, answer, client string) (int, string) {
	t.Helper()
	query := url.Values{"answer": {answer}}
	if client != "" {
		query.Set(ClientParam, client)
	}
	return post(t, srv, NextAnswerPath+"?"+query.Encode(), "")
}

const (
	switchCommand = "/api/v1/tasks/stella-cdn-1/answer"
	clientA       = "client-a"
	clientB       = "client-b"
)

// switchServer serves the fixture with its error switch.
func switchServer(t *testing.T) *httptest.Server {
	t.Helper()
	h, err := loadTestFixture(t).Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

// see SCENARIOS UI-R05: the client's next owner command answers what the switch says, once; the switch refuses an
// unknown answer and an arming without a client.
func TestUIR05_NextAnswerSwitch(t *testing.T) {
	srv := switchServer(t)
	_, unarmed := post(t, srv, switchCommand, clientA)
	for _, tc := range []struct {
		answer string
		status int
		code   string
	}{
		{"stale", http.StatusConflict, wire.CodeStale},
		{"409", http.StatusConflict, wire.CodeConflict},
		{"503", http.StatusServiceUnavailable, wire.CodeBusy},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			if status, _ := arm(t, srv, tc.answer, clientA); status != http.StatusNoContent {
				t.Fatalf("arming %s = %d, want 204", tc.answer, status)
			}
			if status, code := post(t, srv, switchCommand, clientA); status != tc.status || code != tc.code {
				t.Errorf("armed command = %d %q, want %d %q", status, code, tc.status, tc.code)
			}
			if _, code := post(t, srv, switchCommand, clientA); code != unarmed {
				t.Errorf("second command answered %q, want the unarmed answer %q: the switch fires once", code, unarmed)
			}
		})
	}
	for name, tc := range map[string]struct{ answer, client string }{
		"unknown answer": {"teapot", clientA},
		"no client":      {"stale", ""},
	} {
		t.Run(name, func(t *testing.T) {
			if status, code := arm(t, srv, tc.answer, tc.client); status != http.StatusBadRequest || code != wire.CodeBadRequest {
				t.Errorf("arming = %d %q, want 400 bad_request", status, code)
			}
			for _, client := range []string{clientA, ""} {
				if _, code := post(t, srv, switchCommand, client); code != unarmed {
					t.Errorf("command of client %q answered %q, want the unarmed answer %q: a refused switch arms nothing", client, code, unarmed)
				}
			}
		})
	}
}

// see SCENARIOS UI-R05: an armed answer waits for its own client; the commands of other clients, which the browser
// tests send to the same fixture at the same time, get their real answer and leave it armed.
func TestUIR05_NextAnswerSwitchIsPerClient(t *testing.T) {
	srv := switchServer(t)
	_, unarmed := post(t, srv, switchCommand, clientA)
	if status, _ := arm(t, srv, "stale", clientA); status != http.StatusNoContent {
		t.Fatalf("arming for %s = %d, want 204", clientA, status)
	}
	if status, _ := arm(t, srv, "503", clientB); status != http.StatusNoContent {
		t.Fatalf("arming for %s = %d, want 204", clientB, status)
	}
	if _, code := post(t, srv, switchCommand, ""); code != unarmed {
		t.Errorf("command without a client answered %q, want the unarmed answer %q", code, unarmed)
	}
	if status, code := post(t, srv, switchCommand, clientB); status != http.StatusServiceUnavailable || code != wire.CodeBusy {
		t.Errorf("command of %s = %d %q, want 503 %q", clientB, status, code, wire.CodeBusy)
	}
	if status, code := post(t, srv, switchCommand, clientA); status != http.StatusConflict || code != wire.CodeStale {
		t.Errorf("command of %s = %d %q, want 409 %q: another client's command took its answer", clientA, status, code, wire.CodeStale)
	}
}

// see SCENARIOS UI-R05: the fixture lists every event type, so a browser test can tell which ones the page listens to.
func TestUIR05_EventTypesRoute(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var got []string
	if status := get(t, srv, EventTypesPath, &got); status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", EventTypesPath, status)
	}
	if len(got) != len(model.AllEventTypes) || got[0] != string(model.AllEventTypes[0]) {
		t.Errorf("event types = %v, want model.AllEventTypes %v", got, model.AllEventTypes)
	}
}

// see SCENARIOS UI-R12: the large render fixture loads and holds 8 projects with about 120 open tasks in one.
func TestUIR12_LargeFixtureLoads(t *testing.T) {
	f, err := os.Open("../testdata/render/large.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	fx, err := Load(f)
	if err != nil {
		t.Fatalf("Load(large.json): %v", err)
	}
	open := map[string]int{}
	for _, task := range fx.Tasks {
		open[task.Project]++
	}
	if len(fx.Projects) != 8 {
		t.Errorf("projects = %d, want 8", len(fx.Projects))
	}
	if open["harbor"] < 120 {
		t.Errorf("open tasks of harbor = %d, want at least 120", open["harbor"])
	}
}

// see SCENARIOS UI-R20: the fixture serves the stats routes from its stats rows, narrowed to the asked window.
func TestUIR20_FixtureServesStats(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	merged := func(rng string) float64 {
		t.Helper()
		var s wire.StatsSummary
		if code := get(t, srv, "/api/v1/stats/summary?range="+rng, &s); code != http.StatusOK {
			t.Fatalf("summary %s status = %d, want 200", rng, code)
		}
		for _, m := range s.Metrics {
			if m.Metric == "merged" && m.Value != nil {
				return *m.Value
			}
		}
		t.Fatalf("summary %s has no merged value: %+v", rng, s.Metrics)
		return 0
	}
	if day, hour, month := merged("24h"), merged("1h"), merged("30d"); hour >= day || day >= month || hour == 0 {
		t.Errorf("merged 1h/24h/30d = %v/%v/%v, want 0 < 1h < 24h < 30d", hour, day, month)
	}
	var b wire.StatsBreakdown
	if code := get(t, srv, "/api/v1/stats/breakdown?metric=merged&by=project&range=24h", &b); code != http.StatusOK {
		t.Fatalf("breakdown status = %d, want 200", code)
	}
	if len(b.Groups) < 2 || len(b.Groups) >= len(fx.Projects) {
		t.Errorf("breakdown groups = %+v, want at least 2 projects and one without a merge", b.Groups)
	}
}

func TestUIR21_FixtureServesDrill(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	var tasks wire.StatsTasks
	if code := get(t, srv, "/api/v1/stats/tasks?metric=cycle_time_p50&range=24h", &tasks); code != http.StatusOK {
		t.Fatalf("tasks status = %d, want 200", code)
	}
	if len(tasks.Tasks) == 0 {
		t.Errorf("tasks for cycle_time_p50 = none, want the drill-down rows of the shot")
	}
	for _, q := range []string{"metric=slot_utilisation&by=host", "metric=tokens&by=model", "metric=ci_red_ratio&by=project"} {
		var b wire.StatsBreakdown
		if code := get(t, srv, "/api/v1/stats/breakdown?"+q+"&range=24h", &b); code != http.StatusOK {
			t.Fatalf("breakdown %s status = %d, want 200", q, code)
		}
		if len(b.Groups) == 0 {
			t.Errorf("breakdown %s has no groups, want at least one for the cards", q)
		}
	}
	var health wire.StatsHealth
	if code := get(t, srv, "/api/v1/stats/health", &health); code != http.StatusOK {
		t.Fatalf("health status = %d, want 200", code)
	}
}

// see SCENARIOS UI-R20: the fixture serves the stats marker list from its marker rows, narrowed to the asked window.
func TestUIR20_FixtureServesStatsMarkers(t *testing.T) {
	fx := loadTestFixture(t)
	fx.Markers = []model.Marker{
		{ID: 1, At: fx.Now.Add(-2 * time.Hour), Kind: model.MarkerRelease, Label: "v1.2.0"},
		{ID: 2, At: fx.Now.Add(-48 * time.Hour), Kind: model.MarkerManual, Label: "older"},
	}
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	var all, day wire.StatsMarkers
	if code := get(t, srv, "/api/v1/stats/markers", &all); code != http.StatusOK {
		t.Fatalf("markers status = %d, want 200", code)
	}
	if code := get(t, srv, "/api/v1/stats/markers?range=24h", &day); code != http.StatusOK {
		t.Fatalf("markers 24h status = %d, want 200", code)
	}
	if len(all.Markers) != 2 || len(day.Markers) != 1 || day.Markers[0].Label != "v1.2.0" {
		t.Errorf("markers all/24h = %+v / %+v, want both / only v1.2.0", all.Markers, day.Markers)
	}
}

// see SCENARIOS RC-14: the fixture serves its lessons memory, narrowed to a project, and refuses a removal.
func TestRC14_FixtureServesLessons(t *testing.T) {
	fx := loadTestFixture(t)
	fx.Lessons = []model.LearnEntry{{ID: 1, Project: "p", Cause: model.RedLint, Rule: "Wrap errors.", Hits: 2},
		{ID: 2, Project: "q", Cause: model.RedTest, Rule: "Run all.", Hits: 1}}
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var all, one wire.StatsLessons
	if code := get(t, srv, "/api/v1/stats/lessons", &all); code != http.StatusOK || len(all.Projects) != 2 {
		t.Fatalf("lessons = %d, %+v; want 200 with two projects", code, all)
	}
	if code := get(t, srv, "/api/v1/stats/lessons?project=q", &one); code != http.StatusOK || len(one.Projects) != 1 {
		t.Errorf("lessons of q = %d, %+v; want q only", code, one)
	}
	if err := (lessonsReader{fx}).DeleteLearnEntry(context.Background(), "p", 1); err == nil {
		t.Error("DeleteLearnEntry on the fixture = nil error, want a refusal")
	}
}

// see SCENARIOS VF-40: the fixture has no evidence, and the task page's evidence read still answers 200 with no runs.
func TestVF40_FixtureEvidenceListIsEmptyNot500(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var snap wire.Snapshot
	if code := get(t, srv, "/api/v1/snapshot", &snap); code != http.StatusOK || len(snap.Tasks) == 0 {
		t.Fatalf("snapshot status = %d, tasks = %d, want 200 and some", code, len(snap.Tasks))
	}
	var list wire.EvidenceList
	if code := get(t, srv, "/api/v1/tasks/"+snap.Tasks[0].ID+"/evidence", &list); code != http.StatusOK || len(list.Runs) != 0 {
		t.Errorf("evidence status = %d, runs = %d, want 200 and none", code, len(list.Runs))
	}
}

// see SCENARIOS IN-13: the fixture serves an editable queued task with its edit history, so the browser test and the
// shooter render the Edit action and the history against the real API.
func TestIN13_FixtureServesAnEditableTaskWithEdits(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var d wire.TaskDetail
	if code := get(t, srv, "/api/v1/tasks/fanin-cutover-3", &d); code != http.StatusOK {
		t.Fatalf("task status = %d, want 200", code)
	}
	if !d.Task.Editable || len(d.Edits) != 1 || d.Edits[0].Actor != model.ActorOwner || d.Edits[0].Before.Text == "" {
		t.Errorf("task = editable %v, edits %+v; want an editable task with one owner edit that keeps the old text",
			d.Task.Editable, d.Edits)
	}
}

// see SCENARIOS UI-R30: the fixture serves a queue per project, the ready tasks numbered from 1, then the waiting ones.
func TestUIR30_FixtureServesQueue(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var q wire.QueueView
	if code := get(t, srv, "/api/v1/queue", &q); code != http.StatusOK {
		t.Fatalf("queue status = %d, want 200", code)
	}
	if len(q.Projects) != len(fx.Projects) {
		t.Fatalf("queue lists %d projects, want %d", len(q.Projects), len(fx.Projects))
	}
	ready, waiting := 0, 0
	for _, p := range q.Projects {
		next := 1
		for _, e := range p.Entries {
			switch {
			case e.Position == next:
				next++
				ready++
			case e.Position == 0 && e.Wait != nil && e.Wait.Kind == string(model.WaitPredecessor) && e.Wait.BlockedBy != "":
				waiting++
			default:
				t.Errorf("%s: entry %s has position %d (want %d) or a wait %+v that is no predecessor", p.Project, e.ID, e.Position, next, e.Wait)
			}
		}
	}
	if ready == 0 || waiting == 0 {
		t.Errorf("the fixture queue has %d ready and %d waiting entries, want both", ready, waiting)
	}
}

// see SCENARIOS LR-9: the fixture serves its learn tasks, narrowed to the asked project.
func TestLR9_FixtureServesLearnTasks(t *testing.T) {
	fx := loadTestFixture(t)
	fx.Learn = []model.LearnRow{
		{LearnTask: model.LearnTask{TaskID: "a-1", Project: "alpha", Cause: model.RedLint, Count: 5}},
		{LearnTask: model.LearnTask{TaskID: "b-1", Project: "beta", Cause: model.RedTest, Count: 6}},
	}
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var all, alpha wire.StatsLearn
	if code := get(t, srv, "/api/v1/stats/learn", &all); code != http.StatusOK {
		t.Fatalf("learn status = %d, want 200", code)
	}
	if code := get(t, srv, "/api/v1/stats/learn?project=alpha", &alpha); code != http.StatusOK {
		t.Fatalf("learn alpha status = %d, want 200", code)
	}
	if len(all.Tasks) != 2 || len(alpha.Tasks) != 1 || alpha.Tasks[0].Task != "a-1" {
		t.Errorf("learn all/alpha = %+v / %+v, want both / only a-1", all.Tasks, alpha.Tasks)
	}
}

// see SCENARIOS UI-R42: the fixture source lists its confirmations by status; a pending one past its expiry is expired.
func TestUIR42_FixtureConfirmationsByStatus(t *testing.T) {
	fx := loadTestFixture(t)
	now := fx.Clock().Now()
	fx.Confirmations = []model.Confirmation{
		{ID: "cf-2", Action: model.ConfirmCancel, Task: "a", ExpiresAt: now.Add(time.Minute), Status: model.ConfirmPending},
		{ID: "cf-1", Action: model.ConfirmGo, Task: "b", ExpiresAt: now, Status: model.ConfirmPending},
		{ID: "cf-0", Action: model.ConfirmGo, Task: "c", ExpiresAt: now.Add(time.Hour), Status: model.ConfirmApproved},
	}
	ids := func(status model.ConfirmStatus) []string {
		cs, err := fx.Source().Confirmations(context.Background(), status)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range cs {
			out = append(out, c.ID)
		}
		return out
	}
	for status, want := range map[model.ConfirmStatus][]string{
		model.ConfirmPending: {"cf-2"}, model.ConfirmExpired: {"cf-1"}, model.ConfirmApproved: {"cf-0"},
	} {
		if got := ids(status); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", status, got, want)
		}
	}
}

// see SCENARIOS UT-4: the fixture source shows the pending confirmations and the expired ones of the last day.
func TestUT4_FixtureShownConfirmations(t *testing.T) {
	fx := loadTestFixture(t)
	now := fx.Clock().Now()
	row := func(id string, action model.ConfirmAction, task model.TaskID, expires time.Duration, st model.ConfirmStatus) model.Confirmation {
		return model.Confirmation{ID: id, Action: action, Task: task, ExpiresAt: now.Add(expires), Status: st}
	}
	dismissed := row("cf-4", model.ConfirmGo, "d", -time.Minute, model.ConfirmExpired)
	dismissed.DismissedAt = now
	fx.Confirmations = []model.Confirmation{
		row("cf-1", model.ConfirmGo, "a", -time.Hour, model.ConfirmPending),
		row("cf-2", model.ConfirmGo, "b", -time.Minute, model.ConfirmExpired),
		row("cf-3", model.ConfirmGo, "c", -model.ConfirmationShown, model.ConfirmExpired),
		dismissed,
		row("cf-5", model.ConfirmGo, "e", -time.Minute, model.ConfirmExpired),
		row("cf-6", model.ConfirmGo, "e", time.Hour, model.ConfirmApproved),
		row("cf-7", model.ConfirmGo, "f", -time.Minute, model.ConfirmDenied),
		row("cf-8", model.ConfirmCancel, "b", time.Hour, model.ConfirmPending),
		row("cf-9", model.ConfirmCancel, "a", time.Minute, model.ConfirmPending),
	}
	cs, err := fx.Source().ShownConfirmations(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cs {
		got = append(got, c.ID+" "+string(c.Status))
	}
	want := []string{"cf-9 pending", "cf-8 pending", "cf-2 expired", "cf-1 expired"}
	if !slices.Equal(got, want) {
		t.Errorf("shown = %v, want %v", got, want)
	}
}

// see SCENARIOS UI-R17, AC-35, AC-36: the fixture serves its decisions as the log and on the task read, and keeps them read-only.
func TestUIR17_FixtureServesDecisions(t *testing.T) {
	fx := loadTestFixture(t)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var page wire.Decisions
	if code := get(t, srv, "/api/v1/decisions?limit=3", &page); code != http.StatusOK || len(page.Decisions) != 3 || page.Total != len(fx.Decisions) || page.NextBefore == "" {
		t.Fatalf("log page = %d, %d rows, total %d, next %q; want 3 rows and a next page", code, len(page.Decisions), page.Total, page.NextBefore)
	}
	var rest wire.Decisions
	get(t, srv, "/api/v1/decisions?limit=50&before="+page.NextBefore, &rest)
	if len(page.Decisions)+len(rest.Decisions) != len(fx.Decisions) {
		t.Errorf("two pages hold %d decisions, want %d", len(page.Decisions)+len(rest.Decisions), len(fx.Decisions))
	}
	var stella wire.Decisions
	get(t, srv, "/api/v1/decisions?project=Stella&state=void&q=SRCSET", &stella)
	if len(stella.Decisions) != 1 || stella.Decisions[0].State != string(model.DecisionVoid) {
		t.Errorf("filtered log = %+v, want the one void Stella decision", stella.Decisions)
	}
	var open wire.Decisions
	get(t, srv, "/api/v1/decisions?open=true", &open)
	if len(open.Decisions) == 0 || slices.ContainsFunc(open.Decisions, func(d wire.Decision) bool { return d.State != string(model.DecisionPending) }) {
		t.Errorf("open=true = %+v, want only pending decisions", open.Decisions)
	}
	if code := get(t, srv, "/api/v1/decisions?before=zzz", nil); code != http.StatusBadRequest {
		t.Errorf("bad cursor = %d, want 400", code)
	}
	var detail wire.TaskDetail
	get(t, srv, "/api/v1/tasks/fanin-relay-6", &detail)
	if len(detail.Decisions) != 2 || detail.Decisions[0].SpecPath == "" || detail.DecisionsSummary == "" {
		t.Errorf("task read decisions = %+v, summary %q; want two with their spec paths", detail.Decisions, detail.DecisionsSummary)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/api/v1/decisions/dec-1/overturn", strings.NewReader(`{"text":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Error("overturn on the fixture answered 200; it keeps its decisions as they are")
	}
}

// see SCENARIOS UT-14: the fixture serves the owner actors' events, newest first, and its confirmations by id.
func TestUT14_FixtureOwnerActReads(t *testing.T) {
	ctx := context.Background()
	fx := loadTestFixture(t)
	fx.Events = []model.Event{
		{Seq: 1, Type: model.EventTaskReleased, Actor: "anna"},
		{Seq: 2, Type: model.EventTaskReleased, Actor: model.ActorQueue},
		{Seq: 3, Type: model.EventTaskReleased, Actor: "anna"},
	}
	fx.Confirmations = []model.Confirmation{{ID: "cf-1", Action: model.ConfirmGo}}
	src := fx.Source()
	evs, err := src.OwnerActEvents(ctx, []model.EventType{model.EventTaskReleased}, 3, 10)
	if err != nil || len(evs) != 1 || evs[0].Seq != 1 {
		t.Errorf("OwnerActEvents = %+v, %v; want event 1", evs, err)
	}
	if c, err := src.ConfirmationByID(ctx, "cf-1"); err != nil || c.Action != model.ConfirmGo {
		t.Errorf("ConfirmationByID = %+v, %v; want the go", c, err)
	}
	if _, err := src.ConfirmationByID(ctx, "cf-2"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown id = %v, want ErrNotFound", err)
	}
}
