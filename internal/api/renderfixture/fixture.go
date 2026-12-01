// Package renderfixture serves the real api.Server and the embedded web UI from a fixed fixture, for the CI render
// check (docs/dev/spec/ui.md "Render check"). It has no workers, no network and no store file.
package renderfixture

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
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
	// Placement puts the projects on the hosts for the host capacity.
	Placement []api.ProjectPlacement `json:"placement"`
	Tasks     []model.Task           `json:"tasks"`
	Done      []model.Task           `json:"done"`
	Runs      []model.Run            `json:"runs"`
	Questions []model.OwnerQuestion  `json:"questions"`
	Holds     []model.Hold           `json:"holds"`
	Locks     []model.Lock           `json:"locks"`
	Events    []model.Event          `json:"events"`
	Hosts     []wire.Host            `json:"hosts"`
	clock     *clock.Manual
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
	for _, p := range f.Placement {
		if !projects[p.Project] {
			return bad("placement names project %q, which is not in \"projects\"; add it or fix the placement", p.Project)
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

// Source returns the read side of the fixture.
func (f *Fixture) Source() api.Source { return &source{f: f, never: make(chan struct{})} }

// Handler returns the API and the web UI over the fixture, guarded by token. The owner commands are not wired:
// they answer 500 and change nothing.
func (f *Fixture) Handler(token string) (http.Handler, error) {
	reg := api.NewRegistry()
	api.RegisterBuiltins(reg)
	h, err := api.New(api.Config{Source: f.Source(), OwnerToken: token, Clock: f.clock, Registry: reg,
		Projects: f.Projects, Kinds: f.Kind, Fleet: fleet(f.Hosts), Placement: f.Placement})
	if err != nil {
		return nil, fmt.Errorf("renderfixture: build server: %w", err)
	}
	return h, nil
}
