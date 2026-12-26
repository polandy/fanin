package model

import "slices"

// Blocking are the PRs of prs that keep Admit from admitting t behind an active PR: the ones whose leaving or parking
// changes its wait. It is empty when t is admitted or refused by the parked ceiling.
func Blocking(t Task, prs []OpenPR, limits Limits) []OpenPR {
	adm := Admit(t, prs, limits, false)
	if adm.Admit || adm.Ceiling {
		return nil
	}
	others := slices.DeleteFunc(withoutStackPartners(t.ID, prs), func(o OpenPR) bool { return o.Task == t.ID })
	if adm.Reserved == "" && limits.Parallel() && !slices.ContainsFunc(prs, t.continues) {
		others = slices.DeleteFunc(others, func(o OpenPR) bool { return o.AwaitsOwner })
	}
	var blocks func(OpenPR) bool
	switch {
	case adm.Reserved != "":
		blocks = func(o OpenPR) bool {
			_, ok := reservedBy(t, o, limits)
			return o.AwaitsOwner && ok
		}
	case adm.Lane != "":
		blocks = laneKeeper(t, prs, limits)
	case adm.Overlap && !adm.Unscoped:
		blocks = func(o OpenPR) bool { return overlaps(t, o, limits) }
	case adm.Serial:
		return others
	default:
		blocks = func(o OpenPR) bool { return o.Class == ClassActive }
	}
	return slices.DeleteFunc(others, func(o OpenPR) bool { return !blocks(o) })
}
