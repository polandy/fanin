package model

import (
	"cmp"
	"slices"
)

// ProjectTokens is the billable tokens of one project.
type ProjectTokens struct {
	Project string
	Tokens  int64
}

// everyProject is the billable tokens per project of the window's rows, by name.
func everyProject(w Window, rows []TokenRow) []ProjectTokens {
	by := map[string]int64{}
	for _, r := range rows {
		if w.Contains(r.At) {
			by[r.Project] += r.Billable
		}
	}
	out := make([]ProjectTokens, 0, len(by))
	for p, n := range by {
		out = append(out, ProjectTokens{Project: p, Tokens: n})
	}
	slices.SortFunc(out, func(x, y ProjectTokens) int { return cmp.Compare(x.Project, y.Project) })
	return out
}
