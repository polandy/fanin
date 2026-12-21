package plan

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/runtime"
)

// Repo reads the project's base branch.
type Repo interface {
	// Files lists every tracked file of base, repo-relative with slashes.
	Files(ctx context.Context, dir, base string) ([]string, error)
	// Show returns the content of path on base.
	Show(ctx context.Context, dir, base, path string) (string, error)
}

// GitTimeout bounds one git read of GitRepo.
const GitTimeout = 30 * time.Second

// GitRepo is the Repo of a git checkout, read through the Runner.
type GitRepo struct{ Runner runtime.Runner }

// Files lists the tracked files of base with git ls-tree.
func (g GitRepo) Files(ctx context.Context, dir, base string) ([]string, error) {
	res, err := g.Runner.Run(ctx, runtime.Cmd{Argv: []string{"git", "ls-tree", "-r", "--name-only", base},
		Dir: dir, Timeout: GitTimeout})
	if err != nil {
		return nil, fmt.Errorf("plan: list the files of %s in %s: %w", base, dir, err)
	}
	return strings.Fields(string(res.Stdout)), nil
}

// Show reads path on base with git show.
func (g GitRepo) Show(ctx context.Context, dir, base, p string) (string, error) {
	res, err := g.Runner.Run(ctx, runtime.Cmd{Argv: []string{"git", "show", base + ":" + p}, Dir: dir,
		Timeout: GitTimeout})
	if err != nil {
		return "", fmt.Errorf("plan: read %s on %s in %s: %w", p, base, dir, err)
	}
	return string(res.Stdout), nil
}

// Repair is a literal path of a task's scope that did not exist and was replaced by the one file it prefixes.
type Repair struct {
	Task, From, To string
}

// Missing is a literal path of a task's scope that exists nowhere on base, is no declared creation and has no
// single prefix match.
type Missing struct {
	Task, Path string
}

// Refined is a plan after its scope paths were checked against the base branch.
type Refined struct {
	Plan    Plan
	Repairs []Repair
	Missing []Missing
}

const (
	scenarioDir = "docs/dev/scenarios/"
	specDir     = "docs/dev/spec/"
	// maxAreas caps the spec areas whose docs a task's code adds.
	maxAreas = 2
)

var (
	specLinkRe = regexp.MustCompile(`\]\(spec/([A-Za-z0-9._-]+\.md)`)
	codeRoots  = []string{"internal/", "cmd/", "pkg/"}
)

// Refine checks every literal path of each task's allowed_paths against base: it must exist or be listed in the
// task's Creates. A missing one whose basename prefixes exactly one file of its directory is repaired to it, any other
// is returned in Missing. Then a task that names code under a spec area gets that area's spec and scenario files,
// so "specs ship with their code" never needs a widening. An unreadable base is an error.
func Refine(ctx context.Context, repo Repo, dir, base string, p Plan) (Refined, error) {
	files, err := repo.Files(ctx, dir, base)
	if err != nil {
		return Refined{}, err
	}
	set := make(map[string]bool, len(files))
	for _, f := range files {
		set[f] = true
	}
	out := Refined{Plan: p}
	out.Plan.Tasks = slices.Clone(p.Tasks)
	areas := &areaIndex{repo: repo, dir: dir, base: base, files: files, set: set}
	for i, t := range out.Plan.Tasks {
		t.AllowedPaths = slices.Clone(t.AllowedPaths)
		for j, ap := range t.AllowedPaths {
			if isGlob(ap) || exists(set, files, ap) || slices.Contains(t.Creates, ap) {
				continue
			}
			if to, ok := uniquePrefixMatch(files, ap); ok {
				out.Repairs = append(out.Repairs, Repair{Task: t.Key, From: ap, To: to})
				t.AllowedPaths[j] = to
				continue
			}
			out.Missing = append(out.Missing, Missing{Task: t.Key, Path: ap})
		}
		t.AllowedPaths = slices.Compact(t.AllowedPaths)
		docs, err := areas.docsFor(ctx, t.AllowedPaths)
		if err != nil {
			return Refined{}, err
		}
		t.AllowedPaths = append(t.AllowedPaths, docs...)
		out.Plan.Tasks[i] = t
	}
	return out, nil
}

