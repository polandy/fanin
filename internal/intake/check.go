package intake

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// MaxPathEntries caps the entries Paths answers for one directory.
const MaxPathEntries = 50

// ErrNoTree is a project whose repo tree fanind cannot list: it runs on another host, or fanind has no lister.
var ErrNoTree = errors.New("intake: no repo tree")

// errDryRun rolls the dry run's transaction back.
var errDryRun = errors.New("intake: dry run")

// Checked is the answer of a dry run: the findings and notice Queue would store, the lane it would set, and whether
// the project's intake is strict, so any finding refuses the task (SCENARIOS IN-24).
type Checked struct {
	Warnings []model.IntakeWarning
	Lane     string
	Strict   bool
	// Weak names the weak worker kind the task is not ready for; Stronger the kind to suggest instead.
	Weak, Stronger string
}

// Refusal is the error Enqueue answers for the dry run's findings; nil when the add would queue the task.
func (c Checked) Refusal(accept bool) error {
	if c.Weak != "" {
		return &ThinError{Warnings: findingsOf(c.Warnings), Lane: c.Lane, Strict: true, Weak: c.Weak, Stronger: c.Stronger}
	}
	return refuseThin(c.Warnings, c.Lane, c.Strict, accept)
}

// Lint is the refusal Enqueue would answer for r, without queuing it (SCENARIOS IN-29).
func (s *Service) Lint(ctx context.Context, r TaskRequest) error {
	c, err := s.Check(ctx, r)
	if err != nil {
		return err
	}
	return c.Refusal(r.AcceptWarnings)
}

// Check runs every rule of Enqueue on r and queues nothing: a refusal is the error Enqueue would return, a strict
// project's findings are an answer with Strict set (SCENARIOS IN-24).
func (s *Service) Check(ctx context.Context, r TaskRequest) (Checked, error) {
	// The findings are the answer here; only strict refuses.
	r.AcceptWarnings = true
	if err := s.readTree(ctx, &r); err != nil {
		return Checked{}, err
	}
	var out Checked
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		cfg := s.cfg.Current()
		id, err := Queue(ctx, tx, cfg, r)
		var thin *ThinError
		if errors.As(err, &thin) {
			out = Checked{Warnings: thin.Warnings, Lane: thin.Lane, Strict: true, Weak: thin.Weak,
				Stronger: thin.Stronger}
			return errDryRun
		}
		if err != nil {
			return err
		}
		t, err := tx.Task(ctx, id)
		if err != nil {
			return fmt.Errorf("intake: read the dry run's task %s: %w", id, err)
		}
		lane := r.Lane
		if p, _ := cfg.Project(r.Project); lane == "" {
			// tx.Task reads no lane; the stored paths hold any default scope, so this is the lane Queue derived
			lane = p.LaneFor(t.AllowedPaths)
		}
		out = Checked{Warnings: t.Warnings, Lane: lane}
		return errDryRun
	})
	if !errors.Is(err, errDryRun) {
		return Checked{}, err
	}
	return out, nil
}

// PathEntry is one entry of a repo directory: a file, or a directory (Path ends in "/") with its file count.
type PathEntry struct {
	Path  string
	Dir   bool
	Files int
}

// PathList is one directory of a repo tree, cut at MaxPathEntries.
type PathList struct {
	Entries   []PathEntry
	Truncated bool
}

// Paths lists the entries of prefix's directory (the part up to its last "/") whose name starts with the rest of
// prefix, directories first, from the files git tracks in a local project's clone (SCENARIOS IN-25).
func (s *Service) Paths(ctx context.Context, project, prefix string) (PathList, error) {
	cfg := s.cfg.Current()
	p, ok := cfg.Project(project)
	if !ok {
		return PathList{}, fmt.Errorf("%w: %q; configured: %s", ErrUnknownProject, project,
			strings.Join(cfg.ProjectNames(), ", "))
	}
	if p.Host != config.HostLocal {
		return PathList{}, fmt.Errorf("%w: project %s runs on host %s; fanind lists the tree of local projects only, "+
			"type the paths", ErrNoTree, project, p.Host)
	}
	if s.tracked == nil {
		return PathList{}, fmt.Errorf("%w: fanind runs without a file lister; type the paths", ErrNoTree)
	}
	files, err := s.tracked(ctx, p)
	if err != nil {
		return PathList{}, fmt.Errorf("intake: list the tracked files of %s: %w", project, err)
	}
	return treeOf(files, prefix), nil
}

// treeOf is the directory listing of prefix over files.
func treeOf(files []string, prefix string) PathList {
	dir := prefix[:strings.LastIndex(prefix, "/")+1]
	rest := prefix[len(dir):]
	dirs := map[string]int{}
	var leaves []string
	for _, f := range files {
		name, ok := strings.CutPrefix(f, dir)
		if !ok || !strings.HasPrefix(name, rest) {
			continue
		}
		if seg, _, sub := strings.Cut(name, "/"); sub {
			dirs[dir+seg+"/"]++
		} else {
			leaves = append(leaves, f)
		}
	}
	var out []PathEntry
	for _, d := range slices.Sorted(maps.Keys(dirs)) {
		out = append(out, PathEntry{Path: d, Dir: true, Files: dirs[d]})
	}
	slices.Sort(leaves)
	for _, f := range leaves {
		out = append(out, PathEntry{Path: f})
	}
	if len(out) > MaxPathEntries {
		return PathList{Entries: out[:MaxPathEntries], Truncated: true}
	}
	return PathList{Entries: out}
}
