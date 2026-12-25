// Package renderfixture serves the real api.Server and the embedded web UI from a fixed fixture, for the CI render
// check (docs/dev/spec/ui.md "Render check"). It has no workers, no network and no store file.
package renderfixture

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/deploy"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// Token is the owner token of the fixture server; it opens nothing but the fixture.
const Token = "render-fixture-token"

// ErrFixture is returned for a fixture that does not parse or does not hold together.
var ErrFixture = errors.New("renderfixture: invalid fixture")

// Fixture is the data the fixture server shows. Tasks and Done are model tasks (Go field names); Hosts is the
// fleet answer as the API sends it.
type Fixture struct {
	// Now is the fixed time of the server's clock.
	Now      time.Time `json:"now"`
	Projects []string  `json:"projects"`
	// Kinds maps a project to its worker kind and Runtimes a kind to its runtime.
	Kinds    map[string]string `json:"kinds"`
	Runtimes map[string]string `json:"runtimes"`
	// ProjectInfo is the config part of each project; a project without an entry gets an error entry.
	ProjectInfo []Project             `json:"project_info"`
	Tasks       []model.Task          `json:"tasks"`
	Done        []model.Task          `json:"done"`
	Runs        []model.Run           `json:"runs"`
	Questions   []model.OwnerQuestion `json:"questions"`
	// Confirmations are the go and cancel confirmations; the snapshot lists the pending ones (SCENARIOS UI-R42).
	Confirmations []model.Confirmation `json:"confirmations"`
	Holds         []model.Hold         `json:"holds"`
	Locks         []model.Lock         `json:"locks"`
	Events        []model.Event        `json:"events"`
	// Edits are the edits of the never-started tasks the task page shows (SCENARIOS IN-7).
	Edits []model.TaskEdit `json:"edits"`
	Hosts []wire.Host      `json:"hosts"`
	// Stats is what the stats routes read (Go field names); each read keeps the rows of its window.
	Stats model.Data `json:"stats"`
	// Markers are the change markers the stats routes list; each read keeps the markers of its window.
	Markers []model.Marker `json:"markers"`
	// Learn are the learn tasks GET /api/v1/stats/learn lists (SCENARIOS LR-9).
	Learn []model.LearnRow `json:"learn"`
	// Lessons are the lessons memory GET /api/v1/stats/lessons lists (SCENARIOS RC-14).
	Lessons []model.LearnEntry `json:"lessons"`
	// GateRecords are the stored gate readings of the gating tasks (Go field names, SCENARIOS GH-84).
	GateRecords []model.GateRecord `json:"gate_records"`
	// Decisions are the worker decisions the decisions log and the task read show (Go field names).
	Decisions []model.Decision `json:"decisions"`
	clock     *clock.Manual
	// temp are the directories Handler made; Close removes them.
	temp []string
}

// Project is a project's config as the fixture states it: Color is the override, empty for the derived colour.
type Project struct {
	Name        string `json:"name"`
	Host        string `json:"host"`
	Forge       string `json:"forge"`
	MaxParallel int    `json:"max_parallel"`
	Color       string `json:"color"`
	Paused      bool   `json:"paused"`
}

// Load reads and checks a fixture; unknown fields are an error.
func Load(r io.Reader) (*Fixture, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%w: read: %w", ErrFixture, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var f Fixture
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%w: parse: %w; fix the fixture JSON", ErrFixture, err)
	}
	if err := f.validate(); err != nil {
		return nil, err
	}
	byCreated := func(a, b model.Task) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(string(a.ID), string(b.ID))
	}
	slices.SortFunc(f.Tasks, byCreated)
	slices.SortFunc(f.Done, byCreated)
	slices.SortFunc(f.Events, func(a, b model.Event) int { return int(a.Seq - b.Seq) })
	f.clock = clock.NewManual(f.Now)
	return &f, nil
}

func (f *Fixture) validate() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrFixture, fmt.Sprintf(format, args...))
	}
	if f.Now.IsZero() {
		return bad(`"now" is missing; set it to an RFC 3339 time`)
	}
	projects := map[string]bool{}
	for _, p := range f.Projects {
		projects[p] = true
	}
	for _, p := range f.ProjectInfo {
		if !projects[p.Name] {
			return bad("project_info names project %q, which is not in \"projects\"; add it or drop the entry", p.Name)
		}
		if _, _, err := api.ProjectColor(p.Name, f.colors()); err != nil {
			return bad("project_info: %v", err)
		}
	}
	known := map[model.TaskID]bool{}
	for _, t := range slices.Concat(f.Tasks, f.Done) {
		if !projects[t.Project] {
			return bad("task %q names project %q, which is not in \"projects\"; add it or fix the task", t.ID, t.Project)
		}
		if _, err := model.ParseTaskState(string(t.State)); err != nil {
			return bad("task %q: %v", t.ID, err)
		}
		known[t.ID] = true
	}
	for _, r := range f.Runs {
		if !known[r.TaskID] {
			return bad("run %q names task %q, which is not in \"tasks\" or \"done\"", r.ID, r.TaskID)
		}
		if _, err := model.ParseRunState(string(r.State)); err != nil {
			return bad("run %q: %v", r.ID, err)
		}
	}
	for _, q := range f.Questions {
		if err := q.Validate(); err != nil {
			return bad("question %q: %v", q.ID, err)
		}
		if !known[q.TaskID] {
			return bad("question %q names task %q, which is not in \"tasks\" or \"done\"", q.ID, q.TaskID)
		}
	}
	for _, h := range f.Holds {
		if _, err := model.ParseHoldKind(string(h.Kind)); err != nil {
			return bad("hold %q: %v", h.ID, err)
		}
	}
	return nil
}

