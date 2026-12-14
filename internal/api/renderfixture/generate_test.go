package renderfixture

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

func loadGenerated(t *testing.T, seed uint64) *Fixture {
	t.Helper()
	raw, err := GenerateJSON(seed)
	if err != nil {
		t.Fatalf("GenerateJSON(%d): %v", seed, err)
	}
	fx, err := Load(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("Load(generated %d): %v", seed, err)
	}
	return fx
}

// see SCENARIOS UI-R38: the same seed gives the same fixture byte for byte; another seed gives another.
func TestUIR38_GeneratedFixtureIsDeterministic(t *testing.T) {
	a, err := GenerateJSON(GeneratedSeed)
	if err != nil {
		t.Fatal(err)
	}
	b, err := GenerateJSON(GeneratedSeed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Error("two GenerateJSON(GeneratedSeed) calls differ; the generator must not read the clock or global randomness")
	}
	c, err := GenerateJSON(GeneratedSeed + 1)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a, c) {
		t.Error("another seed gave the same fixture; the seed is not used")
	}
}

// see SCENARIOS UI-R38: the generated fixture loads with 400 tasks across 6 projects, every task state, chains inside a
// project and a run per running task.
func TestUIR38_GeneratedFixtureHoldsHundredsOfTasksInEveryState(t *testing.T) {
	fx := loadGenerated(t, GeneratedSeed)
	all := slices.Concat(fx.Tasks, fx.Done)
	if len(all) != GeneratedTasks {
		t.Errorf("tasks = %d, want %d", len(all), GeneratedTasks)
	}
	if len(fx.Projects) != GeneratedProjects || len(fx.ProjectInfo) != GeneratedProjects {
		t.Errorf("projects = %d, project_info = %d, want %d", len(fx.Projects), len(fx.ProjectInfo), GeneratedProjects)
	}
	perProject := map[string]int{}
	states := map[model.TaskState]bool{}
	byID := map[model.TaskID]model.Task{}
	chains := 0
	for _, task := range all {
		perProject[task.Project]++
		states[task.State] = true
		byID[task.ID] = task
		if task.StateSince.IsZero() || task.StateSince.After(fx.Now) {
			t.Errorf("task %s: state_since %v, want a time before now %v", task.ID, task.StateSince, fx.Now)
		}
	}
	for _, p := range fx.Projects {
		if perProject[p] == 0 {
			t.Errorf("project %s has no task", p)
		}
	}
	for _, s := range model.AllTaskStates {
		if !states[s] {
			t.Errorf("no task in state %s", s)
		}
	}
	for _, task := range all {
		for _, dep := range task.After {
			chains++
			if d, ok := byID[dep]; !ok || d.Project != task.Project {
				t.Errorf("task %s waits on %s, which is not a task of its project", task.ID, dep)
			}
		}
	}
	if chains == 0 {
		t.Error("no task waits on another; the fixture needs chains for the edges")
	}
	running := map[model.TaskID]bool{}
	for _, r := range fx.Runs {
		running[r.TaskID] = true
	}
	for _, task := range fx.Tasks {
		if task.State == model.TaskRunning && !running[task.ID] {
			t.Errorf("running task %s has no run", task.ID)
		}
	}
	for _, task := range fx.Done {
		if task.State != model.TaskDone && task.State != model.TaskCanceled {
			t.Errorf("done list holds %s in state %s", task.ID, task.State)
		}
	}
}

// see SCENARIOS UI-R38: the fixture server serves the generated fixture's snapshot.
func TestUIR38_GeneratedFixtureServesSnapshot(t *testing.T) {
	fx := loadGenerated(t, GeneratedSeed)
	h, err := fx.Handler(Token)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	var snap wire.Snapshot
	if code := get(t, srv, "/api/v1/snapshot", &snap); code != http.StatusOK {
		t.Fatalf("GET /api/v1/snapshot = %d, want 200", code)
	}
	if len(snap.Tasks) < GeneratedTasks/2 {
		t.Errorf("snapshot has %d open tasks, want most of the %d", len(snap.Tasks), GeneratedTasks)
	}
}
