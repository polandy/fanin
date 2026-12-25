package scope

import (
	"context"
	"fmt"
	"slices"
	"strings"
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
	// Implied are the files the task's own scope implies, FollowUps the import follow-ups.
	Implied   []Implied
	FollowUps []string
}

// AreaOf reads the changed files of PR number and sorts them by facts; no allowed_paths reads nothing. A list or diff
// that cannot be read is an error, never an empty Area.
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
	out := Outside(facts.Allowed, files)
	if len(out) == 0 {
		return Area{}, nil
	}
	patches, err := patchesOf(ctx, f, repo, number)
	if err != nil {
		return Area{}, err
	}
	a := Area{FollowUps: ImportFollowUps(facts.Allowed, out, patches)}
	out = slices.DeleteFunc(out, func(o string) bool { return slices.Contains(a.FollowUps, o) })
	if a.Outside, a.Implied, err = Resolve(facts, out, patches); err != nil {
		return Area{}, err
	}
	return a, nil
}

// description is the fanin/scope description of a.
func (a Area) description(facts Facts) string {
	switch {
	case len(facts.Allowed) == 0:
		return DescriptionNone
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