func isGlob(p string) bool { return strings.ContainsAny(p, "*?[{") || strings.HasSuffix(p, "/") }

func exists(set map[string]bool, files []string, p string) bool {
	if set[p] {
		return true
	}
	return slices.ContainsFunc(files, func(f string) bool { return strings.HasPrefix(f, p+"/") })
}

// uniquePrefixMatch returns the one file next to missing whose name starts with missing's name up to the extension
// and then a separator ("RH.md" -> "RH-remote-hosts.md").
func uniquePrefixMatch(files []string, missing string) (string, bool) {
	dir, ext := path.Dir(missing), path.Ext(missing)
	stem := strings.TrimSuffix(path.Base(missing), ext)
	var found []string
	for _, f := range files {
		if path.Dir(f) != dir || path.Ext(f) != ext {
			continue
		}
		fs := strings.TrimSuffix(path.Base(f), ext)
		if len(fs) > len(stem) && strings.HasPrefix(fs, stem) && strings.ContainsRune("-_.", rune(fs[len(stem)])) {
			found = append(found, f)
		}
	}
	if len(found) != 1 {
		return "", false
	}
	return found[0], true
}

// areaIndex maps code directories to the spec areas whose scenario files cite them; scenario files are read once.
type areaIndex struct {
	repo        Repo
	dir, base   string
	files       []string
	set         map[string]bool
	scenarios   map[string]string
	scenarioIDs []string
}

func (a *areaIndex) load(ctx context.Context) error {
	if a.scenarios != nil {
		return nil
	}
	a.scenarios = map[string]string{}
	for _, f := range a.files {
		if !strings.HasPrefix(f, scenarioDir) || path.Dir(f)+"/" != scenarioDir || !strings.HasSuffix(f, ".md") {
			continue
		}
		body, err := a.repo.Show(ctx, a.dir, a.base, f)
		if err != nil {
			return err
		}
		a.scenarios[f] = body
		a.scenarioIDs = append(a.scenarioIDs, f)
	}
	return nil
}

// docsFor returns the scenario and spec files of the areas that cite the code directories in paths, minus those
// paths already covers; none for a task without code.
func (a *areaIndex) docsFor(ctx context.Context, paths []string) ([]string, error) {
	var dirs []string
	for _, p := range paths {
		if d := codeDir(p); d != "" && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return nil, nil
	}
	if err := a.load(ctx); err != nil {
		return nil, err
	}
	type hit struct {
		file string
		n    int
	}
	var hits []hit
	for _, f := range a.scenarioIDs {
		n := 0
		for _, d := range dirs {
			n += strings.Count(a.scenarios[f], d)
		}
		if n > 0 {
			hits = append(hits, hit{f, n})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].n > hits[j].n })
	var docs []string
	for _, h := range hits[:min(maxAreas, len(hits))] {
		docs = append(docs, h.file)
		if m := specLinkRe.FindStringSubmatch(a.scenarios[h.file]); m != nil && a.set[specDir+m[1]] {
			docs = append(docs, specDir+m[1])
		}
	}
	return slices.DeleteFunc(docs, func(d string) bool {
		return slices.ContainsFunc(paths, func(p string) bool { return p == d || pathglob.Match(p, d) })
	}), nil
}

// codeDir is the "root/package/" directory of a code path, or "" for any other path.
func codeDir(p string) string {
	for _, r := range codeRoots {
		if rest, ok := strings.CutPrefix(p, r); ok {
			seg, _, _ := strings.Cut(rest, "/")
			if seg == "" || strings.ContainsAny(seg, "*?[{") {
				return ""
			}
			return r + seg + "/"
		}
	}
	return ""
}
