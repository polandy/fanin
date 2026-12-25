package model

import (
	"fmt"
	"slices"
)

// ReservedBy is the waiting line of a task behind the reservation of holder, which waits for the owner
// (SCENARIOS CH-108).
func ReservedBy(holder TaskID, file string) string {
	return fmt.Sprintf("waits on %s: it waits for the owner and holds %s", holder, file)
}

// besideOwnerWaits returns prs without the holders that wait on the owner for a new task t of a serial_parallel
// project, or the refusal of ownerReservations; any other t keeps prs (SCENARIOS CH-107).
func besideOwnerWaits(t Task, prs []OpenPR, limits Limits) ([]OpenPR, Admission, bool) {
	if !limits.Parallel() || slices.ContainsFunc(prs, t.continues) {
		return prs, Admission{}, false
	}
	if a, refused := ownerReservations(t, prs, limits); refused {
		return prs, a, true
	}
	return slices.DeleteFunc(slices.Clone(prs), func(o OpenPR) bool { return o.AwaitsOwner }), Admission{}, false
}

// ownerReservations refuses t at the cap of owner-waiting holders or behind the first such holder whose reservation
// t may touch; any other t passes them (SCENARIOS CH-108, CH-109).
func ownerReservations(t Task, prs []OpenPR, limits Limits) (Admission, bool) {
	if waiting := OwnerCapped(prs, limits); len(waiting) > 0 {
		return Admission{Ceiling: true, OwnerCap: true, Parked: waiting, Cap: limits.Parked}, true
	}
	for _, o := range prs {
		if !o.AwaitsOwner {
			continue
		}
		if f, ok := reservedBy(t, o, limits); ok {
			return Admission{Wait: o, Serial: true, Reserved: f}, true
		}
	}
	return Admission{}, false
}

// OwnerCapped returns the holders of a serial_parallel project that wait on the owner once there are max_parked_prs
// of them, else nil (SCENARIOS CH-109).
func OwnerCapped(prs []OpenPR, limits Limits) []OpenPR {
	if !limits.Parallel() {
		return nil
	}
	var waiting []OpenPR
	for _, o := range prs {
		if o.AwaitsOwner {
			waiting = append(waiting, o)
		}
	}
	if len(waiting) == 0 || len(waiting) < limits.Parked {
		return nil
	}
	return waiting
}

// reservedBy returns the first file of o's reservation that t's allowed_paths may touch: the PR's files once read,
// else o's allowed_paths; a holder with neither reserves nothing (SCENARIOS CH-108).
func reservedBy(t Task, o OpenPR, limits Limits) (string, bool) {
	files := o.Paths
	if o.FilesRead {
		files = o.Files
	}
	for _, f := range files {
		if limits.Overlap == nil || limits.Overlap(t.AllowedPaths, []string{f}) {
			return f, true
		}
	}
	return "", false
}
