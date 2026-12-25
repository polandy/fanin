// Package reserve hands out the numbers of a project's numbered series (migrations, ADRs) to tasks through
// fanin_reserve, so parallel PRs never take the same number (docs/dev/spec/sched.md, SCENARIOS CH-48 to CH-53).
package reserve

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// DefaultWidth is the zero-padded width of a number when the base has no file of the series yet.
const DefaultWidth = 4

var (
	// ErrDeps is a Service built without one of its collaborators.
	ErrDeps = errors.New("reserve: incomplete deps")
	// ErrOff is a reservation in a project without reserve_numbers.
	ErrOff = errors.New("reserve: project reserves no numbers")
	// ErrSeries is a series argument that names none of the project's series.
	ErrSeries = errors.New("reserve: unknown series")
	// ErrUnreadable is a base branch fanind could not list; it never yields a number.
	ErrUnreadable = errors.New("reserve: base unreadable")
)

// Runs checks a run's token (internal/report).
type Runs interface {
	Current(ctx context.Context, id model.RunID, token string) (model.Run, model.Task, error)
}

// Base lists the files of a project's base branch, fresh from its remote.
type Base interface {
	BaseFiles(ctx context.Context, p config.Project) ([]string, error)
}

// Deps are the Service's collaborators; all are required except Log.
type Deps struct {
	Runs   Runs
	Store  *store.Store
	Config config.Source
	Base   Base
	// Log defaults to slog.Default.
	Log *slog.Logger
}

// Service reserves series numbers for the tasks of runs.
type Service struct{ d Deps }

// New returns the service; a missing collaborator is ErrDeps.
func New(d Deps) (*Service, error) {
	if d.Runs == nil || d.Store == nil || d.Config == nil || d.Base == nil {
		return nil, fmt.Errorf("%w: set Runs, Store, Config and Base on reserve.Deps", ErrDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d}, nil
}

// Reserve checks the run token and answers the lowest number of the named series above the base's highest that its
// task holds; with none, or with further, it records the lowest free one (SCENARIOS CH-48, CH-52, CH-102).
func (s *Service) Reserve(ctx context.Context, id model.RunID, token string, in faninmcp.Reserve) (faninmcp.ReserveAnswer, error) {
	_, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return faninmcp.ReserveAnswer{}, err
	}
	p, ok := s.d.Config.Current().Project(task.Project)
	if !ok || !p.ReserveNumbers {
		return faninmcp.ReserveAnswer{}, fmt.Errorf("%w: project %q has no reserve_numbers: true; take the next free "+
			"number from origin/%s as before, fanind renumbers a clash", ErrOff, task.Project, p.Base)
	}
	series, err := Series(p)
	if err != nil {
		return faninmcp.ReserveAnswer{}, err
	}
	sr, ok := pick(series, in.Series)
	if !ok {
		return faninmcp.ReserveAnswer{}, fmt.Errorf("%w: %q is no series of project %q; give one of %s or a path of a file "+
			"of one", ErrSeries, in.Series, p.Name, patterns(series))
	}
	files, err := s.d.Base.BaseFiles(ctx, p)
	if err != nil {
		return faninmcp.ReserveAnswer{}, fmt.Errorf("%w: list origin/%s of %s: %w; call fanin_reserve again in a minute",
			ErrUnreadable, p.Base, p.Name, err)
	}
	highest, width := Highest(sr, files)
	var claim store.Claim
	if err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		claim, err = tx.ClaimNumber(ctx, p.Name, sr.Pattern(), task.ID, highest, in.Further)
		return err
	}); err != nil {
		return faninmcp.ReserveAnswer{}, fmt.Errorf("reserve: number of %s series %s for task %q: %w", p.Name,
			sr.Pattern(), task.ID, err)
	}
	pad := func(n int) string { return fmt.Sprintf("%0*d", width, n) }
	res := faninmcp.ReserveAnswer{Series: sr.Pattern(), Number: pad(claim.Number), Held: claim.Held}
	for _, n := range claim.Numbers {
		res.Numbers = append(res.Numbers, pad(n))
	}
	s.d.Log.InfoContext(ctx, "reserve: number answered", "task_id", string(task.ID), "run_id", string(id),
		"project", p.Name, "series", sr.Pattern(), "number", res.Number, "held", res.Held)
	return res, nil
}

// Series returns the numbered series of p: its clash_series, or the defaults.
func Series(p config.Project) ([]clash.Series, error) {
	series, err := clash.ParseSeries(p.ClashSeries)
	if err != nil {
		return nil, fmt.Errorf("reserve: project %s clash_series: %w", p.Name, err)
	}
	return series, nil
}

// Highest returns the highest number of sr among files and the width of the widest one, DefaultWidth for none.
func Highest(sr clash.Series, files []string) (int, int) {
	highest, width := 0, 0
	for _, f := range files {
		num, ok := sr.Number(f)
		if !ok {
			continue
		}
		if v, err := strconv.Atoi(num); err == nil {
			highest, width = max(highest, v), max(width, len(num))
		}
	}
	if width == 0 {
		width = DefaultWidth
	}
	return highest, width
}

// pick returns the series whose pattern is arg, else the one a file named arg belongs to.
func pick(series []clash.Series, arg string) (clash.Series, bool) {
	for _, sr := range series {
		if sr.Pattern() == arg {
			return sr, true
		}
	}
	for _, sr := range series {
		if _, ok := sr.Number(arg); ok {
			return sr, true
		}
	}
	return clash.Series{}, false
}

func patterns(series []clash.Series) string {
	out := make([]string, 0, len(series))
	for _, sr := range series {
		out = append(out, sr.Pattern())
	}
	return strings.Join(out, ", ")
}
