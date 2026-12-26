package scope

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

const (
	// DescriptionAdvised is the fanin/scope description of a PR with files outside an advisory scope: their number.
	DescriptionAdvised = "%d file(s) outside the expected area; allowed_paths is a hint in this project"
	// adviceLead leads the one line that names those files to the worker, adviceEnd ends it.
	adviceLead = "outside allowed_paths, which is only a hint in this project: "
	adviceEnd  = ". Keep each change that belongs to the task; ask nobody about it"
	// maxAdviceFiles caps the files that line names.
	maxAdviceFiles = 20
)

// Files lists the changed files of a PR.
type Files interface {
	Files(ctx context.Context, repo string, number int) ([]string, error)
}

// Area is how the changed files of a PR lie to the task's allowed_paths.
type Area struct {
	// Outside are the files neither allowed nor implied.
	Outside []string
	// Held are those of Outside that stay fenced where allowed_paths is only a hint.
	Held []string
	// Implied are the files the task's own scope implies, FollowUps the import follow-ups.
	Implied   []Implied
	FollowUps []string
}

// Held lists the paths a task may not change outside its allowed_paths even where the list is only a hint: the fixed
// protected paths (Protected) and the shared paths, unless their patch was found to tighten them before
// (SCENARIOS SC-35, SC-65). A project's own guard paths are held at the gate instead, when a change loosens them.
func Held(shared, paths []string) []string {
	protected := Protected(nil, paths)
	return slices.DeleteFunc(slices.Clone(paths), func(p string) bool {
		return !slices.Contains(protected, p) && !slices.ContainsFunc(shared, func(s string) bool { return Overlaps(s, p) })
	})
}

// WithMoved is files plus the old name of every file patches move (SCENARIOS SC-62).
func WithMoved(files []string, patches []forge.FilePatch) []string {
	out := slices.Clone(files)
	for _, p := range patches {
		if p.From != "" && !slices.Contains(out, p.From) {
			out = append(out, p.From)
		}
	}
	return out
}

// AreaOf reads the changed files of PR number and sorts them by facts; no allowed_paths reads nothing. A list or diff
// that cannot be read is an error, never an empty Area. With advisory facts a moved file counts by both names.
func AreaOf(ctx context.Context, f Files, repo string, number int, facts Facts) (Area, error) {
	if err := Validate(facts.Allowed); err != nil {
		return Area{}, err
	}
	if len(facts.Allowed) == 0 {
		return Area{}, nil
	}
	files, err := f.Files(ctx, repo, number)
	if err != nil {
		return Area{}, fmt.Errorf("scope: read the files of %s#%d: %w", repo, number, err)
	}
	if !facts.Advisory && len(Outside(facts.Allowed, files)) == 0 {
		return Area{}, nil
	}
	patches, err := patchesOf(ctx, f, repo, number)
	if err != nil {
		return Area{}, err
	}
	if facts.Advisory {
		files = WithMoved(files, patches)
	}
	out := Outside(facts.Allowed, files)
	a := Area{FollowUps: ImportFollowUps(facts.Allowed, out, patches)}
	out = slices.DeleteFunc(out, func(o string) bool { return slices.Contains(a.FollowUps, o) })
	if a.Outside, a.Implied, err = Resolve(facts, out, patches); err != nil {
		return Area{}, err
	}
	if facts.Advisory {
		a.Held = Held(facts.Shared, a.Outside)
	}
	return a, nil
}

// description is the fanin/scope description of a.
func (a Area) description(facts Facts) string {
	switch {
	case len(facts.Allowed) == 0:
		return DescriptionNone
	case len(a.Held) > 0:
		return cut(DescriptionOutside + strings.Join(a.Held, ", "))
	case len(a.Outside) > 0 && facts.Advisory:
		return fmt.Sprintf(DescriptionAdvised, len(a.Outside))
	case len(a.Outside) > 0:
		return cut(DescriptionOutside + strings.Join(a.Outside, ", "))
	}
	notes := []string{DescriptionInside}
	if len(a.FollowUps) > 0 {
		notes = append(notes, DescriptionFollowUp+strings.Join(a.FollowUps, ", "))
	}
	if len(a.Implied) > 0 {
		notes = append(notes, DescriptionImplied+strings.Join(ImpliedPaths(a.Implied), ", "))
	}
	return cut(strings.Join(notes, "; "))
}

// Advice is the line that names the files outside an advisory scope to the worker, "" for none (SCENARIOS SC-57).
func Advice(outside []string) string {
	if len(outside) == 0 {
		return ""
	}
	named := strings.Join(outside[:min(len(outside), maxAdviceFiles)], ", ")
	if more := len(outside) - maxAdviceFiles; more > 0 {
		named += fmt.Sprintf(" and %d more", more)
	}
	return adviceLead + named + adviceEnd
}