// Clock returns the fixed clock; nothing advances it.
func (f *Fixture) Clock() clock.Clock { return f.clock }

// Kind resolves the worker kind and runtime of a task of project; both are empty for an unknown project or kind.
func (f *Fixture) Kind(project, taskKind string) (kind, runtime string) {
	kind = cmp.Or(taskKind, f.Kinds[project])
	return kind, f.Runtimes[kind]
}

// errNoProjectInfo is a fixture project without a project_info entry.
var errNoProjectInfo = errors.New("renderfixture: no project_info entry")

// Project resolves the project info of project from the fixture (SCENARIOS UI-6).
func (f *Fixture) Project(project string) (wire.ProjectInfo, error) {
	i := slices.IndexFunc(f.ProjectInfo, func(p Project) bool { return p.Name == project })
	if i < 0 {
		return wire.ProjectInfo{}, fmt.Errorf("%w: %q", errNoProjectInfo, project)
	}
	p := f.ProjectInfo[i]
	color, source, err := api.ProjectColor(p.Name, f.colors())
	if err != nil {
		return wire.ProjectInfo{}, err
	}
	kind, runtime := f.Kind(project, "")
	return wire.ProjectInfo{Host: p.Host, Forge: p.Forge, WorkerKind: kind, Runtime: runtime,
		MaxParallel: p.MaxParallel, Color: color, ColorSource: source}, nil
}

// placement puts each project_info entry on its host for the host capacity (SCENARIOS UI-9).
func (f *Fixture) placement() []api.ProjectPlacement {
	out := make([]api.ProjectPlacement, 0, len(f.ProjectInfo))
	for _, p := range f.ProjectInfo {
		out = append(out, api.ProjectPlacement{Project: p.Name, Host: p.Host, MaxParallel: p.MaxParallel})
	}
	return out
}

// Source returns the read side of the fixture.
func (f *Fixture) Source() api.Source { return &source{f: f, never: make(chan struct{})} }

// Handler returns the API and the web UI over the fixture, guarded by token. The owner commands are not wired:
// they answer 500 and change nothing, unless the error switch (NextAnswerPath) armed another answer.
func (f *Fixture) Handler(token string) (http.Handler, error) {
	reg := api.NewRegistry()
	api.RegisterBuiltins(reg)
	runsDir, err := os.MkdirTemp("", "fanin-render-runs-")
	if err != nil {
		return nil, fmt.Errorf("renderfixture: runs directory: %w", err)
	}
	f.temp = append(f.temp, runsDir)
	stateDir, err := f.deployState()
	if err != nil {
		return nil, err
	}
	h, err := api.New(api.Config{Source: f.Source(), RunsDir: runsDir, StateDir: stateDir, MainChecks: fixtureMain, OwnerToken: token, Clock: f.clock, Registry: reg,
		Projects: func() []string { return f.Projects }, Kinds: f.Kind, ProjectInfo: f.Project, Fleet: fleet(f.Hosts),
		Placement: f.placement, Queue: f.queue, Decisions: decisionReader{f}, StatsRead: statsReader{f}, StatsMarkers: markerReader{f}, Learn: learnReader{f}, Lessons: lessonsReader{f}, VerifyViews: verifyViews{}})
	if err != nil {
		return nil, fmt.Errorf("renderfixture: build server: %w", err)
	}
	return &errorSwitch{next: asOwner(token, h)}, nil
}

// Close removes the directories Handler made; a second Close does nothing.
func (f *Fixture) Close() error {
	var errs []error
	for _, dir := range f.temp {
		if err := os.RemoveAll(dir); err != nil {
			errs = append(errs, fmt.Errorf("renderfixture: remove %s: %w", dir, err))
		}
	}
	f.temp = nil
	return errors.Join(errs...)
}

// The fixture's deploy: the commit built, the newer merged head and its tasks.
const (
	fixtureDeployed = "3f9a1c2d04b7"
	fixtureHead     = "a81c05e9d3120b77"
	fixtureTitle    = "feat(ui): owner queue commands in the web UI"
	fixtureProject  = "fanin"
	deployAge       = 5 * time.Hour
)

// deployState writes the deploy record of the fixture: deployed five hours ago, two merges behind main.
func (f *Fixture) deployState() (string, error) {
	dir, err := os.MkdirTemp("", "fanin-render-state-")
	if err != nil {
		return "", fmt.Errorf("renderfixture: state directory: %w", err)
	}
	f.temp = append(f.temp, dir)
	steps := []error{
		deploy.Mark(dir, fixtureDeployed, true, f.clock.Now().Add(-deployAge)),
		deploy.MarkMerged(dir, "7be2f0a91c44", "fixture-task-1"),
		deploy.MarkMerged(dir, fixtureHead, "fixture-task-2"),
	}
	if err := errors.Join(steps...); err != nil {
		return "", fmt.Errorf("renderfixture: deploy record: %w", err)
	}
	return dir, nil
}

// fixtureMain is a red main head: one check failed.
func fixtureMain(context.Context) (string, forge.BranchHead, error) {
	at := time.Time{}
	return fixtureProject, forge.BranchHead{SHA: fixtureHead, Title: fixtureTitle, Checks: []forge.Check{
		{Name: "lint", State: forge.CheckSuccess, UpdatedAt: at}, {Name: "render", State: forge.CheckFailure, UpdatedAt: at}}}, nil
}

// asOwner sends every request that carries no credential as the owner: the fixture serves fake data to a browser
// that has no session.
func asOwner(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		next.ServeHTTP(w, r)
	})
}

// colors is the configured colour of every project_info entry by name, "" for none.
func (f *Fixture) colors() map[string]string {
	out := make(map[string]string, len(f.ProjectInfo))
	for _, p := range f.ProjectInfo {
		out[p.Name] = p.Color
	}
	return out
}
